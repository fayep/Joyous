//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework Vision
#import <Foundation/Foundation.h>
#import <Vision/Vision.h>

// visionFaces runs Apple Vision's human face detector on an encoded image and
// writes each face's box (x, y, width, height as fractions of the image, origin
// bottom left) and confidence. Returns the number of faces, or -1 on error.
static int visionFaces(const void *buf, int len, float *boxes, float *confs, int maxn) {
	@autoreleasepool {
		NSData *d = [NSData dataWithBytes:buf length:(NSUInteger)len];
		VNDetectFaceRectanglesRequest *req = [[VNDetectFaceRectanglesRequest alloc] init];
		VNImageRequestHandler *h = [[VNImageRequestHandler alloc] initWithData:d options:@{}];
		NSError *err = nil;
		if (![h performRequests:@[req] error:&err]) {
			return -1;
		}
		int n = 0;
		for (VNFaceObservation *o in req.results) {
			if (n < maxn) {
				boxes[4*n] = (float)o.boundingBox.origin.x;
				boxes[4*n+1] = (float)o.boundingBox.origin.y;
				boxes[4*n+2] = (float)o.boundingBox.size.width;
				boxes[4*n+3] = (float)o.boundingBox.size.height;
				confs[n] = o.confidence;
			}
			n++;
		}
		return n;
	}
}
*/
import "C"

import (
	"bytes"
	"image"
	"image/png"
	"unsafe"
)

// visionFaceWidths returns the width (fraction of image width) of each face
// Apple Vision finds at or above minConf. ok is false if Vision failed.
func visionFaceWidths(img image.Image, minConf float64) (widths []float64, ok bool) {
	boxes, ok := visionFaceBoxes(img, minConf)
	for _, b := range boxes {
		widths = append(widths, b.w)
	}
	return widths, ok
}

// visionFaceBoxes returns the box of each face Apple Vision finds at or above
// minConf, as fractions of the image with the origin top left. ok is false if
// Vision failed.
func visionFaceBoxes(img image.Image, minConf float64) (boxes []faceBox, ok bool) {
	small := img
	if b := img.Bounds(); max(b.Dx(), b.Dy()) > peopleVisionMaxSide {
		w, h := b.Dx(), b.Dy()
		if w >= h {
			h, w = h*peopleVisionMaxSide/w, peopleVisionMaxSide
		} else {
			w, h = w*peopleVisionMaxSide/h, peopleVisionMaxSide
		}
		small = resizeTo(img, max(w, 1), max(h, 1))
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, small); err != nil {
		return nil, false
	}
	const maxn = 64
	var cb [4 * maxn]C.float
	var cc [maxn]C.float
	data := buf.Bytes()
	n := int(C.visionFaces(unsafe.Pointer(&data[0]), C.int(len(data)), &cb[0], &cc[0], maxn))
	if n < 0 {
		return nil, false
	}
	for i := 0; i < min(n, maxn); i++ {
		if float64(cc[i]) >= minConf {
			x, y, w, h := float64(cb[4*i]), float64(cb[4*i+1]), float64(cb[4*i+2]), float64(cb[4*i+3])
			boxes = append(boxes, faceBox{x: x, y: 1 - y - h, w: w, h: h})
		}
	}
	return boxes, true
}
