package godjvu

import (
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The tests here craft IW44 data with exactly chosen coefficients, which
// DjVuLibre then renders: impulse responses that pin down the inverse
// transform where encoders' output can't.

// zpEncoder produces data that zpDecoder decodes to chosen decisions. It
// tracks the range of values the decoder's code register may have read: the
// decoder's C is read - o, read being the integer of the bits read so far.
type zpEncoder struct {
	a      int32
	lo, hi *big.Int
	o      *big.Int
	bits   int
}

func newZPEncoder() *zpEncoder {
	return &zpEncoder{lo: big.NewInt(0), hi: big.NewInt(0x10000), o: big.NewInt(0), bits: 16}
}

// split keeps the values with C >= z (upper) or C < z.
func (e *zpEncoder) split(z int32, upper bool) {
	bound := new(big.Int).Add(big.NewInt(int64(z)), e.o)
	if upper {
		if e.lo.Cmp(bound) < 0 {
			e.lo.Set(bound)
		}
	} else if e.hi.Cmp(bound) > 0 {
		e.hi.Set(bound)
	}
	if e.lo.Cmp(e.hi) >= 0 {
		panic("zpEncoder: empty interval")
	}
}

func (e *zpEncoder) lps(z int32) {
	e.split(z, false)
	d := int64(0x10000 - z)
	e.a += int32(d)
	e.o.Sub(e.o, big.NewInt(d))
}

func (e *zpEncoder) renormalize() {
	for e.a >= 0x8000 {
		e.a = e.a + e.a - 0x10000
		e.lo.Lsh(e.lo, 1)
		e.hi.Lsh(e.hi, 1)
		e.o.Lsh(e.o, 1)
		e.o.Add(e.o, big.NewInt(0x10000))
		e.bits++
	}
}

func (e *zpEncoder) encode(k *uint8, bit int) {
	s := &zpTable[*k]
	z := e.a + int32(s.delta)
	if d := 0x6000 + (z+e.a)>>2; z > d {
		z = d
	}
	if bit == int(*k&1) {
		e.split(z, true)
		if e.a >= int32(s.theta) && z >= 0x8000 {
			*k = s.mps
		}
		e.a = z
	} else {
		e.lps(z)
		*k = s.lps
	}
	e.renormalize()
}

func (e *zpEncoder) encodePassIW(bit int) {
	z := 0x8000 + (3*e.a)>>3
	if bit == 0 {
		e.split(z, true)
		e.a = z
	} else {
		e.lps(z)
	}
	e.renormalize()
}

// bytes returns data that, followed by the decoder's 1-bits, reads inside
// the range.
func (e *zpEncoder) bytes() []byte {
	x := new(big.Int).Lsh(e.lo, 1)
	n := e.bits + 1
	if new(big.Int).Add(x, big.NewInt(1)).Cmp(new(big.Int).Lsh(e.hi, 1)) >= 0 {
		panic("zpEncoder: no room for the tail")
	}
	nbytes := (n + 7) / 8
	pad := nbytes*8 - n
	x.Lsh(x, uint(pad))
	x.Or(x, big.NewInt(int64(1<<pad-1)))
	out := make([]byte, nbytes)
	b := x.Bytes()
	copy(out[nbytes-len(b):], b)
	return out
}

// impulse is one coefficient to activate, once its step is at most maxStep.
type impulse struct {
	block, index int
	negative     bool
	maxStep      int32
}

// encodeImpulse codes slices slices of a grey w×h IW44 image whose only
// coefficient is imp, activated as soon as it may be and never raised.
func encodeImpulse(w, h int, imp impulse, slices int) []byte {
	c := newComponent(w, h)
	e := newZPEncoder()
	for range slices {
		for b := range c.coef {
			coef := &c.coef[b]
			first, n := bandBuckets[c.band][0], bandBuckets[c.band][1]
			start, end := first*16, (first+n)*16
			var flags [1024]uint8
			var bucketFlags [64]uint8
			var bandFlags uint8
			for j := start; j < end; j++ {
				if s := c.step[stepIndex(j)]; s > 0 && s < 0x8000 {
					f := uint8(flagPotential)
					if coef[j] != 0 {
						f = flagActive
					}
					flags[j] = f
					bucketFlags[j/16] |= f
					bandFlags |= f
				}
			}
			bandActive := 0
			if bandFlags&flagActive != 0 {
				bandActive = 1
			}
			i := imp.index
			on := b == imp.block && i >= start && i < end && flags[i] == flagPotential && c.step[stepIndex(i)] <= imp.maxStep
			bit := func(v bool) int {
				if v {
					return 1
				}
				return 0
			}
			decodeBuckets := true
			if n == 16 && bandActive == 0 {
				decodeBuckets = false
				if bandFlags&flagPotential != 0 {
					e.encode(&c.bucketCtx, bit(on))
					decodeBuckets = on
				}
			}
			if decodeBuckets {
				// All the buckets' decisions, then the activations, as
				// the decoder reads them.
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
					e.encode(&c.coefCtx[c.band][bandActive][n0], bit(on && i/16 == j))
				}
				if on {
					j := i / 16
					active := bit(bucketFlags[j]&flagActive != 0)
					np := 0
					for k := 16 * j; k < 16*j+16; k++ {
						if flags[k] == flagPotential {
							np++
						}
					}
					for k := 16 * j; k < 16*j+16; k++ {
						if flags[k] != flagPotential {
							continue
						}
						e.encode(&c.activateCtx[active][min(7, np)], bit(k == i))
						if k == i {
							v := 11 * c.step[stepIndex(k)] / 8
							if imp.negative {
								v = -v
							}
							e.encodePassIW(bit(imp.negative))
							coef[k] = v
							np = 0
						}
						if np > 0 {
							np--
						}
					}
				}
			}
			for j := start; j < end; j++ {
				if flags[j] != flagActive {
					continue
				}
				s := c.step[stepIndex(j)]
				a := coef[j]
				neg := a < 0
				if neg {
					a = -a
				}
				if a <= 3*s {
					e.encode(&c.increaseCtx, 0)
				} else {
					e.encodePassIW(0)
				}
				a = a/(2*s)*(2*s) + s/2
				if neg {
					a = -a
				}
				coef[j] = a
			}
		}
		c.endSlice()
	}
	return e.bytes()
}

// writePhoto writes a DjVu page holding one grey BG44 chunk.
func writePhoto(t *testing.T, path string, w, h, slices int, data []byte) {
	t.Helper()
	bg := append([]byte{0, byte(slices), 0x81, 2, byte(w >> 8), byte(w), byte(h >> 8), byte(h), 0x80}, data...)
	writePage(t, path, w, h, 1, testChunk{"BG44", bg})
}

// colIndex is the index of the coefficient in row 0, column col of a block.
func colIndex(col int) int {
	i := 0
	for k, bit := range []int{0, 2, 4, 6, 8} {
		if col>>(4-k)&1 == 1 {
			i |= 1 << bit
		}
	}
	return i
}

func needDjVuLibre(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("DjVuLibre's %s is not installed", tool)
		}
	}
}

// One horizontal detail at a time, at every odd position of rows of 2 to 11
// samples at scales 16 to 2, decodes as DjVuLibre renders it: these cover
// the rows of 4 to 7 samples whose ends DjVuLibre treats its own way.
func TestIW44SingleCoefficients(t *testing.T) {
	needDjVuLibre(t, "ddjvu")
	dir := t.TempDir()
	for _, s := range []int{16, 8, 4, 2} {
		for kmax := 1; kmax <= 10; kmax++ {
			w := kmax*s + 1
			for j := 1; j <= kmax; j += 2 {
				x := j * s
				if col := x % 32; col%s != 0 || (col/s)%2 == 0 {
					continue
				}
				for _, neg := range []bool{false, true} {
					imp := impulse{x / 32, colIndex(x % 32), neg, 4096}
					path, ref := filepath.Join(dir, "p.djvu"), filepath.Join(dir, "p.ppm")
					writePhoto(t, path, w, 8, 99, encodeImpulse(w, 8, imp, 99))
					d, err := Open(path)
					if err != nil {
						t.Fatal(err)
					}
					p, _ := d.Page(0)
					im, err := decodeLayer(p, "BG44")
					if err != nil {
						t.Fatal(err)
					}
					if im.comps[0].coef[imp.block][imp.index] == 0 {
						t.Fatalf("width %d: the coefficient at x=%d did not activate", w, x)
					}
					if out, err := exec.Command("ddjvu", "-format=ppm", "-subsample=1", path, ref).CombinedOutput(); err != nil {
						t.Fatalf("ddjvu: %v: %s", err, out)
					}
					_, _, want := readPNM(t, ref)
					img, _ := im.Image()
					if n, worst := compareRGB(rgbOf(img), want); n != 0 {
						t.Errorf("width %d, scale %d, detail at x=%d (negative %v): %d samples differ by up to %d", w, s, x, neg, n, worst)
					}
				}
			}
		}
	}
}

// c44's output decodes exactly at every width from 8 to 130 pixels.
func TestIW44Widths(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44")
	dir := t.TempDir()
	for w := 8; w <= 130; w++ {
		src := filepath.Join(dir, "w.pgm")
		buf := []byte(fmt.Sprintf("P5\n%d 40\n255\n", w))
		for y := range 40 {
			for x := range w {
				buf = append(buf, byte(min(255, (x%32)*8+y)))
			}
		}
		if err := os.WriteFile(src, buf, 0o644); err != nil {
			t.Fatal(err)
		}
		if n, worst, _ := c44Case(t, src); n != 0 {
			t.Errorf("width %d: %d samples differ by up to %d", w, n, worst)
		}
	}
}
