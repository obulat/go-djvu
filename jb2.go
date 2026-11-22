package godjvu

import (
	"errors"
	"fmt"
)

// JB2 record types (spec 11.2.3, Table 6).
const (
	jb2Start = iota
	jb2NewImageLibrary
	jb2NewLibrary
	jb2NewImage
	jb2RefineImageLibrary
	jb2RefineLibrary
	jb2RefineImage
	jb2CopyImage
	jb2NonSymbol
	jb2DictOrReset
	jb2Comment
	jb2End
)

// maxJB2 bounds sizes and coordinates (spec 11.5.2).
const maxJB2 = 262142

// maxSymbolPixels bounds an image or a symbol, against corrupt data asking
// for gigapixels.
const maxSymbolPixels = 1 << 26

// Bitmap is a bilevel image, its rows top first, one byte per pixel: 1 for
// black.
type Bitmap struct {
	Width, Height int
	Pix           []byte
}

func newBitmap(w, h int) *Bitmap {
	return &Bitmap{Width: w, Height: h, Pix: make([]byte, w*h)}
}

func checkSize(w, h int) error {
	if w < 0 || h < 0 || w*h > maxSymbolPixels {
		return fmt.Errorf("godjvu: JB2 bitmap of %dx%d", w, h)
	}
	return nil
}

// at returns the pixel at (x, y), white outside the bitmap.
func (b *Bitmap) at(x, y int) int {
	if x < 0 || y < 0 || x >= b.Width || y >= b.Height {
		return 0
	}
	return int(b.Pix[y*b.Width+x])
}

// trim returns b without its blank edge rows and columns (spec 11.5.10).
func (b *Bitmap) trim() *Bitmap {
	x0, y0, x1, y1 := b.Width, b.Height, -1, -1
	for y := range b.Height {
		for x := range b.Width {
			if b.Pix[y*b.Width+x] != 0 {
				x0, x1 = min(x0, x), max(x1, x)
				y0, y1 = min(y0, y), max(y1, y)
			}
		}
	}
	if x1 < 0 {
		return newBitmap(0, 0)
	}
	t := newBitmap(x1-x0+1, y1-y0+1)
	for y := range t.Height {
		copy(t.Pix[y*t.Width:(y+1)*t.Width], b.Pix[(y0+y)*b.Width+x0:])
	}
	return t
}

// numNode is a node of an integer context's decision tree (spec 11.2.2),
// made as decoding first reaches it.
type numNode struct {
	ctx  uint8
	kids [2]*numNode
}

func (n *numNode) kid(b int) *numNode {
	if n.kids[b] == nil {
		n.kids[b] = &numNode{}
	}
	return n.kids[b]
}

// The integer contexts (spec 11.2.4, Table 7).
const (
	numRecordType = iota
	numImageSize
	numMatchIndex
	numSymbolWidth
	numSymbolHeight
	numWidthDiff
	numHeightDiff
	numColumn
	numRow
	numSameLineColumn
	numSameLineRow
	numNewLineColumn
	numNewLineRow
	numCommentLength
	numCommentOctet
	numDictSize
	numContexts
)

type jb2Decoder struct {
	zp      *zpDecoder
	nums    [numContexts]numNode
	refine  uint8 // the eventual image refinement flag's context
	offset  uint8 // the offset type flag's context
	direct  [1024]uint8
	refined [2048]uint8

	// library holds the symbols, trimmed.
	library []*Bitmap
	image   *Bitmap
	blits   []Blit

	// The current text line, in the spec's coordinates: columns from the
	// left, rows from 1 at the bottom.
	lineLeft, lineBottom int
	prevRight            int
	bottoms              []int
}

// num decodes an integer in [low, high] with integer context c
// (spec 11.2.5). Decisions that the range settles are not coded, but the
// tree still descends through them.
func (d *jb2Decoder) num(c, low, high int) (int, error) {
	if low > high {
		return 0, fmt.Errorf("godjvu: JB2 number range [%d, %d]", low, high)
	}
	if low == high {
		return low, nil
	}
	node := &d.nums[c]
	// Phase 1: the sign; a 0 means negative.
	neg := high < 0
	if low < 0 && high >= 0 {
		neg = d.zp.decode(&node.ctx) == 0
	}
	if neg {
		node = node.kid(0)
	} else {
		node = node.kid(1)
	}
	// v is |n| for n ≥ 0 and |n|-1 for n < 0.
	vmin, vmax := max(low, 0), high
	if neg {
		vmin, vmax = -min(high, -1)-1, -low-1
	}
	// Phase 2: which of the ranges 0, 1–2, 3–6, 7–14, … holds v. The spec's
	// text says a 1 means v is in the range; it is a 0 that does.
	for k := 0; k <= 18; k++ {
		lo, hi := 1<<k-1, 1<<(k+1)-2
		var in int
		switch {
		case hi < vmin:
			in = 0
		case hi >= vmax:
			in = 1
		default:
			in = 1 - d.zp.decode(&node.ctx)
		}
		node = node.kid(in)
		if in == 0 {
			continue
		}
		// Phase 3: v's bits within the range, most significant first.
		for lo < hi {
			mid := (lo + hi) / 2
			var bit int
			switch {
			case mid < vmin:
				bit = 1
			case mid+1 > vmax:
				bit = 0
			default:
				bit = d.zp.decode(&node.ctx)
			}
			node = node.kid(bit)
			if bit == 1 {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		// Phase 4.
		if neg {
			return -lo - 1, nil
		}
		return lo, nil
	}
	return 0, errors.New("godjvu: JB2 number out of range")
}

// directBitmap decodes a w×h bitmap pixel by pixel (spec 11.5.9, Figure 2).
func (d *jb2Decoder) directBitmap(w, h int) *Bitmap {
	b := newBitmap(w, h)
	for y := range h {
		for x := range w {
			cx := b.at(x-1, y-2)<<9 | b.at(x, y-2)<<8 | b.at(x+1, y-2)<<7 |
				b.at(x-2, y-1)<<6 | b.at(x-1, y-1)<<5 | b.at(x, y-1)<<4 | b.at(x+1, y-1)<<3 | b.at(x+2, y-1)<<2 |
				b.at(x-2, y)<<1 | b.at(x-1, y)
			b.Pix[y*w+x] = byte(d.zp.decode(&d.direct[cx]))
		}
	}
	return b
}

// refinedBitmap decodes a w×h bitmap refining ref (spec 11.5.10, Figure 3).
// The two are aligned on their centers: the left of two central columns,
// the lower of two central rows.
func (d *jb2Decoder) refinedBitmap(w, h int, ref *Bitmap) *Bitmap {
	b := newBitmap(w, h)
	dx := (ref.Width-1)/2 - (w-1)/2
	dy := ref.Height/2 - h/2
	for y := range h {
		for x := range w {
			rx, ry := x+dx, y+dy
			cx := b.at(x-1, y-1)<<10 | b.at(x, y-1)<<9 | b.at(x+1, y-1)<<8 |
				b.at(x-1, y)<<7 |
				ref.at(rx, ry-1)<<6 |
				ref.at(rx-1, ry)<<5 | ref.at(rx, ry)<<4 | ref.at(rx+1, ry)<<3 |
				ref.at(rx-1, ry+1)<<2 | ref.at(rx, ry+1)<<1 | ref.at(rx+1, ry+1)
			b.Pix[y*w+x] = byte(d.zp.decode(&d.refined[cx]))
		}
	}
	return b
}

// place ORs b into the image with its top left at column col, row top, in
// the spec's coordinates.
func (d *jb2Decoder) place(b *Bitmap, col, top int) {
	img := d.image
	x0, y0 := col-1, img.Height-top
	d.blits = append(d.blits, Blit{b, x0, y0})
	for y := range b.Height {
		iy := y0 + y
		if iy < 0 || iy >= img.Height {
			continue
		}
		for x := range b.Width {
			ix := x0 + x
			if ix >= 0 && ix < img.Width && b.Pix[y*b.Width+x] != 0 {
				img.Pix[iy*img.Width+ix] = 1
			}
		}
	}
}

// relativeLocation decodes where a w×h symbol goes, relative to the text
// line (spec 11.5.8), and returns its left column and top row.
func (d *jb2Decoder) relativeLocation(w, h int) (col, top int, err error) {
	if d.zp.decode(&d.offset) == 1 {
		// The first symbol of a new line, placed from the first of the
		// line before.
		dx, err := d.num(numNewLineColumn, -maxJB2, maxJB2)
		if err != nil {
			return 0, 0, err
		}
		dy, err := d.num(numNewLineRow, -maxJB2, maxJB2)
		if err != nil {
			return 0, 0, err
		}
		col, top = d.lineLeft+dx, d.lineBottom+dy
		bottom := top - h + 1
		d.lineLeft, d.lineBottom = col, bottom
		d.bottoms = append(d.bottoms[:0], bottom)
	} else {
		// The next symbol on the line, placed from the previous one and
		// the line's baseline.
		dx, err := d.num(numSameLineColumn, -maxJB2, maxJB2)
		if err != nil {
			return 0, 0, err
		}
		dy, err := d.num(numSameLineRow, -maxJB2, maxJB2)
		if err != nil {
			return 0, 0, err
		}
		baseline := d.lineBottom
		if n := len(d.bottoms); n >= 3 {
			baseline = median3(d.bottoms[n-3], d.bottoms[n-2], d.bottoms[n-1])
			d.bottoms = d.bottoms[n-3:]
		}
		col = d.prevRight + dx
		bottom := baseline + dy
		top = bottom + h - 1
		d.bottoms = append(d.bottoms, bottom)
	}
	d.prevRight = col + w - 1
	return col, top, nil
}

func median3(a, b, c int) int {
	return max(min(a, b), min(max(a, b), c))
}

// Blit is one shape of a JB2 image, its top left at X, Y in the image.
type Blit struct {
	Shape *Bitmap
	X, Y  int
}

// DecodeJB2 decodes a JB2 image (an Sjbz chunk), with dict the symbols of
// the shared dictionary it names, if any.
func DecodeJB2(data []byte, dict []*Bitmap) (_ *Bitmap, err error) {
	defer caught(&err)
	img, _, err := DecodeJB2Blits(data, dict)
	return img, err
}

// DecodeJB2Blits decodes a JB2 image like DecodeJB2 and also returns its
// shapes in the order they were placed, the order FGbz colours them in.
func DecodeJB2Blits(data []byte, dict []*Bitmap) (_ *Bitmap, _ []Blit, err error) {
	defer caught(&err)
	d := &jb2Decoder{zp: newZPDecoder(data)}
	if err := d.run(dict, false); err != nil {
		return nil, nil, err
	}
	return d.image, d.blits, nil
}

// DecodeJB2Dict decodes a shared JB2 dictionary (a Djbz chunk), with dict
// the symbols of the dictionary it includes in turn, if any.
func DecodeJB2Dict(data []byte, dict []*Bitmap) (_ []*Bitmap, err error) {
	defer caught(&err)
	d := &jb2Decoder{zp: newZPDecoder(data)}
	if err := d.run(dict, true); err != nil {
		return nil, err
	}
	return d.library, nil
}

func (d *jb2Decoder) run(dict []*Bitmap, isDict bool) error {
	started := false
	for {
		if d.zp.exhausted() {
			return errors.New("godjvu: JB2 data ends without an end record")
		}
		t, err := d.num(numRecordType, jb2Start, jb2End)
		if err != nil {
			return err
		}
		if !started && t != jb2Start && t != jb2DictOrReset && t != jb2Comment {
			return fmt.Errorf("godjvu: JB2 record %d before the start", t)
		}
		switch t {
		case jb2Start:
			if started {
				return errors.New("godjvu: JB2 image started twice")
			}
			w, err := d.num(numImageSize, 0, maxJB2)
			if err != nil {
				return err
			}
			h, err := d.num(numImageSize, 0, maxJB2)
			if err != nil {
				return err
			}
			if d.zp.decode(&d.refine) != 0 {
				return errors.New("godjvu: JB2 image refinement is not supported")
			}
			if isDict {
				w, h = 0, 0
			}
			if err := checkSize(w, h); err != nil {
				return err
			}
			d.image = newBitmap(w, h)
			// The spec puts the first line's reference at column 1; it is
			// at column 0.
			d.lineLeft, d.lineBottom = 0, h
			started = true

		case jb2DictOrReset:
			if started {
				// Reset the integer contexts (spec 11.4.10.2).
				d.nums = [numContexts]numNode{}
				continue
			}
			n, err := d.num(numDictSize, 0, maxJB2)
			if err != nil {
				return err
			}
			if n > len(dict) {
				return fmt.Errorf("godjvu: JB2 needs %d shared symbols, has %d", n, len(dict))
			}
			d.library = append(d.library[:0], dict[:n]...)

		case jb2Comment:
			n, err := d.num(numCommentLength, 0, maxJB2)
			if err != nil {
				return err
			}
			for range n {
				if _, err := d.num(numCommentOctet, 0, 255); err != nil {
					return err
				}
			}

		case jb2End:
			return nil

		default:
			if err := d.symbol(t); err != nil {
				return err
			}
		}
	}
}

// symbol decodes a record of a symbol (spec 11.4.2–11.4.9).
func (d *jb2Decoder) symbol(t int) error {
	var b *Bitmap
	switch t {
	case jb2NewImageLibrary, jb2NewLibrary, jb2NewImage, jb2NonSymbol:
		w, err := d.num(numSymbolWidth, 0, maxJB2)
		if err != nil {
			return err
		}
		h, err := d.num(numSymbolHeight, 0, maxJB2)
		if err != nil {
			return err
		}
		if err := checkSize(w, h); err != nil {
			return err
		}
		b = d.directBitmap(w, h)

	default: // matched symbols
		if len(d.library) == 0 {
			return errors.New("godjvu: JB2 match with an empty library")
		}
		i, err := d.num(numMatchIndex, 0, len(d.library)-1)
		if err != nil {
			return err
		}
		ref := d.library[i]
		if t == jb2CopyImage {
			b = ref
			break
		}
		dw, err := d.num(numWidthDiff, -maxJB2-1, maxJB2)
		if err != nil {
			return err
		}
		dh, err := d.num(numHeightDiff, -maxJB2-1, maxJB2)
		if err != nil {
			return err
		}
		w, h := ref.Width+dw, ref.Height+dh
		if err := checkSize(w, h); err != nil {
			return err
		}
		b = d.refinedBitmap(w, h, ref)
	}

	switch t {
	case jb2NewImageLibrary, jb2NewImage, jb2RefineImageLibrary, jb2RefineImage, jb2CopyImage:
		col, top, err := d.relativeLocation(b.Width, b.Height)
		if err != nil {
			return err
		}
		d.place(b, col, top)
	case jb2NonSymbol:
		col, err := d.num(numColumn, 1, max(1, d.image.Width))
		if err != nil {
			return err
		}
		top, err := d.num(numRow, 1, max(1, d.image.Height))
		if err != nil {
			return err
		}
		d.place(b, col, top)
	}

	switch t {
	case jb2NewImageLibrary, jb2NewLibrary, jb2RefineImageLibrary, jb2RefineLibrary:
		d.library = append(d.library, b.trim())
	}
	return nil
}
