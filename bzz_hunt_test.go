package godjvu

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func encodeBZZSize(t *testing.T, data []byte, kb int) []byte {
	t.Helper()
	bin, err := exec.LookPath("bzz")
	if err != nil {
		t.Skip("DjVuLibre's bzz tool is not installed")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command(bin, fmt.Sprintf("-e%d", kb), in, out).CombinedOutput(); err != nil {
		t.Fatalf("bzz -e: %v: %s", err, msg)
	}
	enc, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

// huntHeaders returns the size and fshift of each block, decoding the stream.
func huntHeaders(data []byte) (sizes, fshifts []int) {
	d := bzzDecoder{zp: newZPDecoder(data)}
	for {
		// Peek by decoding: block() decodes the header itself, so record it
		// with a copy of the decoder state taken before.
		saved := *d.zp
		savedCtx := d.ctx
		size := d.raw(24)
		fs := 0
		if d.zp.decodePass() == 1 {
			fs = 1 + d.zp.decodePass()
		}
		*d.zp = saved
		d.ctx = savedCtx
		if size == 0 {
			return
		}
		sizes = append(sizes, size)
		fshifts = append(fshifts, fs)
		if b, err := d.block(); err != nil || b == nil {
			return
		}
	}
}

func huntCheck(t *testing.T, data []byte, kb int) {
	t.Helper()
	enc := encodeBZZSize(t, data, kb)
	got, err := DecodeBZZ(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		n := 0
		for n < min(len(got), len(data)) && got[n] == data[n] {
			n++
		}
		t.Fatalf("decoded %d bytes, want %d; first difference at %d", len(got), len(data), n)
	}
	sizes, fs := huntHeaders(enc)
	t.Logf("len %d kb %d: blocks %v fshift %v", len(data), kb, sizes, fs)
}

func huntText(n int, seed uint64) []byte {
	rng := rand.New(rand.NewPCG(seed, 7))
	b := make([]byte, n)
	for i := range b {
		b[i] = "the quick brown fox jumps \n\x00\xff"[rng.IntN(29)]
	}
	return b
}

func TestHuntBlockBoundaries(t *testing.T) {
	for _, kb := range []int{900, 1000} {
		for _, d := range []int{-2, -1, 0, 1, 2} {
			n := kb*1024 + d
			t.Run(fmt.Sprintf("%dk%+d", kb, d), func(t *testing.T) {
				huntCheck(t, huntText(n, uint64(n)), kb)
			})
		}
	}
}

func TestHunt4MiB(t *testing.T) {
	for _, n := range []int{4<<20 - 1, 4 << 20, 4<<20 + 1, 9<<20 + 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			huntCheck(t, huntText(n, uint64(n)), 4096)
		})
	}
}

func TestHuntLongRuns(t *testing.T) {
	var b []byte
	rng := rand.New(rand.NewPCG(3, 4))
	for len(b) < 3<<20 {
		b = append(b, bytes.Repeat([]byte{byte(rng.IntN(256))}, 1+rng.IntN(200000))...)
	}
	huntCheck(t, b, 4096)
	huntCheck(t, make([]byte, 4<<20), 4096)
}

func TestHuntAllBytes(t *testing.T) {
	var b []byte
	for r := range 300 {
		for i := range 256 {
			b = append(b, byte(i*(2*r+1)))
		}
	}
	huntCheck(t, b, 900)
	for n := 1; n <= 300; n++ {
		huntCheck(t, b[:n], 900)
	}
}

func TestHuntSmall(t *testing.T) {
	for n := 1; n <= 64; n++ {
		huntCheck(t, huntText(n, uint64(n)), 900)
		huntCheck(t, bytes.Repeat([]byte{byte(n)}, n), 900)
	}
}

func huntNoPanic(t *testing.T, data []byte) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		DecodeBZZ(data)
	}()
	select {
	case p := <-done:
		if p != nil {
			t.Fatalf("panic on %x: %v", data, p)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("hang on %x", data)
	}
}

func TestHuntTruncated(t *testing.T) {
	enc := encodeBZZSize(t, huntText(5000, 1), 900)
	for n := range len(enc) {
		huntNoPanic(t, enc[:n])
	}
}

func TestHuntGarbage(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	for i := range 300 {
		b := make([]byte, 1+rng.IntN(64))
		for j := range b {
			b[j] = byte(rng.IntN(256))
		}
		if i%3 == 0 {
			b[0] |= 0x80
		}
		huntNoPanic(t, b)
	}
}

// One input byte claims a block of 16,711,680 bytes, four times the largest
// the encoder makes (4096 KiB); maxBZZBlock (1<<24) cannot reject any 24-bit
// size, so the decoder allocates and decodes 16 MB before failing.
func TestHuntHugeBlockSize(t *testing.T) {
	var m0, m1 runtimeMem
	m0.read()
	_, err := DecodeBZZ([]byte{0x00})
	m1.read()
	if mb := (m1.total - m0.total) >> 20; mb > 4 {
		t.Errorf("1-byte input allocated %d MB (err %v)", mb, err)
	}
}

// A second block's header is read with A != 0, the only place BZZ's
// pass-through decoding sees a nonzero A. DjVuLibre's encoder splits the
// interval at 0x8000 + A/2 there, not the spec's 0x8000 + 3A/8, so the
// second block's size is misread (998 instead of 1001).
func TestHuntMultiBlockPassThrough(t *testing.T) {
	data := append(huntText(921599, 5), huntText(1000, 1100)...)
	huntCheck(t, data, 900)
}

type runtimeMem struct{ total uint64 }

func (m *runtimeMem) read() {
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	m.total = s.TotalAlloc
}
