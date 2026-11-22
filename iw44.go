package godjvu

import (
	"errors"
	"fmt"
	"image"
	"sync"
)

// IW44 decodes a wavelet-coded layer: a page's background (BG44 chunks),
// foreground (FG44), a thumbnail (TH44) or an IW44 image (PM44, BM44), spec
// Appendix 1. Feed it the layer's chunks in order with Decode; Image renders
// what has been decoded so far.
type IW44 struct {
	Width, Height int
	Gray          bool

	started bool
	serial  int
	delay   int // the chrominance delay counter
	comps   []*iwComponent
}

// iwComponent is one color component: Y, Cb or Cr.
type iwComponent struct {
	blocksWide, blocksHigh int
	// coef holds each block's 1024 coefficients, blocks bottom row first,
	// left to right; values have 6 fractional bits.
	coef [][1024]int32
	// active counts each block's bucket's nonzero coefficients, so that
	// bands with nothing to refine need no scan.
	active [][64]uint8
	step   [16]int32
	band   int

	// flags is decodeBlockBand's scratch space; only the current band's
	// entries mean anything.
	flags [1024]uint8

	bucketCtx   uint8
	coefCtx     [10][2][4]uint8
	activateCtx [2][8]uint8
	increaseCtx uint8
}

// initialSteps is the spec's Table 4.
var initialSteps = [16]int32{
	0x04000, 0x08000, 0x08000, 0x10000, 0x10000, 0x10000, 0x20000, 0x20000,
	0x20000, 0x40000, 0x40000, 0x40000, 0x80000, 0x40000, 0x40000, 0x80000,
}

// bandBuckets gives each band's first bucket and number of buckets (Table 2).
var bandBuckets = [10][2]int{
	{0, 1}, {1, 1}, {2, 1}, {3, 1}, {4, 4}, {8, 4}, {12, 4}, {16, 16}, {32, 16}, {48, 16},
}

// stepIndex maps a coefficient to its entry of the step size table (Table 3).
func stepIndex(i int) int {
	switch {
	case i < 4:
		return i
	case i < 16:
		return 4 + (i-4)/4
	case i < 64:
		return 7 + (i-16)/16
	case i < 256:
		return 10 + (i-64)/64
	default:
		return 13 + (i-256)/256
	}
}

func newComponent(w, h int) *iwComponent {
	c := &iwComponent{blocksWide: (w + 31) / 32, blocksHigh: (h + 31) / 32, step: initialSteps}
	c.coef = make([][1024]int32, c.blocksWide*c.blocksHigh)
	c.active = make([][64]uint8, len(c.coef))
	return c
}

// Decode decodes the next chunk of the layer.
func (im *IW44) Decode(data []byte) (err error) {
	defer caught(&err)
	if len(data) < 2 {
		return errors.New("godjvu: IW44 chunk too short")
	}
	serial, slices := int(data[0]), int(data[1])
	data = data[2:]
	if serial != im.serial {
		return fmt.Errorf("godjvu: IW44 chunk %d where %d was due", serial, im.serial)
	}
	if serial == 0 {
		if len(data) < 7 {
			return errors.New("godjvu: IW44 header too short")
		}
		im.Gray = data[0]&0x80 != 0
		im.Width = int(data[2])<<8 | int(data[3])
		im.Height = int(data[4])<<8 | int(data[5])
		im.delay = int(data[6] & 0x7f)
		data = data[7:]
		if im.Width == 0 || im.Height == 0 || im.Width*im.Height > maxSymbolPixels {
			return fmt.Errorf("godjvu: IW44 image of %dx%d", im.Width, im.Height)
		}
		n := 3
		if im.Gray {
			n = 1
		}
		for range n {
			im.comps = append(im.comps, newComponent(im.Width, im.Height))
		}
		im.started = true
	}
	if !im.started {
		return errors.New("godjvu: IW44 data without its first chunk")
	}
	im.serial++
	zp := newZPDecoder(data)
	for range slices {
		comps := im.comps[:1]
		if !im.Gray && im.delay == 0 {
			comps = im.comps
		}
		for _, c := range comps {
			for b := range c.coef {
				if c.band == 0 {
					c.decodeBlockBand(zp, &c.coef[b], &c.active[b])
				} else {
					c.decodeBucketBand(zp, &c.coef[b], &c.active[b])
				}
			}
		}
		for _, c := range comps {
			c.endSlice()
		}
		if im.delay > 0 {
			im.delay--
		}
		if zp.exhausted() {
			return errors.New("godjvu: IW44 chunk ends early")
		}
	}
	return nil
}

// endSlice halves the step sizes of the band just coded (Table 5) and moves
// on to the next band.
func (c *iwComponent) endSlice() {
	lo, hi := 0, 6
	if c.band > 0 {
		lo, hi = 6+c.band, 6+c.band
	}
	for i := lo; i <= hi; i++ {
		c.step[i] >>= 1
	}
	c.band = (c.band + 1) % 10
}

const (
	flagActive    = 1
	flagPotential = 2
)

// decodeBlockBand updates one block's coefficients of the current band
// (spec 10.5).
//
// It serves every band, but the first only in practice: decodeBucketBand
// does the others faster, where one step size serves the whole band.
func (c *iwComponent) decodeBlockBand(zp *zpDecoder, coef *[1024]int32, counts *[64]uint8) {
	first, n := bandBuckets[c.band][0], bandBuckets[c.band][1]
	start, end := first*16, (first+n)*16
	// Bands after the first have one step size; when it is out of range
	// nothing of the band is coded.
	var bandStep int32
	if c.band > 0 {
		if bandStep = c.step[6+c.band]; bandStep <= 0 || bandStep >= 0x8000 {
			return
		}
	}
	step := func(i int) int32 {
		if bandStep != 0 {
			return bandStep
		}
		return c.step[stepIndex(i)]
	}

	// Preliminary flags.
	flags := &c.flags
	var bucketFlags [64]uint8
	var bandFlags uint8
	for i := start; i < end; i++ {
		var f uint8
		if s := step(i); s > 0 && s < 0x8000 {
			f = flagPotential
			if coef[i] != 0 {
				f = flagActive
			}
		}
		flags[i] = f
		bucketFlags[i/16] |= f
		bandFlags |= f
	}
	bandActive := 0
	if bandFlags&flagActive != 0 {
		bandActive = 1
	}

	// Block-band pass: whether any bucket has news.
	decodeBuckets := true
	if n == 16 && bandActive == 0 {
		decodeBuckets = bandFlags&flagPotential != 0 && zp.decode(&c.bucketCtx) == 1
	}

	if decodeBuckets {
		// Bucket pass: which buckets have newly active coefficients. The
		// context counts the bucket's parent coefficients that are not
		// zero (the spec says the ones that are).
		var decodeCoefs [64]bool
		for j := first; j < first+n; j++ {
			if bucketFlags[j]&flagPotential == 0 {
				continue
			}
			n0 := 0
			if c.band > 0 {
				for _, v := range coef[4*j : 4*j+4] {
					if v != 0 {
						n0++
					}
				}
				n0 = min(n0, 3)
			}
			decodeCoefs[j] = zp.decode(&c.coefCtx[c.band][bandActive][n0]) == 1
		}
		// Newly active coefficients. Their contexts follow the bucket's
		// ACTIVE flag, not the block band's.
		for j := first; j < first+n; j++ {
			if !decodeCoefs[j] {
				continue
			}
			active := 0
			if bucketFlags[j]&flagActive != 0 {
				active = 1
			}
			np := 0
			for i := 16 * j; i < 16*j+16; i++ {
				if flags[i] == flagPotential {
					np++
				}
			}
			for i := 16 * j; i < 16*j+16; i++ {
				if flags[i] != flagPotential {
					continue
				}
				if zp.decode(&c.activateCtx[active][min(7, np)]) == 1 {
					// The spec sets 3/2 of the step, the middle of the
					// interval; the encoder's value is 11/8, nearer
					// zero, until refined.
					v := 11 * step(i) / 8
					if zp.decodePassIW() == 1 {
						v = -v
					}
					coef[i] = v
					counts[i/16]++
					np = 0
				}
				if np > 0 {
					np--
				}
			}
		}
	}

	// Previously active coefficients: one more bit each.
	for i := start; i < end; i++ {
		if flags[i] != flagActive {
			continue
		}
		s := step(i)
		a := coef[i]
		neg := a < 0
		if neg {
			a = -a
		}
		var yes int
		if a <= 3*s {
			yes = zp.decode(&c.increaseCtx)
		} else {
			yes = zp.decodePassIW()
		}
		// The new value is the middle of the half of the interval
		// [L, L+2s) that the decision picks, L a multiple of 2s. The
		// spec's ±s/2 agrees for values already at a middle, not for a
		// newly activated one.
		l := a / (2 * s) * (2 * s)
		if yes == 1 {
			a = l + s + s/2
		} else {
			a = l + s/2
		}
		if neg {
			a = -a
		}
		coef[i] = a
	}
}

// decodeBucketBand decodes as decodeBlockBand does, for a band after the
// first: one step size for all of it, so a bucket's coefficients are
// potential exactly while some are zero, and the active counts say so
// without looking at them.
func (c *iwComponent) decodeBucketBand(zp *zpDecoder, coef *[1024]int32, active *[64]uint8) {
	first, n := bandBuckets[c.band][0], bandBuckets[c.band][1]
	s := c.step[6+c.band]
	if s <= 0 || s >= 0x8000 {
		return
	}
	// The active counts as the band starts; activations below change
	// active, not these.
	var before [16]uint8
	bandActive := 0
	for j := range n {
		before[j] = active[first+j]
		if before[j] > 0 {
			bandActive = 1
		}
	}
	decodeBuckets := true
	if n == 16 && bandActive == 0 {
		decodeBuckets = zp.decode(&c.bucketCtx) == 1
	}
	// newly holds the coefficients activated now, bucket by bucket, which
	// the refinement below leaves alone.
	var newly [16]uint16
	if decodeBuckets {
		var decodeCoefs [16]bool
		for j := range n {
			if before[j] == 16 {
				continue
			}
			b := first + j
			n0 := 0
			for _, v := range coef[4*b : 4*b+4] {
				if v != 0 {
					n0++
				}
			}
			decodeCoefs[j] = zp.decode(&c.coefCtx[c.band][bandActive][min(n0, 3)]) == 1
		}
		for j := range n {
			if !decodeCoefs[j] {
				continue
			}
			b := first + j
			act := 0
			if before[j] > 0 {
				act = 1
			}
			np := 16 - int(before[j])
			for i := 16 * b; i < 16*b+16; i++ {
				if coef[i] != 0 {
					continue
				}
				if zp.decode(&c.activateCtx[act][min(7, np)]) == 1 {
					v := 11 * s / 8
					if zp.decodePassIW() == 1 {
						v = -v
					}
					coef[i] = v
					active[b]++
					newly[j] |= 1 << (i - 16*b)
					np = 0
				}
				if np > 0 {
					np--
				}
			}
		}
	}
	if bandActive == 0 {
		return
	}
	for j := range n {
		if before[j] == 0 {
			continue
		}
		b := first + j
		for k := range 16 {
			i := 16*b + k
			a := coef[i]
			if a == 0 || newly[j]&(1<<k) != 0 {
				continue
			}
			neg := a < 0
			if neg {
				a = -a
			}
			var yes int
			if a <= 3*s {
				yes = zp.decode(&c.increaseCtx)
			} else {
				yes = zp.decodePassIW()
			}
			l := a / (2 * s) * (2 * s)
			if yes == 1 {
				a = l + s + s/2
			} else {
				a = l + s/2
			}
			if neg {
				a = -a
			}
			coef[i] = a
		}
	}
}

// plane reconstructs a component's values, bottom row first, with 6
// fractional bits (spec 10.6).
func (c *iwComponent) plane(w, h int) []int32 {
	p := make([]int32, w*h)
	// Reorder each block's coefficients into the plane (10.6.3).
	for by := range c.blocksHigh {
		for bx := range c.blocksWide {
			coef := &c.coef[by*c.blocksWide+bx]
			for i, v := range coef {
				if v == 0 {
					continue
				}
				row := (i>>1&1)<<4 | (i>>3&1)<<3 | (i>>5&1)<<2 | (i>>7&1)<<1 | i>>9&1
				col := (i&1)<<4 | (i>>2&1)<<3 | (i>>4&1)<<2 | (i>>6&1)<<1 | i>>8&1
				x, y := bx*32+col, by*32+row
				if x < w && y < h {
					p[y*w+x] = v
				}
			}
		}
	}
	inverseWavelet(p, w, h)
	return p
}

// inverseWavelet applies the inverse transform in place (10.6.4): at each
// scale, the columns, then the rows, of the samples at multiples of s.
// DjVuLibre keeps the samples in 16 bits, so a pass's results wrap around
// where bright and dark meet sharply enough to overflow.
func inverseWavelet(p []int32, w, h int) {
	buf := make([]int32, max(w, h))
	for s := 16; s >= 1; s /= 2 {
		for x := 0; x < w; x += s {
			n := 0
			for y := 0; y < h; y += s {
				buf[n] = p[y*w+x]
				n++
			}
			lift(buf[:n])
			n = 0
			for y := 0; y < h; y += s {
				p[y*w+x] = int32(int16(buf[n]))
				n++
			}
		}
		for y := 0; y < h; y += s {
			n := 0
			for x := 0; x < w; x += s {
				buf[n] = p[y*w+x]
				n++
			}
			liftRow(buf[:n])
			n = 0
			for x := 0; x < w; x += s {
				p[y*w+x] = int32(int16(buf[n]))
				n++
			}
		}
	}
}

// lift inverts one level of the (4, 4) Deslauriers–Dubuc–Lemire transform
// on c: lifting the even samples, then predicting the odd ones.
func lift(c []int32) {
	kmax := len(c) - 1
	at := func(k int) int32 {
		if k < 0 || k > kmax {
			return 0
		}
		return c[k]
	}
	for k := 0; k <= kmax; k += 2 {
		c[k] -= (9*(at(k-1)+at(k+1)) - (at(k-3) + at(k+3)) + 16) >> 5
	}
	for k := 1; k <= kmax; k += 2 {
		switch {
		case k-3 >= 0 && k+3 <= kmax:
			// The spec prints c - ⌊(…+16)/32⌋; the prediction adds and
			// divides by 16, as weights 9, 9, -1, -1 must.
			c[k] += (9*(c[k-1]+c[k+1]) - (c[k-3] + c[k+3]) + 8) >> 4
		case k+1 <= kmax:
			c[k] += (c[k-1] + c[k+1] + 1) >> 1
		default:
			c[k] += c[k-1]
		}
	}
}

// liftRow is lift as DjVuLibre applies it to rows, which differs from
// the spec for rows of 4 to 7 samples: lifting reads odd samples past the
// end, up to index 7, as the last odd sample rather than as zero. (Columns
// follow the spec, and so do shorter and longer rows.)
func liftRow(c []int32) {
	n := len(c)
	if n < 4 || n > 7 {
		lift(c)
		return
	}
	kmax := n - 1
	lastOdd := kmax
	if kmax%2 == 0 {
		lastOdd--
	}
	at := func(k int) int32 {
		switch {
		case k < 0:
			return 0
		case k <= kmax:
			return c[k]
		case k <= 7:
			return c[lastOdd]
		}
		return 0
	}
	for k := 0; k <= kmax; k += 2 {
		c[k] -= (9*(at(k-1)+at(k+1)) - (at(k-3) + at(k+3)) + 16) >> 5
	}
	for k := 1; k <= kmax; k += 2 {
		switch {
		case k-3 >= 0 && k+3 <= kmax:
			c[k] += (9*(c[k-1]+c[k+1]) - (c[k-3] + c[k+3]) + 8) >> 4
		case k+1 <= kmax:
			c[k] += (c[k-1] + c[k+1] + 1) >> 1
		default:
			c[k] += c[k-1]
		}
	}
}

// toByte rounds a value with 6 fractional bits and clamps it to a signed
// byte (10.6.5).
func toByte(v int32) int32 {
	v = (v + 32) >> 6
	return max(-128, min(127, v))
}

// Image renders the layer as decoded so far: *image.Gray or *image.RGBA.
func (im *IW44) Image() (image.Image, error) {
	if !im.started {
		return nil, errors.New("godjvu: IW44 layer has no data")
	}
	w, h := im.Width, im.Height
	if im.Gray {
		y := im.comps[0].plane(w, h)
		g := image.NewGray(image.Rect(0, 0, w, h))
		for row := range h {
			src := y[(h-1-row)*w:]
			for x := range w {
				g.Pix[row*g.Stride+x] = uint8(127 - toByte(src[x]))
			}
		}
		return g, nil
	}
	var y, cb, cr []int32
	var wg sync.WaitGroup
	wg.Go(func() { y = im.comps[0].plane(w, h) })
	wg.Go(func() { cb = im.comps[1].plane(w, h) })
	wg.Go(func() { cr = im.comps[2].plane(w, h) })
	wg.Wait()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	parallelRows(h, func(lo, hi int) {
		for row := lo; row < hi; row++ {
			o := (h - 1 - row) * w
			d := img.Pix[row*img.Stride:]
			for x := range w {
				yy := toByte(y[o+x]) + 128
				b, r := toByte(cb[o+x]), toByte(cr[o+x])
				// Spec 10.6.7, rounded as DjVuLibre does: blue is
				// Y + 2Cb - ⌊Cb/4⌋ rather than Y + ⌊7Cb/4⌋.
				d[4*x] = clamp8(yy + r + r>>1)
				d[4*x+1] = clamp8(yy - b>>2 - (3*r)>>2)
				d[4*x+2] = clamp8(yy + 2*b - b>>2)
				d[4*x+3] = 255
			}
		}
	})
	return img, nil
}

func clamp8(v int32) uint8 {
	return uint8(max(0, min(255, v)))
}
