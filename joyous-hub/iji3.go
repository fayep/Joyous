package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"

	"github.com/pierrec/lz4/v4"

	"joyous-hub/inkjoybridge"
)

// IJI3 is the InkJoy playback container: a 16-byte header ("IJI3" + W(BE u16)
// + H(BE u16) + rawSize(LE u32) + CRC(LE u16) + flags(LE u16)) and the plane,
// LZ4-block compressed when flags has iji3FlagLZ4. The cloud renders the
// 28.5" in it (2160x3060 8bpp, flags 0x0005) — the same format
// writeInkJoy28IJI3 produces — and other panels may get it too, so a relayed
// play is checked by its header, not by one panel's byte count.
//
// The pixel-size flags (ij_epd 1.5.3's header parser): 8bpp gives a raw size
// of W*H, 16bpp W*H*2, neither W/2*H (4-bit), both is invalid. The play path
// takes only LZ4 with 8 or 16bpp. From 1.5.3 the 10" accepts its raw hi/lo
// .bin wrapped this way (1600x1200, 16bpp), which is all writeInkJoy10IJI3
// does: the pixels are unchanged.
const (
	iji3HeaderLen = 16
	iji3FlagLZ4   = 0x0001
	iji3Flag8bpp  = 0x0004
	iji3Flag16bpp = 0x0008
	iji3MaxRaw    = 64 << 20
)

func isIJI3(b []byte) bool { return len(b) >= 4 && string(b[:4]) == "IJI3" }

// writeIJI3 wraps raw in the IJI3 container, LZ4-block compressed, with the
// CRC over the uncompressed bytes. flags must include iji3FlagLZ4.
//
// It uses LZ4 HC level 1: on a 28.5" plane, level 9 was 0.7% smaller (about
// 30 ms of the frame's download) for 3x the encode time (745 vs 234 ms on
// m1ni), while plain fast LZ4 was 20% larger (~0.8 s more download).
func writeIJI3(w, h int, flags uint16, raw []byte) ([]byte, error) {
	return writeIJI3Comp(w, h, flags, raw, func(src, dst []byte) (int, error) {
		return lz4.CompressBlockHC(src, dst, lz4.Level1, nil, nil)
	})
}

// writeIJI3Fast is writeIJI3 with fast (non-HC) LZ4: for our own caches,
// where encode time matters and nothing is downloaded.
func writeIJI3Fast(w, h int, flags uint16, raw []byte) ([]byte, error) {
	return writeIJI3Comp(w, h, flags, raw, func(src, dst []byte) (int, error) {
		return lz4.CompressBlock(src, dst, nil)
	})
}

func writeIJI3Comp(w, h int, flags uint16, raw []byte, compress func(src, dst []byte) (int, error)) ([]byte, error) {
	crc := crc16CCITT(raw)
	comp := make([]byte, lz4.CompressBlockBound(len(raw)))
	n, err := compress(raw, comp)
	if err != nil {
		return nil, fmt.Errorf("iji3: lz4 compress: %w", err)
	}
	if n == 0 {
		return nil, fmt.Errorf("iji3: lz4 block incompressible (%d bytes)", len(raw))
	}
	out := make([]byte, iji3HeaderLen+n)
	copy(out[0:4], "IJI3")
	binary.BigEndian.PutUint16(out[4:6], uint16(w))
	binary.BigEndian.PutUint16(out[6:8], uint16(h))
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(raw)))
	binary.LittleEndian.PutUint16(out[12:14], crc)
	binary.LittleEndian.PutUint16(out[14:16], flags)
	copy(out[iji3HeaderLen:], comp[:n])
	return out, nil
}

// writeInkJoy10IJI3 wraps a 10" raw .bin (1600x1200, 2 bytes per pixel) as an
// IJI3 play for firmware that takes it (inkjoybridge.InkJoy10TakesIJI3).
func writeInkJoy10IJI3(bin []byte) ([]byte, error) {
	if len(bin) != frameW*frameH*2 {
		return nil, fmt.Errorf("iji3: 10\" .bin is %d bytes, want %d", len(bin), frameW*frameH*2)
	}
	return writeIJI3(frameW, frameH, iji3FlagLZ4|iji3Flag16bpp, bin)
}

// inkjoyBinPlayBytes is what a frame downloads for a 10"-layout .bin: wrapped
// as IJI3 when its firmware takes that (the frame recognises the magic itself,
// so the play payload doesn't change), else the raw .bin.
func inkjoyBinPlayBytes(hardwareModel int, firmware string, bin []byte) ([]byte, error) {
	if !inkjoybridge.InkJoy10TakesIJI3(hardwareModel, firmware) {
		return bin, nil
	}
	return writeInkJoy10IJI3(bin)
}

// isInkJoy10IJI3 reports whether b's header is a wrapped 10" .bin
// (1600x1200 16bpp), judged from the header alone.
func isInkJoy10IJI3(b []byte) bool {
	if !isIJI3(b) || len(b) < iji3HeaderLen {
		return false
	}
	return int(binary.BigEndian.Uint16(b[4:6])) == frameW &&
		int(binary.BigEndian.Uint16(b[6:8])) == frameH &&
		binary.LittleEndian.Uint16(b[14:16])&iji3Flag16bpp != 0
}

// unwrapInkJoy10IJI3 returns the raw .bin inside a wrapped 10" IJI3, so the
// .bin readers (previews, transitions) work on either form; anything else is
// returned unchanged.
func unwrapInkJoy10IJI3(b []byte) ([]byte, error) {
	if !isInkJoy10IJI3(b) {
		return b, nil
	}
	_, _, _, raw, err := parseIJI3(b)
	if err != nil {
		return nil, err
	}
	if len(raw) != frameW*frameH*2 {
		return nil, fmt.Errorf("iji3: 10\" plane is %d bytes, want %d", len(raw), frameW*frameH*2)
	}
	return raw, nil
}

// parseIJI3 validates an IJI3 container (header, decompression, CRC over the
// uncompressed plane) and returns its geometry, flags and raw plane.
func parseIJI3(b []byte) (w, h int, flags uint16, raw []byte, err error) {
	if !isIJI3(b) || len(b) < iji3HeaderLen {
		return 0, 0, 0, nil, fmt.Errorf("iji3: no IJI3 header")
	}
	w = int(binary.BigEndian.Uint16(b[4:6]))
	h = int(binary.BigEndian.Uint16(b[6:8]))
	rawSize := int(binary.LittleEndian.Uint32(b[8:12]))
	crc := binary.LittleEndian.Uint16(b[12:14])
	flags = binary.LittleEndian.Uint16(b[14:16])
	if w == 0 || h == 0 || rawSize == 0 || rawSize > iji3MaxRaw {
		return 0, 0, 0, nil, fmt.Errorf("iji3: bad header %dx%d raw %d", w, h, rawSize)
	}
	body := b[iji3HeaderLen:]
	if flags&iji3FlagLZ4 != 0 {
		raw = make([]byte, rawSize)
		n, err := lz4.UncompressBlock(body, raw)
		if err != nil {
			return 0, 0, 0, nil, fmt.Errorf("iji3: lz4: %w", err)
		}
		if n != rawSize {
			return 0, 0, 0, nil, fmt.Errorf("iji3: lz4 gave %d bytes, header says %d", n, rawSize)
		}
	} else {
		if len(body) != rawSize {
			return 0, 0, 0, nil, fmt.Errorf("iji3: body %d bytes, header says %d", len(body), rawSize)
		}
		raw = body
	}
	if got := crc16CCITT(raw); got != crc {
		return 0, 0, 0, nil, fmt.Errorf("iji3: crc %04x, header says %04x", got, crc)
	}
	return w, h, flags, raw, nil
}

// iji3PreviewJPEG renders an IJI3 play as a display preview. Only the 28.5"
// plane layout is known (see packInkJoy28Plane); other geometries error.
// portrait=false means the frame hangs landscape, so the panel-native image
// is rotated back upright.
func iji3PreviewJPEG(b []byte, portrait bool) ([]byte, error) {
	w, h, flags, raw, err := parseIJI3(b)
	if err != nil {
		return nil, err
	}
	if w != ij28W || h != ij28H || flags&iji3Flag8bpp == 0 || len(raw) != ij28W*ij28H {
		return nil, fmt.Errorf("iji3: no preview decoder for %dx%d flags %#04x", w, h, flags)
	}
	var codeToIndex [8]int
	for i := range codeToIndex {
		codeToIndex[i] = 1 // unknown code → white
	}
	for i, c := range hiBytes8 {
		codeToIndex[c&7] = i
	}
	codes := unpackInkJoy28Plane(raw)
	img := image.NewRGBA(image.Rect(0, 0, ij28W, ij28H))
	for y, row := range codes {
		for x, c := range row {
			p := paletteInkJoy28Display[codeToIndex[c&7]]
			o := img.PixOffset(x, y)
			img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = uint8(p[0]), uint8(p[1]), uint8(p[2]), 255
		}
	}
	var out image.Image = img
	if !portrait {
		out = rotate90(img) // undo inkjoy28PanelImage's CCW rotate
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaleInkJoyDisplayPreview(out), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// unpackInkJoy28Plane inverts packInkJoy28Plane, returning the upright
// 2160x3060 grid of panel ink codes (each byte's low 3 bits).
func unpackInkJoy28Plane(plane []byte) [][]byte {
	idx := unpackInkJoy28PlaneBytes(plane)
	for _, row := range idx {
		for x := range row {
			row[x] &= 7
		}
	}
	return idx
}

// unpackInkJoy28PlaneBytes undoes the panel scan, returning each pixel's whole
// byte: ink code in the low 3 bits, transition step in the upper 5.
func unpackInkJoy28PlaneBytes(plane []byte) [][]byte {
	idx := make([][]byte, ij28H)
	for i := range idx {
		idx[i] = make([]byte, ij28W)
	}
	for i := 0; i < ij28H/2; i++ {
		for c := 0; c < ij28W; c++ {
			w := binary.BigEndian.Uint16(plane[(i*ij28W+c)*2:])
			idx[2*i][ij28W-1-c] = byte(w >> 8)
			idx[2*i+1][ij28W-1-c] = byte(w)
		}
	}
	return idx
}

// playBinWipe extracts a play image's refresh transition as a wipe image in
// the embedded wipes' format (8-bit gray, value = step*8, so 0..248):
//   - 10" raw .bin: the lo byte of each pixel (rows stored bottom-to-top,
//     see applyLoToBin), 1600x1200.
//   - 28.5" IJI3: the upper 5 bits of each pixel byte (byte & 0xF8), upright
//     panel-native 2160x3060.
func playBinWipe(bin []byte) (*image.Gray, error) {
	bin, err := unwrapInkJoy10IJI3(bin)
	if err != nil {
		return nil, err
	}
	if isIJI3(bin) {
		w, h, flags, raw, err := parseIJI3(bin)
		if err != nil {
			return nil, err
		}
		if w != ij28W || h != ij28H || flags&iji3Flag8bpp == 0 || len(raw) != ij28W*ij28H {
			return nil, fmt.Errorf("iji3: no transition decoder for %dx%d flags %#04x", w, h, flags)
		}
		g := image.NewGray(image.Rect(0, 0, ij28W, ij28H))
		for y, row := range unpackInkJoy28PlaneBytes(raw) {
			for x, b := range row {
				g.Pix[y*g.Stride+x] = b & 0xF8
			}
		}
		return g, nil
	}
	if len(bin) != frameW*frameH*2 {
		return nil, fmt.Errorf("bin size %d: not a 10\" .bin", len(bin))
	}
	g := image.NewGray(image.Rect(0, 0, frameW, frameH))
	i := 0
	for row := frameH - 1; row >= 0; row-- {
		for x := range frameW {
			g.Pix[row*g.Stride+x] = bin[i+1]
			i += 2
		}
	}
	return g, nil
}
