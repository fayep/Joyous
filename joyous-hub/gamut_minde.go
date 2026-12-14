package main

import "math"

// Minimum-ΔE gamut mapping: an out-of-reach colour becomes the closest colour
// (CIE76 ΔE, LAB distance) the inks can mix. The hull's surface is made of
// mixes of three inks, so it is sampled per ink triple on a coarse barycentric
// grid, and the best few samples are refined by a local pattern search.

type hullSurface struct {
	ok   bool // distances in scaled Oklab (linear-light hulls)
	dec  func([3]float64) [3]float64
	pal  [][3]float64
	tris [][3]int
	pts  []surfPt
}

type surfPt struct {
	lab  [3]float64
	tri  int
	u, v float64 // barycentric weights of the triangle's first two inks
}

const surfSteps = 16

func (h *inkHull) buildSurface(pal [][3]float64) *hullSurface {
	s := &hullSurface{pal: pal, dec: h.dec, ok: h.linear}
	n := len(pal)
	for i := range n {
		for j := i + 1; j < n; j++ {
			for k := j + 1; k < n; k++ {
				// On the surface: the triple's centroid lies on a face plane.
				c := [3]float64{(pal[i][0] + pal[j][0] + pal[k][0]) / 3, (pal[i][1] + pal[j][1] + pal[k][1]) / 3, (pal[i][2] + pal[j][2] + pal[k][2]) / 3}
				on := false
				for f, nrm := range h.n {
					if math.Abs(dot3(nrm, c)-h.d[f]) < 1e-3 {
						on = true
						break
					}
				}
				if !on {
					continue
				}
				t := len(s.tris)
				s.tris = append(s.tris, [3]int{i, j, k})
				for a := 0; a <= surfSteps; a++ {
					for b := 0; a+b <= surfSteps; b++ {
						u, v := float64(a)/surfSteps, float64(b)/surfSteps
						s.pts = append(s.pts, surfPt{s.dist(s.lab(t, u, v)), t, u, v})
					}
				}
			}
		}
	}
	return s
}

func (s *hullSurface) rgb(t int, u, v float64) [3]float64 {
	tr := s.tris[t]
	w := 1 - u - v
	var o [3]float64
	for k := range 3 {
		o[k] = u*s.pal[tr[0]][k] + v*s.pal[tr[1]][k] + w*s.pal[tr[2]][k]
	}
	return o
}

func (s *hullSurface) lab(t int, u, v float64) [3]float64 {
	return s.dec(s.rgb(t, u, v))
}

// Weights on ΔL² and ΔH² against ΔC². Plain ΔE (1, 1) took chroma at the
// expense of lightness: a pink ball (L*48) became dark red (L*32). Lightness
// at 9 keeps it within ~3 L* and lands pink on the panel's red + white mix
// (hue 32°, C* 14) instead of a grey at its own hue (C* 6); hue at 2 stops
// out-of-reach magenta turning red.
const minDEwL, minDEwH = 9.0, 2.0

func dist2(a, b [3]float64) float64 { return dist2w(a, b, minDEwL, minDEwH) }

func dist2w(a, b [3]float64, minDEwL, minDEwH float64) float64 {
	dL := a[0] - b[0]
	ca, cb := math.Hypot(a[1], a[2]), math.Hypot(b[1], b[2])
	dC := ca - cb
	dab2 := (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2])
	dH2 := max(0, dab2-dC*dC)
	return minDEwL*dL*dL + dC*dC + minDEwH*dH2
}

// nearest returns the reachable colour closest to lab.
func (s *hullSurface) nearest(lab [3]float64) [3]float64 {
	return s.nearestW(lab, minDEwL, minDEwH)
}

// nearestW is nearest with the given weights on ΔL² and ΔH².
func (s *hullSurface) nearestW(lab0 [3]float64, wL, wH float64) [3]float64 {
	dist2 := func(a, b [3]float64) float64 { return dist2w(a, b, wL, wH) }
	lab := s.dist(lab0)
	const keep = 3
	var best [keep]int
	var bd [keep]float64
	for i := range bd {
		bd[i] = math.Inf(1)
		best[i] = -1
	}
	for i, p := range s.pts {
		d := dist2(p.lab, lab)
		if d >= bd[keep-1] {
			continue
		}
		j := keep - 1
		for j > 0 && bd[j-1] > d {
			bd[j], best[j] = bd[j-1], best[j-1]
			j--
		}
		bd[j], best[j] = d, i
	}
	out, od := lab0, math.Inf(1)
	for _, bi := range best {
		if bi < 0 {
			continue
		}
		p := s.pts[bi]
		u, v, d := p.u, p.v, bd[0]
		d = dist2(p.lab, lab)
		step := 1.0 / surfSteps
		for range 24 {
			moved := false
			for _, m := range [6][2]float64{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, -1}, {-1, 1}} {
				nu, nv := u+m[0]*step, v+m[1]*step
				if nu < 0 || nv < 0 || nu+nv > 1 {
					continue
				}
				if nd := dist2(s.dist(s.lab(p.tri, nu, nv)), lab); nd < d {
					u, v, d, moved = nu, nv, nd, true
				}
			}
			if !moved {
				step /= 2
				if step < 1e-4 {
					break
				}
			}
		}
		if d < od {
			od, out = d, s.lab(p.tri, u, v)
		}
	}
	return out
}

// dist converts LAB to the space surface distances are measured in. Linear-
// light hulls use Oklab (scaled: L x100, a, b x400, so its chroma spans about
// what CIELAB's does): CIELAB's hue bends in the blues (sRGB blue sits at
// 306°, where a panel red + blue mix looks purple), so with red + blue
// correctly understood as purple, the closest-colour choice turned Snowdon's
// blue mountains violet. Oklab keeps blue hues perceptually constant.
func (s *hullSurface) dist(lab [3]float64) [3]float64 {
	if !s.ok {
		return lab
	}
	return oklabScaled(lab)
}

func oklabScaled(lab [3]float64) [3]float64 {
	c := labToLinearRGB(lab)
	l := math.Cbrt(0.4122214708*c[0] + 0.5363325363*c[1] + 0.0514459929*c[2])
	m := math.Cbrt(0.2119034982*c[0] + 0.6806995451*c[1] + 0.1073969566*c[2])
	q := math.Cbrt(0.0883024619*c[0] + 0.2817188376*c[1] + 0.6299787005*c[2])
	return [3]float64{
		100 * (0.2104542553*l + 0.7936177850*m - 0.0040720468*q),
		400 * (1.9779984951*l - 2.4285922050*m + 0.4505937099*q),
		400 * (0.0259040371*l + 0.7827717662*m - 0.8086757660*q),
	}
}
