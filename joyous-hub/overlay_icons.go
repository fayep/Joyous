package main

import (
	"image"
	"image/color"
	"strings"

	"golang.org/x/image/font"
)

const overlayIconRainRune = '\uE000'

// overlayRainGlyph is the template value for {{.Rain}}; the renderer draws strokes for it.
func overlayRainGlyph() string {
	return string(overlayIconRainRune)
}

type overlayLineSegment struct {
	text string
	rain bool
}

func overlayLineSegments(s string) []overlayLineSegment {
	if s == "" {
		return nil
	}
	var segs []overlayLineSegment
	var buf strings.Builder
	flushText := func() {
		if buf.Len() == 0 {
			return
		}
		segs = append(segs, overlayLineSegment{text: buf.String()})
		buf.Reset()
	}
	for _, r := range s {
		if r == overlayIconRainRune {
			flushText()
			segs = append(segs, overlayLineSegment{rain: true})
			continue
		}
		buf.WriteRune(r)
	}
	flushText()
	return segs
}

func overlayIconSize(fontPx int) int {
	if fontPx < 14 {
		return 14
	}
	return fontPx
}

func overlayIconGap(fontPx int) int {
	gap := fontPx / 6
	if gap < 2 {
		return 2
	}
	return gap
}

func overlayLineContentWidth(ln overlayLine) int {
	if ln.text == "" {
		return 0
	}
	w := 0
	iconW := overlayIconSize(ln.fontPx)
	gap := overlayIconGap(ln.fontPx)
	trailingGap := false
	for _, seg := range overlayLineSegments(ln.text) {
		if seg.rain {
			// Mirror drawOverlayLineContent: a rain icon advances by iconW+gap.
			w += iconW + gap
			trailingGap = true
			continue
		}
		if ln.face != nil && seg.text != "" {
			w += font.MeasureString(ln.face, seg.text).Ceil()
			trailingGap = false
		}
	}
	// Drop the gap only when the line *ends* with a rain icon (trailing space);
	// a text-only line never added a gap, so subtracting it undercounts width.
	if trailingGap && w > gap {
		w -= gap
	}
	return w
}

func drawOverlayLineContent(dst *image.RGBA, x, y int, ln overlayLine, col color.Color, bordered bool) int {
	if ln.text == "" {
		return x
	}
	iconW := overlayIconSize(ln.fontPx)
	gap := overlayIconGap(ln.fontPx)
	for _, seg := range overlayLineSegments(ln.text) {
		if seg.rain {
			drawOverlayRainIcon(dst, x, y, iconW, ln.fontPx, col, bordered)
			x += iconW + gap
			continue
		}
		if seg.text == "" {
			continue
		}
		if bordered {
			drawBorderedOverlayText(dst, seg.text, x, y, ln.face, float64(ln.fontPx))
		} else {
			drawPlainOverlayText(dst, seg.text, x, y, ln.face, col)
		}
		if ln.face != nil {
			x += font.MeasureString(ln.face, seg.text).Ceil()
		}
	}
	return x
}

func drawOverlayRainIcon(dst *image.RGBA, x, y, width, fontPx int, col color.Color, bordered bool) {
	iconH := overlayRainIconHeight(width)
	top := y
	if fontPx > 0 && iconH < fontPx {
		top = y + (fontPx-iconH)/4
	}
	if bordered {
		drawBorderedRainIcon(dst, x, top, width, fontPx)
		return
	}
	drawRainCloudIcon(dst, x, top, width, col, rainCloudStrokeWidth)
}

// drawBorderedRainIcon outlines the icon like drawBorderedOverlayText outlines
// text: black copies offset by up to the text's outline step under the white
// icon, so it gets the same solid ring. (A wider
// black stroke under the white one left about 1.5px of soft edge, which
// stamping to black/white ink mostly dropped.)
func drawBorderedRainIcon(dst *image.RGBA, x, y, width, fontPx int) {
	// Every offset out to the step, not just the eight at it: the rain
	// strokes are thin enough that a 2px step would leave gaps at their tips.
	step := overlayTextOutlineStep(float64(fontPx))
	outline := renderRainCloudSVG(width, overlayBorderedOutline, rainCloudStrokeWidth)
	for dy := -step; dy <= step; dy++ {
		for dx := -step; dx <= step; dx++ {
			if dx != 0 || dy != 0 {
				blitRainCloudIcon(dst, outline, x+dx, y+dy)
			}
		}
	}
	drawRainCloudIcon(dst, x, y, width, overlayBorderedFill, rainCloudStrokeWidth)
}
