//go:build !(darwin && cgo)

package main

import "image"

// visionFaceWidths is unavailable off macOS (or without cgo); callers fall
// back to the skin-colour heuristic.
func visionFaceWidths(img image.Image, minConf float64) ([]float64, bool) {
	return nil, false
}

// visionFaceBoxes is unavailable off macOS (or without cgo).
func visionFaceBoxes(img image.Image, minConf float64) ([]faceBox, bool) {
	return nil, false
}
