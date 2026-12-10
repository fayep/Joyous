package main

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	overlayFontOnce  sync.Once
	overlayFontTTF   []byte
	overlayFontErr   error
	overlayFaceCache sync.Map // int(size*10) -> font.Face
)

func initOverlayFonts() {
	overlayFontOnce.Do(func() {
		overlayFontTTF = goregular.TTF
		if _, err := opentype.Parse(overlayFontTTF); err != nil {
			overlayFontErr = err
		}
	})
}

func overlayFace(size float64) font.Face {
	initOverlayFonts()
	key := int(size * 10)
	if v, ok := overlayFaceCache.Load(key); ok {
		return v.(font.Face)
	}
	tt, err := opentype.Parse(overlayFontTTF)
	if err != nil {
		return nil
	}
	face, err := opentype.NewFace(tt, &opentype.FaceOptions{Size: size, DPI: 72})
	if err != nil {
		return nil
	}
	overlayFaceCache.Store(key, face)
	return face
}

func overlayFacePt(basePt float64, w, h int, boost float64) font.Face {
	return overlayFace(overlayScaledFontPt(basePt, w, h, boost))
}

// drawWeatherOverlay composites the overlay at the panel's natural size.
func drawWeatherOverlay(src image.Image, cfg OverlayConfig, weather WeatherSnapshot, photoName string, portrait bool) image.Image {
	return drawWeatherOverlayScaled(src, cfg, weather, photoName, portrait, 1.0)
}

// drawWeatherOverlayScaled is drawWeatherOverlay with a size boost (>1 enlarges
// fonts/box/caption while keeping the same corner anchors), used so a very large
// panel (e.g. the 28.5") can render the overlay bigger than its diagonal would.
func drawWeatherOverlayScaled(src image.Image, cfg OverlayConfig, weather WeatherSnapshot, photoName string, portrait bool, boost float64) image.Image {
	dw, dh := overlayDrawDimensions(src, portrait)
	lines, err := overlayRenderedLines(cfg, weather, dw, dh, boost)
	if err != nil {
		lines = nil
	}
	hasBox := len(lines) > 0
	hasCaption := cfg.ShowPhotoName && strings.TrimSpace(photoName) != ""
	if !hasBox && !hasCaption {
		return imageToRGBA(src)
	}
	if portrait {
		upright := imageToRGBA(rotate90(src))
		upright = drawWeatherOverlayOnImage(upright, cfg, lines, photoName, dw, dh, boost)
		return rotate90CCW(upright)
	}
	return drawWeatherOverlayOnImage(imageToRGBA(src), cfg, lines, photoName, dw, dh, boost)
}

func drawWeatherOverlayOnImage(dst *image.RGBA, cfg OverlayConfig, lines []overlayLine, photoName string, dw, dh int, boost float64) *image.RGBA {
	if len(lines) > 0 {
		if overlayWeatherUsesOutline(cfg) {
			dst = drawWeatherOverlayOutlined(dst, lines, dw, dh, boost)
		} else {
			dst = drawWeatherOverlayBox(dst, lines, dw, dh, boost)
		}
	}
	if cfg.ShowPhotoName {
		drawPhotoNameCaption(dst, photoName, cfg.PhotoNamePosition, dw, dh, boost)
	}
	return dst
}

// overlayWeatherOrigin computes the top-left point the weather overlay's
// text actually starts drawing from, for either style. Shared by
// drawWeatherOverlayOutlined/drawWeatherOverlayBox and overlayWireLines
// (overlay_wire.go) so the wire path handed to a device for the on-device-
// vs-hub-baked comparison can never silently drift from what's actually
// baked into a real image -- copy-pasting this arithmetic into a second
// place would make that comparison meaningless.
func overlayWeatherOrigin(dw, dh int, lines []overlayLine, style string, boost float64) (x, y int) {
	marginX := overlayPadForDimension(dw, dw, dh, boost)
	marginY := overlayPadForDimension(dh, dw, dh, boost)
	if style == overlayWeatherStyleOutline {
		return marginX, dh - marginY - overlayContentHeight(lines)
	}
	pad := overlayScaledPx(overlayPadMinPt, dw, dh, boost)
	_, boxH := overlayBoxSize(lines, dw, dh, boost)
	x0 := marginX
	y0 := dh - marginY - boxH
	return x0 + pad, y0 + pad
}

func drawWeatherOverlayOutlined(dst *image.RGBA, lines []overlayLine, dw, dh int, boost float64) *image.RGBA {
	x, y := overlayWeatherOrigin(dw, dh, lines, overlayWeatherStyleOutline, boost)
	for _, ln := range lines {
		if ln.face != nil && ln.text != "" {
			drawOverlayLineContent(dst, x, y, ln, overlayBorderedFill, true)
		}
		y += ln.stepPx
	}
	return dst
}

func drawWeatherOverlayBox(dst *image.RGBA, lines []overlayLine, dw, dh int, boost float64) *image.RGBA {
	b := dst.Bounds()
	marginX := overlayPadForDimension(b.Dx(), dw, dh, boost)
	marginY := overlayPadForDimension(b.Dy(), dw, dh, boost)
	boxW, boxH := overlayBoxSize(lines, dw, dh, boost)

	x0 := b.Min.X + marginX
	y0 := b.Max.Y - marginY - boxH
	x1 := x0 + boxW
	y1 := b.Max.Y - marginY
	drawSolidPanel(dst, x0, y0, x1, y1, 210)

	x, y := overlayWeatherOrigin(dw, dh, lines, overlayWeatherStyleBox, boost)
	drawOverlayLines(dst, x, y, lines)
	return dst
}

func drawOverlayLines(dst *image.RGBA, x, y int, lines []overlayLine) {
	for i, ln := range lines {
		drawOverlayLineContent(dst, x, y, ln, overlayLineColor(i), false)
		y += ln.stepPx
	}
}

func overlayLineColor(index int) color.Color {
	switch index {
	case 0:
		return color.RGBA{220, 220, 220, 255}
	case 1:
		return color.RGBA{255, 255, 255, 255}
	default:
		return color.RGBA{230, 230, 230, 255}
	}
}

func imageToRGBA(src image.Image) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	return dst
}

func drawSolidPanel(dst *image.RGBA, x0, y0, x1, y1 int, alpha uint8) {
	if alpha == 0 {
		alpha = 210
	}
	c := color.RGBA{20, 22, 28, alpha}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < dst.Bounds().Min.X || x >= dst.Bounds().Max.X || y < dst.Bounds().Min.Y || y >= dst.Bounds().Max.Y {
				continue
			}
			blendPixel(dst, x, y, c)
		}
	}
}

func blendPixel(dst *image.RGBA, x, y int, c color.RGBA) {
	i := dst.PixOffset(x, y)
	bgR := dst.Pix[i]
	bgG := dst.Pix[i+1]
	bgB := dst.Pix[i+2]
	a := float64(c.A) / 255
	inv := 1 - a
	dst.Pix[i] = uint8(float64(c.R)*a + float64(bgR)*inv)
	dst.Pix[i+1] = uint8(float64(c.G)*a + float64(bgG)*inv)
	dst.Pix[i+2] = uint8(float64(c.B)*a + float64(bgB)*inv)
	dst.Pix[i+3] = 255
}

var (
	overlayBorderedFill    = color.RGBA{255, 255, 255, 255}
	overlayBorderedOutline = color.RGBA{0, 0, 0, 255}
	overlayBorderedShadow  = color.RGBA{0, 0, 0, 110}
)

func drawPlainOverlayText(dst *image.RGBA, text string, x, y int, face font.Face, col color.Color) {
	if face == nil || text == "" {
		return
	}
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, y+int(face.Metrics().Ascent.Ceil())),
	}
	d.DrawString(text)
}

// overlayTextOutlineStep is the black outline's width around bordered overlay
// text and icons: 2px at every size, so the smaller lines and caption read as
// strongly as the date (they had 1px below 58px fonts, which looked weak over
// a busy photo). Our own frames' firmware draws its on-device overlay with the
// same 2px (kOverlayOutlineStepPx in Firmware/src/panel_tftespi.cpp).
func overlayTextOutlineStep(fontSize float64) int {
	return 2
}

func overlayTextShadowOffset(fontSize float64) (int, int) {
	if fontSize >= 58 {
		return 2, 2
	}
	return 1, 1
}

func drawBorderedOverlayText(dst *image.RGBA, text string, x, y int, face font.Face, fontSize float64) {
	if face == nil || text == "" {
		return
	}
	step := overlayTextOutlineStep(fontSize)
	shadowDX, shadowDY := overlayTextShadowOffset(fontSize)
	baseY := y + int(face.Metrics().Ascent.Ceil())
	shadow := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(overlayBorderedShadow),
		Face: face,
		Dot:  fixed.P(x+shadowDX, baseY+shadowDY),
	}
	shadow.DrawString(text)
	// Every offset out to the step, not just the eight at it: a 2px step
	// over a small font's thin strokes would leave gaps 1px out.
	for dy := -step; dy <= step; dy++ {
		for dx := -step; dx <= step; dx++ {
			if dx == 0 && dy == 0 {
				continue
			}
			d := &font.Drawer{
				Dst:  dst,
				Src:  image.NewUniform(overlayBorderedOutline),
				Face: face,
				Dot:  fixed.P(x+dx, baseY+dy),
			}
			d.DrawString(text)
		}
	}
	drawPlainOverlayText(dst, text, x, y, face, overlayBorderedFill)
}

func fontMeasureString(face font.Face, text string) int {
	return font.MeasureString(face, text).Ceil()
}

func drawOverlayText(dst *image.RGBA, text string, x, y int, face font.Face, col color.Color) {
	if face == nil || text == "" {
		return
	}
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, y+int(face.Metrics().Ascent.Ceil())),
	}
	shadow := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.RGBA{0, 0, 0, 160}),
		Face: face,
		Dot:  fixed.P(x+2, y+2+int(face.Metrics().Ascent.Ceil())),
	}
	shadow.DrawString(text)
	d.DrawString(text)
}

func drawOverlayTextRight(dst *image.RGBA, text string, rightX, y int, face font.Face, col color.Color) {
	if face == nil || text == "" {
		return
	}
	width := font.MeasureString(face, text).Ceil()
	drawOverlayText(dst, text, rightX-width, y, face, col)
}
