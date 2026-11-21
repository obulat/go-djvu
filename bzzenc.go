package godjvu

import (
	"slices"
)

// bzzBlock is the size of the blocks EncodeBZZ makes: well under the
// 4 MiB the decoders take.
const bzzBlock = 1 << 20

// EncodeBZZ compresses data with BZZ, as DecodeBZZ and DjVuLibre's tools
// decompress it (spec Appendix 4).
func EncodeBZZ(data []byte) []byte {
	e := bzzEncoder{zp: newZPWriter()}
	for len(data) > 0 {
		n := min(len(data), bzzBlock)
		e.block(data[:n])
		data = data[n:]
	}
	e.raw(24, 0) // the block of size 0 ends the stream
	return e.zp.bytes()
}

type bzzEncoder struct {
	zp  *zpWriter
	ctx [bzzContexts]uint8
}

// raw codes a b-bit number in pass-through mode, as raw decodes it.
func (e *bzzEncoder) raw(b, v int) {
	for i := b - 1; i >= 0; i-- {
		e.zp.encodePass(v >> i & 1)
	}
}

// bin codes a b-bit number with the contexts from offset on, as bin
// decodes it.
func (e *bzzEncoder) bin(offset, b, v int) {
	n := 1
	for i := b - 1; i >= 0; i-- {
		bit := v >> i & 1
		e.zp.encode(&e.ctx[offset+n-1], bit)
		n = n<<1 | bit
	}
}

// mtfIndex codes idx, 256 for the end-of-block marker, after an index of
// prev, as mtfIndex decodes it.
func (e *bzzEncoder) mtfIndex(idx, prev int) {
	cx := 2
	if prev < 2 {
		cx = prev
	}
	e.zp.encode(&e.ctx[cx], b2i(idx == 0))
	if idx == 0 {
		return
	}
	e.zp.encode(&e.ctx[cx+3], b2i(idx == 1))
	if idx == 1 {
		return
	}
	for bits, base := 1, 6; bits <= 7; bits, base = bits+1, base+1<<bits {
		in := idx < 2<<bits
		e.zp.encode(&e.ctx[base], b2i(in))
		if in {
			e.bin(base+1, bits, idx-1<<bits)
			return
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// block codes one block of data.
func (e *bzzEncoder) block(data []byte) {
	bwt, marker := burrowsWheeler(data)
	size := len(bwt)
	e.raw(24, size)
	e.zp.encodePass(0) // fshift 0: frequencies kept longest

	var mtf [256]byte
	var pos [256]int // where each byte is in mtf
	for i := range mtf {
		mtf[i], pos[i] = byte(i), i
	}
	var freq [4]uint32
	fadd := uint32(4)
	idx := 3
	for i, c := range bwt {
		if i == marker {
			e.mtfIndex(256, idx)
			idx = 256
			continue
		}
		next := pos[c]
		e.mtfIndex(next, idx)
		idx = next

		// The decoder's update, as it does it.
		fadd += fadd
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
			pos[mtf[k]] = k
		}
		for ; k > 0 && fc >= freq[k-1]; k-- {
			mtf[k] = mtf[k-1]
			pos[mtf[k]] = k
			freq[k] = freq[k-1]
		}
		mtf[k], pos[c] = c, k
		freq[k] = fc
	}
}

// burrowsWheeler transforms data and an end marker, which sorts before
// every byte: the last column of the sorted rotations, with the marker's
// place in it, as the decoder inverts them.
func burrowsWheeler(data []byte) ([]byte, int) {
	n := len(data) + 1
	sa := suffixArray(data)
	out := make([]byte, n)
	marker := -1
	for i, s := range sa {
		if s == 0 {
			marker = i
			continue
		}
		out[i] = data[s-1]
	}
	return out, marker
}

// suffixArray sorts the suffixes of data and the marker after it, which
// sorts first, by prefix doubling: suffix i at sa[k] is the k-th smallest.
func suffixArray(data []byte) []int {
	n := len(data) + 1
	sa := make([]int, n)
	rank := make([]int, n)
	tmp := make([]int, n)
	for i := range n {
		sa[i] = i
		if i < len(data) {
			rank[i] = int(data[i]) + 1
		}
	}
	for step := 1; ; step *= 2 {
		key := func(i int) (int, int) {
			if i+step < n {
				return rank[i], rank[i+step]
			}
			return rank[i], -1
		}
		slices.SortFunc(sa, func(a, b int) int {
			a1, a2 := key(a)
			b1, b2 := key(b)
			if a1 != b1 {
				return a1 - b1
			}
			return a2 - b2
		})
		tmp[sa[0]] = 0
		for i := 1; i < n; i++ {
			p1, p2 := key(sa[i-1])
			c1, c2 := key(sa[i])
			tmp[sa[i]] = tmp[sa[i-1]]
			if p1 != c1 || p2 != c2 {
				tmp[sa[i]]++
			}
		}
		copy(rank, tmp)
		if rank[sa[n-1]] == n-1 {
			return sa
		}
	}
}
