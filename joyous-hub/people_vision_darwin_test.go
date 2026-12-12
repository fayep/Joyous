//go:build darwin && cgo

package main

import (
	"image"
	"image/color"
	"testing"
)

// Vision is a face detector, not a colour test: a skin-coloured field that
// fooled the old heuristic has no face.
func TestVisionNoFaceOnSkinField(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for i := 0; i < len(img.Pix); i += 4 {
		c := color.RGBA{210, 160, 140, 255}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	widths, ok := visionFaceWidths(img, peopleMinFaceConf)
	if !ok {
		t.Fatal("Vision request failed")
	}
	if len(widths) != 0 || detectPeopleLikely(img) {
		t.Fatalf("faces in a flat skin field: %v", widths)
	}
}
