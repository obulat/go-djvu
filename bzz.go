package godjvu

import (
	"errors"
	"fmt"
)

// bzzContexts is how many contexts BZZ codes its symbols with (spec 13.2.2.3).
const bzzContexts = 262

// maxBZZBlock bounds a block's size, against corrupt data: the encoder makes
// blocks of at most 4 MiB (spec 13.1).
const maxBZZBlock = 4 << 20

// DecodeBZZ decompresses data compressed with BZZ (spec Appendix 4): blocks
// of Burrows–Wheeler transformed bytes, their move-to-front indices coded
// with the Z´-coder, until a block of size 0.
func DecodeBZZ(data []byte) (_ []byte, err error) {
	defer caught(&err)
	d := bzzDecoder{zp: newZPDecoder(data)}
	var out []byte
	for {
		block, err := d.block()
		if err != nil {
			return nil, err
		}
		if block == nil {
			return out, nil
		}
		out = append(out, block...)
	}
}

type bzzDecoder struct {
	zp *zpDecoder
	// ctx are kept from one block to the next (spec 13.2.2.3).
	ctx [bzzContexts]uint8
}

// raw decodes a b-bit number in pass-through mode.
func (d *bzzDecoder) raw(b int) int {
	n := 1
	for n < 1<<b {
		n = n<<1 | d.zp.decodePass()
	}
	return n - 1<<b
}

// bin decodes a b-bit number with the contexts from offset on, a binary tree
// of 2^b-1 of them.
func (d *bzzDecoder) bin(offset, b int) int {
	n := 1
	for n < 1<<b {
		n = n<<1 | d.zp.decode(&d.ctx[offset+n-1])
	}
	return n - 1<<b
}

// mtfIndex decodes the index of the next symbol in the move-to-front array,
// 256 for the end-of-block marker, after an index of prev.
func (d *bzzDecoder) mtfIndex(prev int) int {
	// Contexts 0 and 1 follow an index of 0 or 1, context 2 any other.
	cx := 2
	if prev < 2 {
		cx = prev
	}
	switch {
	case d.zp.decode(&d.ctx[cx]) == 1:
		return 0
	case d.zp.decode(&d.ctx[cx+3]) == 1:
		return 1
	}
	// Then indices of 1 to 7 bits: a flag in context base, the bits in the
	// contexts after it.
	for bits, base := 1, 6; bits <= 7; bits, base = bits+1, base+1<<bits {
		if d.zp.decode(&d.ctx[base]) == 1 {
			return 1<<bits + d.bin(base+1, bits)
		}
	}
	return 256
}

// block decodes one block, or returns nil at the end of the stream.
func (d *bzzDecoder) block() ([]byte, error) {
	size := d.raw(24)
	if size == 0 {
		return nil, nil
	}
	if size > maxBZZBlock {
		return nil, fmt.Errorf("godjvu: BZZ block of %d bytes", size)
	}
	// The speed at which symbol frequencies are forgotten.
	fshift := 0
	if d.zp.decodePass() == 1 {
		fshift = 1 + d.zp.decodePass()
	}

	var mtf [256]byte
	for i := range mtf {
		mtf[i] = byte(i)
	}
	var freq [4]uint32
	fadd := uint32(4)
	data := make([]byte, size)
	marker := -1
	idx := 3
	for i := range size {
		idx = d.mtfIndex(idx)
		if idx == 256 {
			if marker >= 0 {
				return nil, errors.New("godjvu: BZZ block with two end markers")
			}
			marker = i
			continue
		}
		data[i] = mtf[idx]

		// Move the symbol to the front by its estimated frequency
		// (spec 13.2.2.2).
		fadd += fadd >> fshift
		// The spec's prose says to divide by 0x10000000; its pseudo-code's
		// shift by 24 is what decodes.
		if fadd > 0x10000000 {
			fadd >>= 24
			for j := range freq {
				freq[j] >>= 24
			}
		}
		fc := fadd
		if idx < 4 {
			fc += freq[idx]
		}
		k := idx
		for ; k > 3; k-- {
			mtf[k] = mtf[k-1]
		}
		for ; k > 0 && fc >= freq[k-1]; k-- {
			mtf[k] = mtf[k-1]
			freq[k] = freq[k-1]
		}
		mtf[k] = data[i]
		freq[k] = fc
	}
	if marker <= 0 || marker >= size {
		return nil, errors.New("godjvu: BZZ block without its end marker")
	}

	// Invert the Burrows–Wheeler transform (spec 13.2.2.4).
	posn := make([]int32, size)
	var count [256]int
	for i, b := range data {
		if i != marker {
			posn[i] = int32(count[b])
			count[b]++
		}
	}
	// The marker sorts first, at 0.
	last := 1
	for i := range count {
		count[i], last = last, last+count[i]
	}
	if last != size {
		return nil, errors.New("godjvu: corrupt BZZ block")
	}
	out := make([]byte, size-1)
	k := 0
	for i := size - 2; i >= 0; i-- {
		b := data[k]
		out[i] = b
		k = count[b] + int(posn[k])
		if k >= size {
			return nil, errors.New("godjvu: corrupt BZZ block")
		}
	}
	if k != marker {
		return nil, errors.New("godjvu: corrupt BZZ block")
	}
	return out, nil
}
