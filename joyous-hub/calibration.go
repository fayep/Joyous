package main

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
)

//go:embed calibration/inkjoy-white.png calibration/inkjoy-green.png
var calibrationFS embed.FS

const (
	inkjoyWhiteFile           = "calibration/inkjoy-white.png"
	inkjoyGreenFile           = "calibration/inkjoy-green.png"
	inkjoyWhiteName           = "color-primaries-white-prime-1600x1200.png"
	inkjoyGreenName           = "color-primaries-green-blend-1600x1200.png"
	inkjoyGreenPetalsName     = "color-primaries-green-petals-1600x1200.png"
	inkjoyGreenUniformName    = "color-primaries-green-uniform-248-1600x1200.png"
	inkjoyLoLadderName        = "color-primaries-lo-ladder-1600x1200.png"
	inkjoyBlackUniform248Name = "color-primaries-black-uniform-248-1600x1200.png"
)

func isProgrammaticInkJoyCalibration(name string) bool {
	return isLoLadderPrimariesCalibration(name) || isBlackUniform248Calibration(name)
}

func isBlackUniform248Calibration(name string) bool {
	return strings.EqualFold(name, inkjoyBlackUniform248Name)
}

func isLoLadderPrimariesCalibration(name string) bool {
	return strings.EqualFold(name, inkjoyLoLadderName)
}

// inkjoyCalibrationPNG is the default 6-ink InkJoy primaries grid (1600x1200),
// for previews with no device; sends draw one per device (inkjoyCalibrationChart).
func inkjoyCalibrationPNG() ([]byte, error) {
	return primariesChartPNG("InkJoy", colorNames, PaletteInkJoySend[:], frameW, frameH)
}

func inkjoyWhitePNG() ([]byte, error) {
	return calibrationFS.ReadFile(inkjoyWhiteFile)
}

func inkjoyGreenPNG() ([]byte, error) {
	return calibrationFS.ReadFile(inkjoyGreenFile)
}

// samsungCalibrationPNG is the Samsung primaries grid at w x h (the frame's
// display profile, so portrait frames get a portrait chart).
func samsungCalibrationPNG(w, h int) ([]byte, error) {
	return primariesChartPNG("Samsung", colorNames, PaletteSamsungSend[:], w, h)
}

func inkjoyBlackUniform248PNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, frameW, frameH))
	black := color.RGBA{0, 0, 0, 255}
	for y := range frameH {
		for x := range frameW {
			img.Set(x, y, black)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func loLadderPrimariesPNG() ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, loLadderPrimariesPreviewImage()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func loLadderPrimariesPreviewImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, frameW, frameH))
	black := color.RGBA{0, 0, 0, 255}
	for y := range frameH {
		for x := range frameW {
			img.Set(x, y, black)
		}
	}
	hi, _ := buildLoLadderPrimariesGrids(frameW, frameH, 8, 4, 8, 6)
	for y := range frameH {
		for x := range frameW {
			primary := 0
			for i, hb := range hiBytes {
				if hi[y][x] == hb {
					primary = i
					break
				}
			}
			c := PaletteInkJoySend[primary]
			img.Set(x, y, color.RGBA{
				R: uint8(c[0]),
				G: uint8(c[1]),
				B: uint8(c[2]),
				A: 255,
			})
		}
	}
	return img
}

func calibrationKindValid(kind string) bool {
	return kind == "inkjoy" || kind == "inkjoy-white" || kind == "inkjoy-warm" || kind == "inkjoy-green" || kind == "inkjoy-lo-ladder" || kind == "inkjoy-black-248" || kind == "samsung"
}

func calibrationPNG(kind string) ([]byte, string, error) {
	switch kind {
	case "inkjoy":
		data, err := inkjoyCalibrationPNG()
		return data, "image/png", err
	case "inkjoy-white", "inkjoy-warm":
		data, err := inkjoyWhitePNG()
		return data, "image/png", err
	case "inkjoy-green":
		data, err := inkjoyGreenPNG()
		return data, "image/png", err
	case "inkjoy-lo-ladder":
		data, err := loLadderPrimariesPNG()
		return data, "image/png", err
	case "inkjoy-black-248":
		data, err := inkjoyBlackUniform248PNG()
		return data, "image/png", err
	case "samsung":
		data, err := samsungCalibrationPNG(samsungW, samsungH)
		return data, "image/png", err
	default:
		return nil, "", fmt.Errorf("unknown calibration kind %q", kind)
	}
}

func writeCalibrationPNG(w io.Writer, kind string) error {
	data, _, err := calibrationPNG(kind)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
