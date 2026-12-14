package main

import (
	"math"
	"sync"
)

// Ink quadruples. A colour inside the panel's gamut is a blend of some four
// inks; error diffusion that may pick any ink drifts towards whichever are
// nearest, and can draw a violet with black, white and blue dots instead of
// red and blue ones, or skin with brown. Following tetrahedral colour
// halftoning, the gamut is split into non-overlapping tetrahedra of inks
// (Delaunay) and each pixel's ink choice is restricted to the four inks of
// the tetrahedron containing its target colour.
//
// Tabulated per palette on a 65^3 RGB grid; grid points just outside the
// gamut take the tetrahedron of their nearest reachable colour.
const quadGrid = 65

type inkQuads struct {
	mask   []uint8
	linear bool
}

var inkQuadsCache sync.Map

func inkQuadsFor(pal [][3]float64) *inkQuads { return inkQuadsForSpace(pal, false) }

// inkQuadsForSpace: with linear, the tetrahedra are built on the inks'
// linear-light values and maskFor takes encoded RGB and linearises it.
func inkQuadsForSpace(pal [][3]float64, linear bool) *inkQuads {
	var key [9][3]float64
	copy(key[:], pal)
	if linear {
		key[8][0] = 1
	}
	if v, ok := inkQuadsCache.Load(key); ok {
		return v.(*inkQuads)
	}
	v, _ := inkQuadsCache.LoadOrStore(key, buildInkQuads(pal, linear))
	return v.(*inkQuads)
}

func buildInkQuads(encPal [][3]float64, linear bool) *inkQuads {
	hull := inkHullForSpace(encPal, linear)
	pal := hull.pal
	n := len(pal)
	lum := make([]float64, n)
	for i, p := range pal {
		lum[i] = hull.dec(p)[0]
	}
	// Non-overlapping quadruples: the Delaunay tetrahedralisation of the ink
	// colours (a 4-ink set is a tetrahedron when no other ink lies inside its
	// circumsphere). Neighbouring tetrahedra share a face, so crossing between
	// them swaps one ink at the point its share is zero: no texture seams.
	type quad struct {
		ix     [4]int
		spread float64
	}
	var quads []quad
	for a := range n {
		for b := a + 1; b < n; b++ {
			for c := b + 1; c < n; c++ {
				for d := c + 1; d < n; d++ {
					ix := [4]int{a, b, c, d}
					centre, r2, ok := circumsphere(pal[a], pal[b], pal[c], pal[d])
					if !ok {
						continue
					}
					empty := true
					for m := range n {
						if m == a || m == b || m == c || m == d {
							continue
						}
						if dd := sub3(pal[m], centre); dot3(dd, dd) < r2*(1-1e-9) {
							empty = false
							break
						}
					}
					if !empty {
						continue
					}
					lo, hi := math.Inf(1), math.Inf(-1)
					for _, i := range ix {
						lo, hi = min(lo, lum[i]), max(hi, lum[i])
					}
					quads = append(quads, quad{ix, hi - lo})
				}
			}
		}
	}
	q := &inkQuads{mask: make([]uint8, quadGrid*quadGrid*quadGrid), linear: linear}
	hull.tableOnce.Do(hull.buildMapTable)
	step := 255.0 / (quadGrid - 1)
	parallelRows(quadGrid, func(r0, r1 int) {
		for ri := r0; ri < r1; ri++ {
			for gi := range quadGrid {
				for bi := range quadGrid {
					t := [3]float64{float64(ri) * step, float64(gi) * step, float64(bi) * step}
					if !hull.contains(t, gamutMapTol) {
						// Outside: pixels here are mapped colours rounded onto
						// the grid; use the nearest reachable colour.
						t = hull.enc(hull.mapped(hull.dec(t)))
					}
					// The tetrahedron t is most nearly inside: the one whose
					// smallest blend weight is largest (>= 0 when it contains t).
					best, bestW := uint8(0), math.Inf(-1)
					for _, qd := range quads {
						w, ok := minBarycentric(t, pal[qd.ix[0]], pal[qd.ix[1]], pal[qd.ix[2]], pal[qd.ix[3]])
						if !ok || w <= bestW {
							continue
						}
						var m uint8
						for _, i := range qd.ix {
							m |= 1 << i
						}
						best, bestW = m, w
					}
					q.mask[(ri*quadGrid+gi)*quadGrid+bi] = best
				}
			}
		}
	})
	return q
}

// minBarycentric is the smallest of t's four blend weights in the
// tetrahedron p0..p3 (negative when t is outside it).
func minBarycentric(t, p0, p1, p2, p3 [3]float64) (float64, bool) {
	u, v, w := sub3(p1, p0), sub3(p2, p0), sub3(p3, p0)
	det := dot3(u, cross3(v, w))
	if math.Abs(det) < 1e-6 {
		return 0, false
	}
	r := sub3(t, p0)
	l1 := dot3(r, cross3(v, w)) / det
	l2 := dot3(u, cross3(r, w)) / det
	l3 := dot3(u, cross3(v, r)) / det
	return min(1-l1-l2-l3, l1, l2, l3), true
}

// maskFor is the ink set for an RGB colour (0 if no quadruple contains it).
func (q *inkQuads) maskFor(rgb [3]float64) uint8 {
	if q.linear {
		rgb = [3]float64{lin255(rgb[0]), lin255(rgb[1]), lin255(rgb[2])}
	}
	var g [3]int
	for k, v := range rgb {
		g[k] = max(0, min(quadGrid-1, int(v*(quadGrid-1)/255+0.5)))
	}
	return q.mask[(g[0]*quadGrid+g[1])*quadGrid+g[2]]
}

// circumsphere of four points; ok is false if they are (nearly) coplanar.
func circumsphere(p0, p1, p2, p3 [3]float64) (centre [3]float64, r2 float64, ok bool) {
	a, b, c := sub3(p1, p0), sub3(p2, p0), sub3(p3, p0)
	det := 2 * dot3(a, cross3(b, c))
	if math.Abs(det) < 1e-6 {
		return centre, 0, false
	}
	aa, bb, cc := dot3(a, a), dot3(b, b), dot3(c, c)
	bc, ca, ab := cross3(b, c), cross3(c, a), cross3(a, b)
	for k := range 3 {
		centre[k] = p0[k] + (aa*bc[k]+bb*ca[k]+cc*ab[k])/det
	}
	d := sub3(centre, p0)
	return centre, dot3(d, d), true
}
