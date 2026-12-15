package main

import (
	"context"
	"fmt"
	"image"

	"joyous-hub/protocol"
)

// reMarkable Paper Pro encoder. The tablet shows a PNG on its power-off screen
// (rm-print bind-mounts /home/root/.rm-print/screens/poweroff.png over the
// stock image; see BRIDGES.md). Its display software maps RGB through a 33³
// table onto the panel's 8 inks and shows the 8 corners of the RGB cube
// undithered; anything else it dithers itself, coarsely. So Joyous dithers
// here, against the inks as measured, and writes only the corners.
//
// This file is hardware-agnostic image code with no build tag, so the hub's
// tests cover it; the remarkable-bridge calls it to encode a send.
const (
	remarkableW = 1620
	remarkableH = 2160
)

// paletteRemarkableDisplay (P2) is each Paper Pro ink as it looks on the panel:
// measured with a ColorMuse 3 (D65/10°) off rm-print's calibration chart. The
// panel is dim and muted (white L*58, black L*21, chroma ≤28). Indices 0-5
// follow the hub's shared 6-ink layout (black, white, yellow, red, blue,
// green); 6 and 7 add cyan and magenta.
var paletteRemarkableDisplay = [8][3]float64{
	{26, 53, 60},    // 0 black
	{138, 142, 127}, // 1 white
	{135, 126, 77},  // 2 yellow
	{102, 77, 80},   // 3 red
	{34, 73, 99},    // 4 blue
	{97, 106, 81},   // 5 green
	{82, 108, 111},  // 6 cyan
	{92, 76, 100},   // 7 magenta
}

// paletteRemarkableSend (P1) is the RGB written to the PNG for each ink: the
// RGB-cube corner the display software shows as that ink, undithered. Same
// index order as paletteRemarkableDisplay. Like PaletteSamsungSend it is
// fixed: a colour override changes only the display palette, never this.
var paletteRemarkableSend = [8][3]float64{
	{0, 0, 0},       // 0 black
	{255, 255, 255}, // 1 white
	{255, 255, 0},   // 2 yellow
	{255, 0, 0},     // 3 red
	{0, 0, 255},     // 4 blue
	{0, 255, 0},     // 5 green
	{0, 255, 255},   // 6 cyan
	{255, 0, 255},   // 7 magenta
}

// remarkableInkNames names the Paper Pro inks in palette-index order.
var remarkableInkNames = append(append([]string(nil), colorNames...), "cyan", "magenta")

// Album crop keys the Paper Pro uses: the panel is portrait 3:4.
const (
	remarkableCropPortrait  = "3:4"
	remarkableCropLandscape = "4:3"
)

// remarkablePalette is the dither palette: the device's override when it holds
// all 8 inks, else the measured paletteRemarkableDisplay.
func remarkablePalette(override []PaletteRGB) [][3]float64 {
	if len(override) == len(paletteRemarkableDisplay) {
		return paletteFromRGBs(override)
	}
	return paletteRemarkableDisplay[:]
}

// remarkableOrientation picks how a photo goes onto the portrait panel. Its 3:4
// crop wins; with only a 4:3 crop it is shown landscape (rotated onto the
// panel); with neither, the photo's own shape decides, center-cropped.
func remarkableOrientation(img image.Image, crops map[string]CropRect) (crop CropRect, hasCrop, portrait bool) {
	if c, ok := cropForFormat(crops, remarkableCropPortrait); ok {
		return c, true, true
	}
	if c, ok := cropForFormat(crops, remarkableCropLandscape); ok {
		return c, true, false
	}
	b := img.Bounds()
	return CropRect{}, false, b.Dy() >= b.Dx()
}

// remarkablePanelImage crops, sizes and orients a decoded photo (EXIF already
// applied by decodeAnyImage) onto the 1620x2160 panel. mutate, if non-nil, is
// applied to the upright 3:4 or 4:3 image before landscape content is rotated
// 90° CCW onto the panel (the convention the InkJoy 28.5" uses), so an overlay
// reads the right way up; portrait tells it which way the photo is shown.
func remarkablePanelImage(img image.Image, meta ImageMeta, mutate func(img image.Image, portrait bool) image.Image) image.Image {
	img = applyRotateOverride(img, meta.RotateOverride)
	crop, hasCrop, portrait := remarkableOrientation(img, meta.Crops)
	w, h := remarkableW, remarkableH
	if !portrait {
		w, h = remarkableH, remarkableW
	}
	if hasCrop {
		img = cropFit(img, crop, w, h, frameFillWhite)
	} else {
		img = resizeTo(centerCropToAspect(img, float64(w)/float64(h)), w, h)
	}
	if mutate != nil {
		img = withPadding(img, mutate(img, portrait))
	}
	if !portrait {
		img = rotate90CCW(img)
	}
	return img
}

// remarkablePipeline is the colour pipeline every frame uses, with the image's
// own chroma and people settings (as ImageStore.colorPipelineForMeta).
func remarkablePipeline(meta ImageMeta) ColorPipeline {
	pipe := standardColorPipeline()
	if meta.ChromaBoost != nil {
		pipe.LABChromaEnabled = *meta.ChromaBoost
	}
	return pipelineForPeople(pipe, meta.PeopleLikely)
}

// remarkableRenderIndices dithers a panel-native 1620x2160 image to ink
// indices: the shared pipeline and Stucki path the InkJoy 28.5" uses, against
// the Paper Pro's measured inks. A flat-RGB calibration image is snapped to
// the nearest send colour instead, undithered, so each bar is one ink.
func remarkableRenderIndices(img image.Image, flatRGB bool, pipe ColorPipeline, colorOverride []PaletteRGB) ([][]byte, error) {
	var indices [][]byte
	if flatRGB {
		indices = snapToPaletteIndices(img, paletteRemarkableSend[:])
	} else {
		indices = StuckiTwoPalette(img, remarkablePalette(colorOverride), pipe, false, stuckiOptionsInkJoy(pipe))
	}
	if len(indices) != remarkableH || len(indices[0]) != remarkableW {
		return nil, fmt.Errorf("remarkable: dither grid %dx%d, want %dx%d",
			len(indices[0]), len(indices), remarkableW, remarkableH)
	}
	return indices, nil
}

// encodeRemarkablePNG writes each ink index as its RGB-cube corner.
func encodeRemarkablePNG(indices [][]byte) []byte {
	return encodePNG(RenderIndicesToRGB(indices, paletteRemarkableSend[:]))
}

// encodeRemarkable renders a decoded photo to the Paper Pro PNG. mutate is an
// optional overlay, drawn on the upright photo as for remarkablePanelImage.
//
// The photo is dithered without the overlay, which is then stamped on as
// black/white ink (stampOverlayInks), as on the InkJoys: drawn before the
// dither, its pure white text and black outline skewed the pipeline's tone
// range across the whole photo.
func encodeRemarkable(img image.Image, meta ImageMeta, colorOverride []PaletteRGB, mutate func(img image.Image, portrait bool) image.Image) ([]byte, error) {
	portrait := true
	panel := remarkablePanelImage(img, meta, func(m image.Image, p bool) image.Image {
		portrait = p
		return m
	})
	indices, err := remarkableRenderIndices(panel, meta.FlatRGB, remarkablePipeline(meta), colorOverride)
	if err != nil {
		return nil, err
	}
	if mutate != nil {
		pal := remarkablePalette(colorOverride)
		// Draw on the dithered photo upright (landscape is rotated onto the
		// panel CCW; rotate90 undoes that exactly), then stamp panel-native.
		var upright image.Image = inkjoyIndicesToDisplayRGBA(indices, pal)
		if !portrait {
			upright = rotate90(upright)
		}
		overlaid := mutate(upright, portrait)
		if !portrait {
			overlaid = rotate90CCW(overlaid)
		}
		indices = stampOverlayInks(indices, overlaid, pal)
	}
	return encodeRemarkablePNG(indices), nil
}

// bridgeEncodeRemarkable fetches the album original from the hub and renders
// the Paper Pro PNG for one send.image, with the device's colour override and
// the overlay the hub attached, if any.
func bridgeEncodeRemarkable(ctx context.Context, body protocol.SendImageBody) ([]byte, error) {
	if body.HubBaseURL == "" {
		return nil, fmt.Errorf("remarkable encode: hub_base_url required")
	}
	meta, raw, err := fetchHubImage(ctx, body.HubBaseURL, body.ImageID)
	if err != nil {
		return nil, err
	}
	mergeSendCrops(&meta, body.Crops)
	img, err := decodeAnyImage(raw)
	if err != nil {
		return nil, err
	}
	var mutate func(image.Image, bool) image.Image
	if body.OverlayToken != "" && body.Overlay != nil {
		cfg, weather, err := decodeOverlaySendInfo(body.Overlay)
		if err != nil {
			return nil, err
		}
		mutate = remarkableOverlay(cfg, weather, overlayPhotoNameFromMeta(meta, cfg))
	}
	return encodeRemarkable(img, meta, protocolRGBToPalette(body.ColorOverride), mutate)
}

// remarkableOverlay draws the overlay on the upright photo remarkablePanelImage
// hands it, laid out for the way the photo is shown (portrait or landscape).
// drawWeatherOverlay's portrait flag is for an image still on its side (the
// InkJoy panels' native scan), which it turns upright first; this one already
// is, so it's always false here: true would lay a portrait photo's overlay
// out as landscape.
func remarkableOverlay(cfg OverlayConfig, weather WeatherSnapshot, photoName string) func(image.Image, bool) image.Image {
	return func(img image.Image, _ bool) image.Image {
		return drawWeatherOverlay(img, cfg, weather, photoName, false)
	}
}
