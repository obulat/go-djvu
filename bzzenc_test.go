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

func bzzSamples() map[string][]byte {
	rng := rand.New(rand.NewPCG(1, 2))
	noise := make([]byte, 70000)
	for i := range noise {
		noise[i] = byte(rng.IntN(256))
	}
	skewed := make([]byte, 50000)
	for i := range skewed {
		skewed[i] = "aaaaaaaabbbbccd\x00"[rng.IntN(16)]
	}
	big := bytes.Repeat([]byte("(maparea \"#12\" \"Глава\" (rect 1 2 3 4))\n"), bzzBlock/30)
	return map[string][]byte{
		"empty":    {},
		"one":      {'x'},
		"text":     []byte(strings.Repeat("Маленькая книжка о большой памяти. ", 40)),
		"same":     bytes.Repeat([]byte{7}, 100000),
		"noise":    noise,
		"skewed":   skewed,
		"2 blocks": big,
	}
}

// What EncodeBZZ compresses, DecodeBZZ and DjVuLibre's bzz decompress.
func TestEncodeBZZ(t *testing.T) {
	_, err := exec.LookPath("bzz")
	dir := t.TempDir()
	for name, data := range bzzSamples() {
		enc := EncodeBZZ(data)
		got, derr := DecodeBZZ(enc)
		if derr != nil || !bytes.Equal(got, data) {
			t.Errorf("%s: decoded %d bytes of %d, %v", name, len(got), len(data), derr)
			continue
		}
		if err != nil {
			continue
		}
		in, out := filepath.Join(dir, "in.bzz"), filepath.Join(dir, "out")
		os.WriteFile(in, enc, 0o644)
		if msg, err := exec.Command("bzz", "-d", in, out).CombinedOutput(); err != nil {
			t.Errorf("%s: bzz -d: %v: %s", name, err, msg)
			continue
		}
		if dj, _ := os.ReadFile(out); !bytes.Equal(dj, data) {
			t.Errorf("%s: bzz -d gives %d bytes of %d", name, len(dj), len(data))
		}
		t.Logf("%s: %d bytes to %d", name, len(data), len(enc))
	}
}
