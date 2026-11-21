package godjvu

import (
	"bytes"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// encodeBZZ compresses data with DjVuLibre's bzz tool, the reference the
// decoder is checked against as a black box.
func encodeBZZ(t *testing.T, data []byte) []byte {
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
	if msg, err := exec.Command(bin, "-e", in, out).CombinedOutput(); err != nil {
		t.Fatalf("bzz -e: %v: %s", err, msg)
	}
	enc, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestDecodeBZZ(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	random := make([]byte, 50_000)
	for i := range random {
		random[i] = byte(rng.IntN(256))
	}
	skewed := make([]byte, 200_000)
	for i := range skewed {
		skewed[i] = "aaaaaaabbbccd\n"[rng.IntN(14)]
	}
	tests := map[string][]byte{
		"one byte":   []byte("x"),
		"text":       []byte(strings.Repeat("Маленькая книжка о большой памяти. The quick brown fox. ", 300)),
		"random":     random,
		"skewed":     skewed,
		"all bytes":  bytes.Repeat([]byte{0, 1, 2, 3, 255, 254, 128, 7}, 4096),
		"one symbol": bytes.Repeat([]byte{'z'}, 100_000),
		// Larger than one block, so the contexts carry over.
		"several blocks": bytes.Repeat(random, 30),
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := DecodeBZZ(encodeBZZ(t, data))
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
		})
	}
}

func TestDecodeBZZEmpty(t *testing.T) {
	got, err := DecodeBZZ(encodeBZZ(t, nil))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestDecodeBZZCorrupt(t *testing.T) {
	enc := encodeBZZ(t, []byte(strings.Repeat("hello, world ", 1000)))
	for i := 4; i < len(enc); i += 7 {
		bad := bytes.Clone(enc)
		bad[i] ^= 0x5a
		// Must not panic; an error or wrong bytes are both acceptable.
		DecodeBZZ(bad)
	}
}
