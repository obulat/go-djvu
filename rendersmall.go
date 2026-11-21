package godjvu

import (
	"image"
	"math"
)

// renderSmall renders a page straight at w×h, smaller than its own size,
// before its rotation: the layers are shrunk from their own sizes, the
// mask becomes how much of each pixel it covers, and the foreground the
// average colour of its ink there. It never makes the page at full size,
// so it costs far less for large scans; its pixels differ from the full
// page's shrunk by a level or two, where layers meet.
func (d *Document) renderSmall(p *Page, w, h int) (*image.RGBA, error) {
	l, err := d.decodeLayers(p)
	if err != nil {
		return nil, err
	}
	pw, ph := p.Info.Width, p.Info.Height
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if l.bg != nil {
		shrinkLayer(dst, l.bg, pw, ph)
		l.lut.apply(dst)
	} else {
		for i := range dst.Pix {
			dst.Pix[i] = 255
		}
	}
	if l.mask == nil {
		return dst, nil
	}

	// For the foreground's colours, the page's pixels fall in the output
	// pixel x*w/pw, y*h/ph.
	cols := make([]int32, pw)
	for x := range cols {
		cols[x] = int32(x * w / pw)
	}
	rowOf := func(y int) int { return y * h / ph }

	// alpha is how much of each output pixel the mask covers.
	alpha := coverage(l.mask, w, h)

	// ink is the foreground's colour in each output pixel, summed over the
	// pixels counted in inked.
	ink := make([][3]int64, w*h)
	inked := make([]int32, w*h)
	switch {
	case l.pal != nil:
		for i, b := range l.blits {
			var c [3]int64
			if l.pal.Index != nil && i < len(l.pal.Index) {
				pc := l.pal.Colors[l.pal.Index[i]]
				c = [3]int64{int64(pc.R), int64(pc.G), int64(pc.B)}
			} else if len(l.pal.Colors) > 0 {
				pc := l.pal.Colors[0]
				c = [3]int64{int64(pc.R), int64(pc.G), int64(pc.B)}
			}
			s := b.Shape
			for y := range s.Height {
				py := b.Y + y
				if py < 0 || py >= ph {
					continue
				}
				o := rowOf(py) * w
				for x := range s.Width {
					px := b.X + x
					if px < 0 || px >= pw || s.Pix[y*s.Width+x] == 0 {
						continue
					}
					k := o + int(cols[px])
					ink[k][0] += c[0]
					ink[k][1] += c[1]
					ink[k][2] += c[2]
					inked[k]++
				}
			}
		}
	case l.fg != nil:
		// The colour under each of the mask's pixels, as the full page
		// takes it: each foreground sample covers an f×f block, counted
		// from the bottom left.
		fw, fh := l.fg.Bounds().Dx(), l.fg.Bounds().Dy()
		f := subsampling(pw, fw)
		parallelRows(h, func(lo, hi int) {
			for y := (lo*ph + h - 1) / h; y < min(ph, (hi*ph+h-1)/h); y++ {
				m := l.mask.Pix[y*pw : (y+1)*pw]
				src := l.fg.Pix[max(0, fh-1-(ph-1-y)/f)*l.fg.Stride:]
				o := rowOf(y) * w
				for x, v := range m {
					if v == 0 {
						continue
					}
					c := src[4*min(x/f, fw-1):]
					k := o + int(cols[x])
					ink[k][0] += int64(c[0])
					ink[k][1] += int64(c[1])
					ink[k][2] += int64(c[2])
					inked[k]++
				}
			}
		})
	}

	parallelRows(h, func(lo, hi int) {
		for oy := lo; oy < hi; oy++ {
			for ox := range w {
				i := oy*w + ox
				a := float64(alpha[i])
				if a <= 0 {
					continue
				}
				var fc [3]float64
				if inked[i] > 0 {
					for k := range 3 {
						fc[k] = float64(ink[i][k]) / float64(inked[i])
					}
				}
				o := 4 * i
				for k := range 3 {
					v := float64(dst.Pix[o+k])*(1-a) + fc[k]*a
					dst.Pix[o+k] = uint8(math.Round(v))
				}
			}
		}
	})
	return dst, nil
}

// shrinkLayer draws layer, which covers a pw×ph page at its subsampling
// factor, over all of dst: each pixel the average over it of the layer
// interpolated linearly between its samples, as the full page enlarges
// it. Rows count from the bottom, as when a layer is enlarged: one
// that overhangs the page loses its top.
func shrinkLayer(dst, layer *image.RGBA, pw, ph int) {
	lw, lh := layer.Bounds().Dx(), layer.Bounds().Dy()
	f := float64(subsampling(pw, lw))
	// The page in the layer's samples: from the left, and from the bottom.
	x1, ytop := float64(pw)/f, float64(lh)-float64(ph)/f
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	tx := tentTaps(lw, 0, x1, w)
	ty := tentTaps(lh, ytop, float64(lh), h)
	rows := make([]float32, 3*w*lh)
	parallelRows(lh, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			s := layer.Pix[y*layer.Stride:]
			r := rows[3*w*y:]
			for x := range w {
				var c [3]float32
				for j, wt := range tx.weight[x] {
					o := 4 * (tx.first[x] + j)
					c[0] += float32(s[o]) * wt
					c[1] += float32(s[o+1]) * wt
					c[2] += float32(s[o+2]) * wt
				}
				r[3*x], r[3*x+1], r[3*x+2] = c[0], c[1], c[2]
			}
		}
	})
	parallelRows(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			d := dst.Pix[y*dst.Stride:]
			for x := range w {
				var c [3]float32
				for j, wt := range ty.weight[y] {
					o := 3 * ((ty.first[y]+j)*w + x)
					c[0] += rows[o] * wt
					c[1] += rows[o+1] * wt
					c[2] += rows[o+2] * wt
				}
				for k := range 3 {
					d[4*x+k] = uint8(min(255, max(0, c[k]+0.5)))
				}
				d[4*x+3] = 255
			}
		}
	})
}

// fTaps are the samples an output pixel averages and their weights,
// summing to 1.
type fTaps struct {
	first  []int
	weight [][]float32
}

// spanTaps maps the span [lo, hi) of n samples onto m output pixels.
func spanTaps(n int, lo, hi float64, m int) fTaps {
	t := fTaps{first: make([]int, m), weight: make([][]float32, m)}
	step := (hi - lo) / float64(m)
	for i := range m {
		a, b := lo+float64(i)*step, lo+float64(i+1)*step
		first := max(0, min(n-1, int(math.Floor(a))))
		var ws []float32
		total := 0.0
		for k := first; k < n && float64(k) < b; k++ {
			cov := math.Min(b, float64(k+1)) - math.Max(a, float64(k))
			if cov <= 0 {
				if len(ws) == 0 {
					first = k + 1
				}
				continue
			}
			ws = append(ws, float32(cov))
			total += cov
		}
		if len(ws) == 0 {
			first, ws, total = min(first, n-1), []float32{1}, 1
		}
		for j := range ws {
			ws[j] /= float32(total)
		}
		t.first[i], t.weight[i] = first, ws
	}
	return t
}

// coverage returns how much of each pixel of a w×h output mask covers,
// from 0 to 1, with the same box filter as the layers.
func coverage(mask *Bitmap, w, h int) []float32 {
	pw, ph := mask.Width, mask.Height
	tx := spanTaps(pw, 0, float64(pw), w)
	ty := spanTaps(ph, 0, float64(ph), h)
	rows := make([]float32, w*ph)
	parallelRows(ph, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			m := mask.Pix[y*pw : (y+1)*pw]
			r := rows[y*w : (y+1)*w]
			for x := range w {
				var c float32
				for j, wt := range tx.weight[x] {
					if m[tx.first[x]+j] != 0 {
						c += wt
					}
				}
				r[x] = c
			}
		}
	})
	out := make([]float32, w*h)
	parallelRows(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			o := out[y*w : (y+1)*w]
			for j, wt := range ty.weight[y] {
				r := rows[(ty.first[y]+j)*w:]
				for x := range w {
					o[x] += r[x] * wt
				}
			}
		}
	})
	return out
}

// tentTaps maps the span [lo, hi) of n samples onto m output pixels, each
// the average over its part of the span of the samples interpolated
// linearly: sample k, centred at k+0.5, weighs by the integral of its tent
// there. Past the first and last centres the samples hold, as enlarging
// clamps them.
func tentTaps(n int, lo, hi float64, m int) fTaps {
	// tent integrates max(0, 1-|t|) from -1 to t.
	tent := func(t float64) float64 {
		switch {
		case t <= -1:
			return 0
		case t <= 0:
			return (t + 1) * (t + 1) / 2
		case t <= 1:
			return 1 - (1-t)*(1-t)/2
		}
		return 1
	}
	t := fTaps{first: make([]int, m), weight: make([][]float32, m)}
	step := (hi - lo) / float64(m)
	for i := range m {
		a, b := lo+float64(i)*step, lo+float64(i+1)*step
		k0 := max(0, int(math.Floor(a-1.5)))
		k1 := min(n-1, int(math.Ceil(b+0.5)))
		ws := make([]float64, k1-k0+1)
		for k := int(math.Floor(a - 1.5)); k <= int(math.Ceil(b+0.5)); k++ {
			c := float64(k) + 0.5
			wt := tent(b-c) - tent(a-c)
			if wt <= 0 {
				continue
			}
			kk := max(k0, min(k1, k))
			ws[kk-k0] += wt
		}
		total := 0.0
		for _, x := range ws {
			total += x
		}
		w32 := make([]float32, len(ws))
		for j, x := range ws {
			w32[j] = float32(x / total)
		}
		t.first[i], t.weight[i] = k0, w32
	}
	return t
}
