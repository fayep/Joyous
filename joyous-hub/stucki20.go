package main

import (
	"fmt"
	"image"
	"math"
	"sync"
)

var stucki20LabCache sync.Map // paletteCacheKey → [][3]float64

// stucki20Labs returns unique LAB colors achievable as the average of four P2 inks
// in a 2×2 Stucki tile (6^4 tuples, deduped — 126 multisets for six inks).
func stucki20Labs(display [][3]float64) [][3]float64 {
	key := paletteCacheKey(display)
	if v, ok := stucki20LabCache.Load(key); ok {
		return v.([][3]float64)
	}
	labs := buildStucki20Labs(display)
	stucki20LabCache.Store(key, labs)
	return labs
}

func buildStucki20Labs(display [][3]float64) [][3]float64 {
	seen := make(map[[3]uint32]struct{})
	var labs [][3]float64
	n := len(display)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			for k := 0; k < n; k++ {
				for l := 0; l < n; l++ {
					rgb := averagePaletteRGB(display[i], display[j], display[k], display[l])
					key := quantizeRGB255(rgb)
					if _, ok := seen[key]; ok {
						continue
					}
					seen[key] = struct{}{}
					labs = append(labs, srgbToLAB(paletteRGB01(rgb)))
				}
			}
		}
	}
	return labs
}

func averagePaletteRGB(a, b, c, d [3]float64) [3]float64 {
	return [3]float64{
		(a[0] + b[0] + c[0] + d[0]) / 4,
		(a[1] + b[1] + c[1] + d[1]) / 4,
		(a[2] + b[2] + c[2] + d[2]) / 4,
	}
}

func quantizeRGB255(rgb [3]float64) [3]uint32 {
	return [3]uint32{
		uint32(rgb[0] + 0.5),
		uint32(rgb[1] + 0.5),
		uint32(rgb[2] + 0.5),
	}
}

func paletteCacheKey(pal [][3]float64) string {
	s := ""
	for _, c := range pal {
		s += fmt.Sprintf("%.0f,%.0f,%.0f|", c[0], c[1], c[2])
	}
	return s
}

func nearestStucki20LAB(lab [3]float64, mixLabs [][3]float64) [3]float64 {
	if len(mixLabs) == 0 {
		return lab
	}
	best := mixLabs[0]
	bestD := labDeltaE76(lab, best)
	for _, m := range mixLabs[1:] {
		if d := labDeltaE76(lab, m); d < bestD {
			bestD = d
			best = m
		}
	}
	return best
}

// mixGrid finds exactly the mixture nearestStucki20LAB would, scanning only
// a short candidate list. LAB space is cut into cells of mixGridStep; a cell
// keeps the mixtures that can be nearest to some point inside it (those whose
// distance to the cell's box is within the smallest farthest-corner distance
// of any mixture), in their original order, so the first-minimum scan over
// them picks the same one, ties included. Points outside the grid fall back
// to the full scan.
type mixGrid struct {
	labs  [][3]float64
	start []int32  // cell c's candidates are cand[start[c]:start[c+1]]
	cand  []uint16 // indices into labs, ascending
}

const (
	mixGridStep = 4.0
	mixGridL0   = -4.0 // L* cells cover [-4, 108)
	mixGridAB0  = -132.0
	mixGridNL   = 28
	mixGridNAB  = 66 // a*, b* cells cover [-132, 132)
)

var mixGridCache sync.Map // paletteCacheKey → *mixGrid

func mixGridFor(display [][3]float64) *mixGrid {
	key := paletteCacheKey(display)
	if v, ok := mixGridCache.Load(key); ok {
		return v.(*mixGrid)
	}
	v, _ := mixGridCache.LoadOrStore(key, newMixGrid(stucki20Labs(display)))
	return v.(*mixGrid)
}

func newMixGrid(labs [][3]float64) *mixGrid {
	const nab2 = mixGridNAB * mixGridNAB
	perL := make([][]uint16, mixGridNL)
	perLStart := make([][]int32, mixGridNL)
	parallelRows(mixGridNL, func(l0, l1 int) {
		dmin := make([]float64, len(labs))
		for li := l0; li < l1; li++ {
			starts := make([]int32, nab2)
			var cand []uint16
			for c := range nab2 {
				lo := [3]float64{mixGridL0 + float64(li)*mixGridStep, mixGridAB0 + float64(c/mixGridNAB)*mixGridStep, mixGridAB0 + float64(c%mixGridNAB)*mixGridStep}
				bound := math.Inf(1)
				for i, m := range labs {
					var near, far float64
					for k := range 3 {
						lo, hi := lo[k], lo[k]+mixGridStep
						d := 0.0
						if m[k] < lo {
							d = lo - m[k]
						} else if m[k] > hi {
							d = m[k] - hi
						}
						near += d * d
						f := max(math.Abs(m[k]-lo), math.Abs(m[k]-hi))
						far += f * f
					}
					dmin[i] = math.Sqrt(near)
					bound = min(bound, math.Sqrt(far))
				}
				starts[c] = int32(len(cand))
				for i := range labs {
					// The margin keeps rounding from excluding a true candidate.
					if dmin[i] <= bound+1e-6 {
						cand = append(cand, uint16(i))
					}
				}
			}
			perL[li], perLStart[li] = cand, starts
		}
	})
	g := &mixGrid{labs: labs, start: make([]int32, 0, mixGridNL*nab2+1)}
	for li := range mixGridNL {
		base := int32(len(g.cand))
		for _, st := range perLStart[li] {
			g.start = append(g.start, base+st)
		}
		g.cand = append(g.cand, perL[li]...)
	}
	g.start = append(g.start, int32(len(g.cand)))
	return g
}

func (g *mixGrid) nearest(lab [3]float64) [3]float64 {
	li := int(math.Floor((lab[0] - mixGridL0) / mixGridStep))
	ai := int(math.Floor((lab[1] - mixGridAB0) / mixGridStep))
	bi := int(math.Floor((lab[2] - mixGridAB0) / mixGridStep))
	if li < 0 || li >= mixGridNL || ai < 0 || ai >= mixGridNAB || bi < 0 || bi >= mixGridNAB {
		return nearestStucki20LAB(lab, g.labs)
	}
	c := (li*mixGridNAB+ai)*mixGridNAB + bi
	cand := g.cand[g.start[c]:g.start[c+1]]
	best := g.labs[cand[0]]
	bestD := labDeltaE76(lab, best)
	for _, i := range cand[1:] {
		if d := labDeltaE76(lab, g.labs[i]); d < bestD {
			bestD = d
			best = g.labs[i]
		}
	}
	return best
}

// ApplyInkAffinityMix nudges hues toward the nearest 2×2 Stucki mixture (four-ink average)
// instead of a single primary — better for browns and mid-tones Stucki will actually render.
func ApplyInkAffinityMix(img image.Image, displayPalette [][3]float64, strength float64, portraitEnhance bool) image.Image {
	if strength <= 0 {
		return img
	}
	return applyInkAffinityToward(img, mixGridFor(displayPalette).nearest, strength, portraitEnhance)
}

func applyInkAffinityToward(img image.Image, target func([3]float64) [3]float64, strength float64, portraitEnhance bool) image.Image {
	return labMap(img, func(_, _ int, p *[3]float64) bool {
		lab := *p
		inkLab := target(lab)

		t := inkAffinityWeight(lab, strength, portraitEnhance)
		newLab := lab
		newLab[1] = lab[1] + t*(inkLab[1]-lab[1])
		newLab[2] = lab[2] + t*(inkLab[2]-lab[2])
		*p = capInkAffinityShift(lab, newLab, inkAffinityMaxDeltaE*strength)
		return true
	})
}

func shouldApplyInkAffinityMix(pipe ColorPipeline, img image.Image, flatRGB bool) bool {
	if flatRGB || pipe.TempNoMix || !pipe.LABInkAffinityMixEnabled || pipe.LABInkAffinityMixStrength <= 0 {
		return false
	}
	return moreColorsThan(img, 6)
}
