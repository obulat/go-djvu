package godjvu

// zpWriter is the Z´-coder's encoder: what zpDecoder decodes. The spec
// describes the decoder only; this follows from it. The code values the
// decoder can still read form an interval [L, L+0x10000-A) of the bits
// read so far: a more probable symbol moves L up by Z-A, a less probable
// one keeps it, and renormalizing doubles L and the width.
type zpWriter struct {
	a int32
	// L is bits, which have left the window, then the 16 bits of low,
	// which can carry into them.
	low  uint32
	bits []byte // one per bit, for carrying through them
}

func newZPWriter() *zpWriter { return &zpWriter{} }

// add adds v to L, carrying into the bits that have left the window.
func (z *zpWriter) add(v uint32) {
	z.low += v
	if z.low < 0x10000 {
		return
	}
	z.low -= 0x10000
	for i := len(z.bits) - 1; i >= 0; i-- {
		if z.bits[i] == 0 {
			z.bits[i] = 1
			return
		}
		z.bits[i] = 0
	}
	panic("zpWriter: carry out of the code")
}

func (z *zpWriter) renormalize() {
	for z.a >= 0x8000 {
		z.a = z.a + z.a - 0x10000
		z.bits = append(z.bits, byte(z.low>>15))
		z.low = z.low << 1 & 0xffff
	}
}

// encode codes bit in context *k, as decode decodes it.
func (z *zpWriter) encode(k *uint8, bit int) {
	s := &zpTable[*k]
	zz := z.a + int32(s.delta)
	if d := 0x6000 + (zz+z.a)>>2; zz > d {
		zz = d
	}
	if bit == int(*k&1) {
		z.add(uint32(zz - z.a))
		if z.a >= int32(s.theta) && zz >= 0x8000 {
			*k = s.mps
		}
		z.a = zz
	} else {
		z.a += 0x10000 - zz
		*k = s.lps
	}
	z.renormalize()
}

// encodePass codes bit without a context, as decodePass decodes it.
func (z *zpWriter) encodePass(bit int) {
	zz := 0x8000 + z.a>>1
	if bit == 0 {
		z.add(uint32(zz - z.a))
		z.a = zz
	} else {
		z.a += 0x10000 - zz
	}
	z.renormalize()
}

// bytes ends the code and returns it: the interval's last value, whose
// trailing 1s the decoder supplies itself past the end of the data.
func (z *zpWriter) bytes() []byte {
	z.add(uint32(0xffff - z.a))
	bits := append(z.bits, make([]byte, 16)...)
	for i := range 16 {
		bits[len(z.bits)+i] = byte(z.low >> (15 - i) & 1)
	}
	out := make([]byte, (len(bits)+7)/8)
	for i := range out {
		out[i] = 0xff // padding reads as the 1s past the end
	}
	for i, b := range bits {
		if b == 0 {
			out[i/8] &^= 0x80 >> (i % 8)
		}
	}
	for len(out) > 0 && out[len(out)-1] == 0xff {
		out = out[:len(out)-1]
	}
	return out
}
