package godjvu

// jb2Encoder codes JB2 images that DecodeJB2 decodes to chosen shapes, so
// that tests can place shapes, overlapping ones too, where encoders won't.
type jb2Encoder struct {
	e      *zpEncoder
	nums   [numContexts]numNode
	direct [1024]uint8
	refine uint8
}

// num codes v in [low, high] with integer context c, as num decodes it.
func (j *jb2Encoder) num(c, low, high, v int) {
	if low == high {
		return
	}
	node := &j.nums[c]
	neg := high < 0
	if low < 0 && high >= 0 {
		b := 1
		if v < 0 {
			b = 0
		}
		j.e.encode(&node.ctx, b)
		neg = v < 0
	}
	if neg {
		node = node.kid(0)
	} else {
		node = node.kid(1)
	}
	vmin, vmax, a := max(low, 0), high, v
	if neg {
		vmin, vmax, a = -min(high, -1)-1, -low-1, -v-1
	}
	for k := 0; k <= 18; k++ {
		lo, hi := 1<<k-1, 1<<(k+1)-2
		var in int
		switch {
		case hi < vmin:
		case hi >= vmax:
			in = 1
		default:
			if a >= lo && a <= hi {
				in = 1
			}
			j.e.encode(&node.ctx, 1-in)
		}
		node = node.kid(in)
		if in == 0 {
			continue
		}
		for lo < hi {
			mid := (lo + hi) / 2
			var bit int
			switch {
			case mid < vmin:
				bit = 1
			case mid+1 > vmax:
			default:
				if a > mid {
					bit = 1
				}
				j.e.encode(&node.ctx, bit)
			}
			node = node.kid(bit)
			if bit == 1 {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		return
	}
	panic("jb2Encoder: number out of range")
}

func (j *jb2Encoder) bitmap(b *Bitmap) {
	for y := range b.Height {
		for x := range b.Width {
			cx := b.at(x-1, y-2)<<9 | b.at(x, y-2)<<8 | b.at(x+1, y-2)<<7 |
				b.at(x-2, y-1)<<6 | b.at(x-1, y-1)<<5 | b.at(x, y-1)<<4 | b.at(x+1, y-1)<<3 | b.at(x+2, y-1)<<2 |
				b.at(x-2, y)<<1 | b.at(x-1, y)
			j.e.encode(&j.direct[cx], int(b.Pix[y*b.Width+x]))
		}
	}
}

// encodeJB2 codes a w×h image of blits, in order, as non-symbol records.
func encodeJB2(w, h int, blits []Blit) []byte {
	j := &jb2Encoder{e: newZPEncoder()}
	j.num(numRecordType, jb2Start, jb2End, jb2Start)
	j.num(numImageSize, 0, maxJB2, w)
	j.num(numImageSize, 0, maxJB2, h)
	j.e.encode(&j.refine, 0)
	for _, b := range blits {
		j.num(numRecordType, jb2Start, jb2End, jb2NonSymbol)
		j.num(numSymbolWidth, 0, maxJB2, b.Shape.Width)
		j.num(numSymbolHeight, 0, maxJB2, b.Shape.Height)
		j.bitmap(b.Shape)
		j.num(numColumn, 1, max(1, w), b.X+1)
		j.num(numRow, 1, max(1, h), h-b.Y)
	}
	j.num(numRecordType, jb2Start, jb2End, jb2End)
	return j.e.bytes()
}

func solid(w, h int) *Bitmap {
	b := newBitmap(w, h)
	for i := range b.Pix {
		b.Pix[i] = 1
	}
	return b
}
