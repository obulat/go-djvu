package godjvu

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"sync"
)

// rgbImage turns a decoded IW44 layer into RGBA.
func rgbImage(img image.Image) *image.RGBA {
	if m, ok := img.(*image.RGBA); ok {
		return m
	}
	g := img.(*image.Gray)
	b := g.Bounds()
	m := image.NewRGBA(b)
	for y := range b.Dy() {
		for x := range b.Dx() {
			v := g.Pix[y*g.Stride+x]
			o := y*m.Stride + 4*x
			m.Pix[o], m.Pix[o+1], m.Pix[o+2], m.Pix[o+3] = v, v, v, 255
		}
	}
	return m
}

// subsampling returns the factor f in 1..12 by which a layer of n samples
// covers a page of size samples: n is size/f rounded up (spec 7.1.3.2).
func subsampling(size, n int) int {
	for f := 1; f <= 12; f++ {
		if (size+f-1)/f == n {
			return f
		}
	}
	return max(1, (size+n-1)/max(1, n))
}

// positions returns, for each of m output samples enlarging n source
// samples by f, the source sample it starts from and its weight on the next
// one, in sixteenths. Output sample x lies at round(16x/f) - round(8 - 8/f)
// sixteenths: DjVuLibre's placement, found by measurement.
func positions(n, m, f int) (k []int, p []int32) {
	k, p = make([]int, m), make([]int32, m)
	shift := (16*(f-1) + f) / (2 * f)
	for x := range m {
		pos := max(0, (32*x+f)/(2*f)-shift)
		k[x], p[x] = pos>>4, int32(pos&15)
		if k[x] >= n-1 {
			k[x], p[x] = n-1, 0
		}
	}
	return k, p
}

// upscale enlarges a layer by f to cover a w×h page, interpolating
// linearly. Rows are placed from the bottom, as DjVu counts them, so a
// layer that overhangs the page loses its top rows.
func upscale(src *image.RGBA, f, w, h int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if f == 1 && sw == w && sh == h {
		return src
	}
	kx, px := positions(sw, w, f)
	ky, py := positions(sh, h, f)
	// Columns first, rounded to bytes, then rows.
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	parallelRows(h, func(lo, hi int) {
		line := make([]int32, 3*sw)
		for y := lo; y < hi; y++ {
			// Rows are placed counting from the bottom.
			yb := h - 1 - y
			r0 := sh - 1 - ky[yb]
			r1 := max(0, r0-1)
			a, b := src.Pix[r0*src.Stride:], src.Pix[r1*src.Stride:]
			q := py[yb]
			for x := range sw {
				for c := range 3 {
					line[3*x+c] = (int32(a[4*x+c])*(16-q) + int32(b[4*x+c])*q + 8) >> 4
				}
			}
			d := dst.Pix[y*dst.Stride:]
			for x := range w {
				l, r := 3*kx[x], 3*min(sw-1, kx[x]+1)
				q := px[x]
				for c := range 3 {
					d[4*x+c] = uint8((line[l+c]*(16-q) + line[r+c]*q + 8) >> 4)
				}
				d[4*x+3] = 255
			}
		}
	})
	return dst
}

// layers are a page's decoded layers, before they are combined: the
// background and foreground layers at their own sizes, gamma-corrected,
// the mask and its shapes, and the palette, corrected too. A page without
// a background has neither foreground nor palette: it is bitonal.
type layers struct {
	bg, fg *image.RGBA
	mask   *Bitmap
	blits  []Blit
	pal    *Palette
	lut    *gammaLUT
}

// decodeLayers decodes a page's layers, at the same time.
func (d *Document) decodeLayers(p *Page) (*layers, error) {
	for _, id := range []string{"BGjp", "FGjp", "BG2k", "FG2k", "Smmr"} {
		if p.Chunk(id) != nil {
			return nil, fmt.Errorf("godjvu: %s layers are not supported yet", id)
		}
	}
	w, h := p.Info.Width, p.Info.Height
	sjbz, fgbz := p.Chunk("Sjbz"), p.Chunk("FGbz")
	hasBG := p.Chunk("BG44") != nil
	l := &layers{lut: gammaTable(p.Info.Gamma)}
	var wg sync.WaitGroup
	var maskErr, fgErr error
	if sjbz != nil {
		wg.Go(func() {
			dict, err := d.dictionary(p)
			if err != nil {
				maskErr = err
				return
			}
			l.mask, l.blits, maskErr = DecodeJB2Blits(sjbz.Data, dict)
		})
		if hasBG && fgbz == nil {
			wg.Go(func() { l.fg, fgErr = decodeLayerImage(p, "FG44") })
		}
	}
	var err error
	l.bg, err = decodeLayerImage(p, "BG44")
	wg.Wait()
	for _, e := range []error{err, maskErr, fgErr} {
		if e != nil {
			return nil, e
		}
	}
	if l.mask != nil && (l.mask.Width != w || l.mask.Height != h) {
		return nil, fmt.Errorf("godjvu: %dx%d mask on a %dx%d page", l.mask.Width, l.mask.Height, w, h)
	}
	if l.bg == nil {
		l.fg = nil
		return l, nil
	}
	// Layers are corrected before they combine: overlapping palette
	// colours add up corrected. The background is corrected where it is
	// used, once enlarged or shrunk, as the full-size page always was.
	l.lut.apply(l.fg)
	if l.mask != nil && fgbz != nil {
		l.pal, err = DecodePalette(fgbz.Data)
		if err != nil {
			return nil, err
		}
		if l.lut != nil {
			for i, c := range l.pal.Colors {
				l.pal.Colors[i] = color.RGBA{l.lut[c.R], l.lut[c.G], l.lut[c.B], 255}
			}
		}
	}
	return l, nil
}

// composite renders a page at full size. A page with a background shows
// the mask in the foreground's colours, black without any; a page without
// one is bitonal, the mask black on white, whatever colours it gives.
func (d *Document) composite(p *Page) (*image.RGBA, error) {
	l, err := d.decodeLayers(p)
	if err != nil {
		return nil, err
	}
	w, h := p.Info.Width, p.Info.Height
	bg, fg, mask, blits, lut := l.bg, l.fg, l.mask, l.blits, l.lut
	var dst *image.RGBA
	if bg != nil {
		dst = upscale(bg, subsampling(w, bg.Bounds().Dx()), w, h)
		if dst == bg {
			dst = image.NewRGBA(bg.Bounds())
			copy(dst.Pix, bg.Pix)
		}
		lut.apply(dst)
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range dst.Pix {
			dst.Pix[i] = 255
		}
	}
	if mask == nil {
		return dst, nil
	}
	if mask.Width != w || mask.Height != h {
		return nil, fmt.Errorf("godjvu: %dx%d mask on a %dx%d page", mask.Width, mask.Height, w, h)
	}
	if l.pal != nil {
		paintBlits(dst, mask, blits, l.pal)
		return dst, nil
	}
	paintMask(dst, mask, fg)
	return dst, nil
}

// dictionary returns the shared JB2 symbols of a page's mask, decoding
// each dictionary once.
func (d *Document) dictionary(p *Page) ([]*Bitmap, error) {
	djbz := p.Chunk("Djbz")
	if djbz == nil {
		return nil, nil
	}
	d.mu.Lock()
	dict, ok := d.dicts[djbz]
	d.mu.Unlock()
	if ok {
		return dict, nil
	}
	dict, err := DecodeJB2Dict(djbz.Data, nil)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.dicts == nil {
		d.dicts = map[*Chunk][]*Bitmap{}
	}
	d.dicts[djbz] = dict
	d.mu.Unlock()
	return dict, nil
}

// MaxRenderPixels bounds the images Image and Render make, a gigabyte of
// RGBA: a page's INFO may claim 65535x65535 pixels, which would ask for
// seventeen.
const MaxRenderPixels = 1 << 28

// Image renders page i, counted from 0, at its full size and turned as its
// INFO chunk says.
func (d *Document) Image(i int) (_ *image.RGBA, err error) {
	defer caught(&err)
	p, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	if p.Info.Width*p.Info.Height > MaxRenderPixels {
		return nil, fmt.Errorf("godjvu: page %d of %dx%d pixels is too large to render whole", i+1, p.Info.Width, p.Info.Height)
	}
	img, err := d.composite(p)
	if err != nil {
		return nil, fmt.Errorf("godjvu: page %d: %w", i+1, err)
	}
	return rotate(img, p.Info.Rotation), nil
}

// displayGamma is the gamma pages are corrected to, as DjVuLibre does by
// default.
const displayGamma = 2.2

// gammaLUT maps samples to gamma-corrected ones.
type gammaLUT [256]uint8

// gammaTable maps each sample v to 255·(v/255)^(γ/2.2), for a page made
// for a device of gamma γ; nil when no correction is needed. DjVuLibre
// takes gammas outside [0.3, 5] as the nearer bound.
func gammaTable(gamma float64) *gammaLUT {
	gamma = max(0.3, min(gamma, 5))
	if gamma <= 0 || math.Abs(gamma-displayGamma) < 1e-9 {
		return nil
	}
	var lut gammaLUT
	for v := range lut {
		lut[v] = uint8(math.Round(255 * math.Pow(float64(v)/255, gamma/displayGamma)))
	}
	return &lut
}

func (lut *gammaLUT) apply(img *image.RGBA) {
	if lut == nil || img == nil {
		return
	}
	for i, v := range img.Pix {
		if i%4 != 3 {
			img.Pix[i] = lut[v]
		}
	}
}

// Render renders page i, counted from 0, turned as its INFO chunk says and
// scaled to w×h pixels, each about the average of the page's pixels it
// covers. Smaller than the page, it never makes the page at full size.
func (d *Document) Render(i, w, h int) (_ *image.RGBA, err error) {
	defer caught(&err)
	if w <= 0 || h <= 0 || w*h > MaxRenderPixels {
		return nil, fmt.Errorf("godjvu: bad render size %dx%d", w, h)
	}
	p, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	pw, ph := p.Info.Size()
	if w >= pw && h >= ph {
		img, err := d.Image(i)
		if err != nil {
			return nil, err
		}
		return resize(img, w, h), nil
	}
	// Smaller than the page: straight at that size, before the rotation.
	sw, sh := w, h
	if p.Info.Rotation == Rotate90 || p.Info.Rotation == Rotate270 {
		sw, sh = h, w
	}
	img, err := d.renderSmall(p, sw, sh)
	if err != nil {
		return nil, fmt.Errorf("godjvu: page %d: %w", i+1, err)
	}
	return rotate(img, p.Info.Rotation), nil
}

// rotate turns img clockwise by r.
func rotate(img *image.RGBA, r Rotation) *image.RGBA {
	if r == Rotate0 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dw, dh := w, h
	if r != Rotate180 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			var dx, dy int
			switch r {
			case Rotate90:
				dx, dy = h-1-y, x
			case Rotate180:
				dx, dy = w-1-x, h-1-y
			case Rotate270:
				dx, dy = y, w-1-x
			}
			s, o := y*img.Stride+4*x, dy*dst.Stride+4*dx
			copy(dst.Pix[o:o+4], img.Pix[s:s+4])
		}
	}
	return dst
}

// taps holds, for each output sample, the source samples it averages and
// their weights, which sum to 1<<16.
type taps struct {
	first  []int
	weight [][]int32
}

// boxTaps maps n source samples onto m output samples, each averaging the
// span of the source it covers.
func boxTaps(n, m int) taps {
	t := taps{first: make([]int, m), weight: make([][]int32, m)}
	for i := range m {
		// The output sample covers [lo, hi) of the source, in units of
		// 1/m source samples.
		lo, hi := i*n, (i+1)*n
		first := lo / m
		t.first[i] = first
		var ws []int32
		total := int64(hi - lo)
		var acc int64
		for k := first; k*m < hi; k++ {
			a, b := max(lo, k*m), min(hi, (k+1)*m)
			acc += int64(b - a)
			ws = append(ws, int32(acc<<16/total))
		}
		// Weights from the running sums, so that they total 1<<16.
		for j := len(ws) - 1; j > 0; j-- {
			ws[j] -= ws[j-1]
		}
		t.weight[i] = ws
	}
	return t
}

// resize scales img to w×h, averaging the source pixels each output pixel
// covers.
func resize(img *image.RGBA, w, h int) *image.RGBA {
	sw, sh := img.Bounds().Dx(), img.Bounds().Dy()
	if sw == w && sh == h {
		return img
	}
	tx, ty := boxTaps(sw, w), boxTaps(sh, h)
	// Rows first, kept with 16 fractional bits.
	rows := make([]int32, 3*w*sh)
	parallelRows(sh, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			s := img.Pix[y*img.Stride:]
			r := rows[3*w*y:]
			for x := range w {
				var c [3]int64
				for j, wt := range tx.weight[x] {
					o := 4 * (tx.first[x] + j)
					c[0] += int64(s[o]) * int64(wt)
					c[1] += int64(s[o+1]) * int64(wt)
					c[2] += int64(s[o+2]) * int64(wt)
				}
				r[3*x], r[3*x+1], r[3*x+2] = int32(c[0]>>8), int32(c[1]>>8), int32(c[2]>>8)
			}
		}
	})
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	parallelRows(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			d := dst.Pix[y*dst.Stride:]
			for x := range w {
				var c [3]int64
				for j, wt := range ty.weight[y] {
					o := 3 * ((ty.first[y]+j)*w + x)
					c[0] += int64(rows[o]) * int64(wt)
					c[1] += int64(rows[o+1]) * int64(wt)
					c[2] += int64(rows[o+2]) * int64(wt)
				}
				for k := range 3 {
					d[4*x+k] = uint8(min(255, (c[k]+1<<23)>>24))
				}
				d[4*x+3] = 255
			}
		}
	})
	return dst
}

// paintMask paints the mask's pixels from fg, black without it. Unlike the
// background, the foreground's samples are not interpolated: each covers
// an f×f block, counted from the bottom left.
func paintMask(dst *image.RGBA, mask *Bitmap, fg *image.RGBA) {
	w, h := mask.Width, mask.Height
	f, fw, fh := 1, 0, 0
	if fg != nil {
		fw, fh = fg.Bounds().Dx(), fg.Bounds().Dy()
		f = subsampling(w, fw)
	}
	parallelRows(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			var row []uint8
			if fg != nil {
				r := max(0, fh-1-(h-1-y)/f)
				row = fg.Pix[r*fg.Stride:]
			}
			for x := range w {
				if mask.Pix[y*w+x] == 0 {
					continue
				}
				o := y*dst.Stride + 4*x
				if row != nil {
					s := 4 * min(x/f, fw-1)
					copy(dst.Pix[o:o+3], row[s:s+3])
				} else {
					dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2] = 0, 0, 0
				}
			}
		}
	})
}

// parallelRows calls f on bands of the rows 0..n-1, on all CPUs at once.
func parallelRows(n int, f func(lo, hi int)) {
	k := min(runtime.GOMAXPROCS(0), max(1, n/64))
	var wg sync.WaitGroup
	for i := range k {
		wg.Go(func() { f(i*n/k, (i+1)*n/k) })
	}
	wg.Wait()
}

// blitColour returns the palette index of blit i.
func blitColour(pal *Palette, i int) int {
	if pal.Index != nil && i < len(pal.Index) {
		return pal.Index[i]
	}
	return 0
}

// blitGroups sorts the blits into the groups DjVuLibre paints together,
// found by measurement (the spec says nothing of overlaps):
//   - each colour has an open group, which a blit of that colour joins;
//   - a colour's group closes when a blit of it stands left of the
//     group's last blit;
//   - when a blit stands left of the blit before it, the group of that
//     blit closes, and with it every group opened no later.
//
// Groups are numbered in the order they open.
func blitGroups(blits []Blit, pal *Palette) []int32 {
	groups := make([]int32, len(blits))
	open := map[int]int32{} // by colour
	var lastX []int
	for i, b := range blits {
		col := blitColour(pal, i)
		if i > 0 && b.X < blits[i-1].X {
			k := groups[i-1]
			for c, g := range open {
				if g <= k {
					delete(open, c)
				}
			}
		}
		if g, ok := open[col]; ok && b.X < lastX[g] {
			delete(open, col)
		}
		g, ok := open[col]
		if !ok {
			g = int32(len(lastX))
			lastX = append(lastX, 0)
			open[col] = g
		}
		groups[i], lastX[g] = g, b.X
	}
	return groups
}

// paintBlits paints each shape in its palette colour. Overlapping shapes
// add their colours, saturating at white, each group of blitGroups once.
func paintBlits(dst *image.RGBA, mask *Bitmap, blits []Blit, pal *Palette) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	sum := make([]uint8, 3*w*h)
	groups := blitGroups(blits, pal)
	// seen records the first group that painted each pixel, plus one;
	// more holds any others, for the rare pixels several paint.
	seen := make([]int32, w*h)
	more := map[int][]int32{}
	for i, b := range blits {
		g := groups[i]
		var c color.RGBA
		if ci := blitColour(pal, i); ci < len(pal.Colors) {
			c = pal.Colors[ci]
		}
		s := b.Shape
		for y := range s.Height {
			iy := b.Y + y
			if iy < 0 || iy >= h {
				continue
			}
			for x := range s.Width {
				ix := b.X + x
				if ix < 0 || ix >= w || s.Pix[y*s.Width+x] == 0 {
					continue
				}
				o := iy*w + ix
				switch {
				case seen[o] == 0:
					seen[o] = g + 1
				case seen[o] == g+1 || slices.Contains(more[o], g):
					continue
				default:
					more[o] = append(more[o], g)
				}
				o *= 3
				sum[o] = uint8(min(255, int(sum[o])+int(c.R)))
				sum[o+1] = uint8(min(255, int(sum[o+1])+int(c.G)))
				sum[o+2] = uint8(min(255, int(sum[o+2])+int(c.B)))
			}
		}
	}
	for i, v := range mask.Pix {
		if v != 0 {
			o := (i/w)*dst.Stride + 4*(i%w)
			copy(dst.Pix[o:o+3], sum[3*i:3*i+3])
		}
	}
}

// decodeLayerImage decodes a page's IW44 chunks of one kind as RGBA, nil
// when it has none.
func decodeLayerImage(p *Page, id string) (*image.RGBA, error) {
	var im IW44
	found := false
	for _, c := range p.Chunks {
		if c.ID == id {
			found = true
			if err := im.Decode(c.Data); err != nil {
				return nil, fmt.Errorf("godjvu: %s: %w", id, err)
			}
		}
	}
	if !found {
		return nil, nil
	}
	img, err := im.Image()
	if err != nil {
		return nil, err
	}
	return rgbImage(img), nil
}

// PageInfo is a page's size in pixels as shown, after its rotation, and its
// resolution.
type PageInfo struct {
	Width, Height int
	DPI           int
}

// PageInfo returns the size and resolution of page i, counted from 0.
func (d *Document) PageInfo(i int) (_ PageInfo, err error) {
	defer caught(&err)
	p, err := d.Page(i)
	if err != nil {
		return PageInfo{}, err
	}
	w, h := p.Info.Size()
	return PageInfo{Width: w, Height: h, DPI: p.Info.DPI}, nil
}

// Close drops the shared dictionaries decoded so far. The document holds no
// other resources; it stays usable.
func (d *Document) Close() {
	d.mu.Lock()
	d.dicts = nil
	d.mu.Unlock()
}
