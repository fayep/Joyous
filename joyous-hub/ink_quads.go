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
// The tetrahedra are built on the inks' linear-light colours (side-by-side
// dots average as light). Tabulated per palette on a 65^3 linear-light grid;
// grid points just outside the gamut take the tetrahedron of their nearest
// reachable colour.
const quadGrid = 65

// quadOutsideTol: a colour this far outside every tetrahedron overlapping its
// cell (in blend weight) is outside the gamut and takes the node table, the
// tetrahedron of its nearest reachable colour.
const quadOutsideTol = 0.02

type inkQuads struct {
	mask []uint8 // per grid node: the fallback for colours outside the gamut
	// Per grid cell (quadGrid-1 per axis), the tetrahedra overlapping it
	// (cellQuads[cellStart[c]:cellStart[c+1]]): a pixel's tetrahedron is
	// chosen by its own colour, not the nearest node's. Taking the node's
	// let a pixel near a shared face get the inks of a tetrahedron its colour
	// is outside of; on Mum's forehead (28.5") the ink set flipped between
	// red and khaki in grid-cell blocks, the error those inks couldn't pay
	// back piled up, and smooth skin rendered as crackle and veins.
	cellStart []int32
	cellQuads []uint8
	tets      []quadTet
}

// quadTet is one tetrahedron of inks with its barycentric map: the blend
// weights of x are inv·(x - p0) for inks 1-3 and 1 minus their sum for ink 0.
type quadTet struct {
	p0   [3]float64
	inv  [3][3]float64
	mask uint8
}

func (t *quadTet) minWeight(x [3]float64) float64 {
	r := sub3(x, t.p0)
	var l [3]float64
	for i := range 3 {
		l[i] = dot3(t.inv[i], r)
	}
	return min(1-l[0]-l[1]-l[2], l[0], l[1], l[2])
}

func (t *quadTet) weights(x [3]float64) [4]float64 {
	r := sub3(x, t.p0)
	var l [3]float64
	for i := range 3 {
		l[i] = dot3(t.inv[i], r)
	}
	return [4]float64{1 - l[0] - l[1] - l[2], l[0], l[1], l[2]}
}

// newQuadTet builds the barycentric map of p0..p3; ok is false when they are
// (nearly) coplanar.
func newQuadTet(p0, p1, p2, p3 [3]float64, mask uint8) (quadTet, bool) {
	u, v, w := sub3(p1, p0), sub3(p2, p0), sub3(p3, p0)
	det := dot3(u, cross3(v, w))
	if math.Abs(det) < 1e-6 {
		return quadTet{}, false
	}
	// Rows of the inverse of the matrix with columns u, v, w.
	vw, wu, uv := cross3(v, w), cross3(w, u), cross3(u, v)
	t := quadTet{p0: p0, mask: mask}
	for k := range 3 {
		t.inv[0][k], t.inv[1][k], t.inv[2][k] = vw[k]/det, wu[k]/det, uv[k]/det
	}
	return t, true
}

var inkQuadsCache sync.Map

// inkQuadsFor returns the (cached) quadruples of an sRGB palette.
func inkQuadsFor(pal [][3]float64) *inkQuads {
	var key [8][3]float64
	copy(key[:], pal)
	if v, ok := inkQuadsCache.Load(key); ok {
		return v.(*inkQuads)
	}
	v, _ := inkQuadsCache.LoadOrStore(key, buildInkQuads(pal))
	return v.(*inkQuads)
}

func buildInkQuads(encPal [][3]float64) *inkQuads {
	hull := inkHullFor(encPal)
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
	hull.tableOnce.Do(hull.buildMapTable)
	step := 255.0 / (quadGrid - 1)
	q := &inkQuads{mask: make([]uint8, quadGrid*quadGrid*quadGrid)}
	for _, qd := range quads {
		var m uint8
		for _, i := range qd.ix {
			m |= 1 << i
		}
		if t, ok := newQuadTet(pal[qd.ix[0]], pal[qd.ix[1]], pal[qd.ix[2]], pal[qd.ix[3]], m); ok {
			q.tets = append(q.tets, t)
		}
	}
	// A tetrahedron overlaps a cell unless one of its blend weights is
	// negative at all eight corners (that face's plane separates them).
	const nc = quadGrid - 1
	cellLists := make([][]uint8, nc*nc*nc)
	parallelRows(nc, func(r0, r1 int) {
		for ri := r0; ri < r1; ri++ {
			for gi := range nc {
				for bi := range nc {
					var list []uint8
					for ti := range q.tets {
						var maxW [4]float64
						for k := range maxW {
							maxW[k] = math.Inf(-1)
						}
						for c := range 8 {
							x := [3]float64{
								float64(ri+c>>2&1) * step,
								float64(gi+c>>1&1) * step,
								float64(bi+c&1) * step,
							}
							w := q.tets[ti].weights(x)
							for k := range 4 {
								maxW[k] = max(maxW[k], w[k])
							}
						}
						if min(maxW[0], maxW[1], maxW[2], maxW[3]) >= 0 {
							list = append(list, uint8(ti))
						}
					}
					cellLists[(ri*nc+gi)*nc+bi] = list
				}
			}
		}
	})
	q.cellStart = make([]int32, len(cellLists)+1)
	for c, l := range cellLists {
		q.cellStart[c+1] = q.cellStart[c] + int32(len(l))
		q.cellQuads = append(q.cellQuads, l...)
	}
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

// maskFor is the ink set for an sRGB colour (0-255): the inks of the
// tetrahedron containing it (or most nearly containing it, just outside the
// gamut); 0 if none is known.
func (q *inkQuads) maskFor(rgb [3]float64) uint8 {
	rgb = [3]float64{lin255(rgb[0]), lin255(rgb[1]), lin255(rgb[2])}
	const nc = quadGrid - 1
	var c [3]int
	for k, v := range rgb {
		c[k] = max(0, min(nc-1, int(v*nc/255)))
	}
	ci := (c[0]*nc+c[1])*nc + c[2]
	if lo, hi := q.cellStart[ci], q.cellStart[ci+1]; lo < hi {
		best, bestW := uint8(0), math.Inf(-1)
		for _, ti := range q.cellQuads[lo:hi] {
			t := &q.tets[ti]
			if w := t.minWeight(rgb); w > bestW {
				best, bestW = t.mask, w
			}
		}
		if bestW >= -quadOutsideTol {
			return best
		}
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
