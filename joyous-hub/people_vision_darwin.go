//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework Vision
#import <Foundation/Foundation.h>
#import <Vision/Vision.h>

// visionFaces runs Apple Vision's human face detector on an encoded image and
// writes each face's width (fraction of image width) and confidence. Returns
// the number of faces, or -1 on error.
static int visionFaces(const void *buf, int len, float *widths, float *confs, int maxn) {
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
				widths[n] = (float)o.boundingBox.size.width;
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
	var cw, cc [maxn]C.float
	data := buf.Bytes()
	n := int(C.visionFaces(unsafe.Pointer(&data[0]), C.int(len(data)), &cw[0], &cc[0], maxn))
	if n < 0 {
		return nil, false
	}
	for i := 0; i < min(n, maxn); i++ {
		if float64(cc[i]) >= minConf {
			widths = append(widths, float64(cw[i]))
		}
	}
	return widths, true
}
