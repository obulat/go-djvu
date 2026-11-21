package godjvu

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// readPNM reads a binary PGM (P5) or PPM (P6) as RGB bytes.
func readPNM(t *testing.T, path string) (w, h int, rgb []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(data))
	var magic string
	var maxv int
	if _, err := fmt.Fscan(r, &magic, &w, &h, &maxv); err != nil {
		t.Fatal(err)
	}
	r.ReadByte()
	switch magic {
	case "P6":
		rgb = make([]byte, 3*w*h)
		if _, err := io.ReadFull(r, rgb); err != nil {
			t.Fatal(err)
		}
	case "P5":
		g := make([]byte, w*h)
		if _, err := io.ReadFull(r, g); err != nil {
			t.Fatal(err)
		}
		rgb = make([]byte, 3*w*h)
		for i, v := range g {
			rgb[3*i], rgb[3*i+1], rgb[3*i+2] = v, v, v
		}
	default:
		t.Fatalf("%s: unexpected %s", path, magic)
	}
	return w, h, rgb
}

func rgbOf(img image.Image) []byte {
	b := img.Bounds()
	out := make([]byte, 0, 3*b.Dx()*b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			out = append(out, byte(r>>8), byte(g>>8), byte(bl>>8))
		}
	}
	return out
}

// compareRGB returns how many samples differ and the largest difference.
func compareRGB(a, b []byte) (n, worst int) {
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > 0 {
			n++
		}
		worst = max(worst, d)
	}
	return n, worst
}

// decodeLayer decodes a page's chunks of one IW44 kind.
func decodeLayer(p *Page, id string) (*IW44, error) {
	var im IW44
	found := false
	for _, c := range p.Chunks {
		if c.ID == id {
			found = true
			if err := im.Decode(c.Data); err != nil {
				return nil, err
			}
		}
	}
	if !found {
		return nil, nil
	}
	return &im, nil
}

// c44Case encodes a source image with c44 and compares the decode with
// ddjvu's rendering at full size.
func c44Case(t *testing.T, src string, args ...string) (n, worst, total int) {
	t.Helper()
	dir := t.TempDir()
	enc := filepath.Join(dir, "out.djvu")
	if msg, err := exec.Command("c44", append(args, src, enc)...).CombinedOutput(); err != nil {
		t.Fatalf("c44: %v: %s", err, msg)
	}
	d, err := Open(enc)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	im, err := decodeLayer(p, "BG44")
	if err != nil {
		t.Fatal(err)
	}
	img, err := im.Image()
	if err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(dir, "ref.ppm")
	if msg, err := exec.Command("ddjvu", "-format=ppm", "-subsample=1", enc, ref).CombinedOutput(); err != nil {
		t.Fatalf("ddjvu: %v: %s", err, msg)
	}
	_, _, want := readPNM(t, ref)
	got := rgbOf(img)
	n, worst = compareRGB(got, want)
	return n, worst, len(want)
}

func testImage(t *testing.T, gray bool, w, h int) string {
	t.Helper()
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	for _, tool := range []string{"ddjvu", "c44"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("DjVuLibre's %s is not installed", tool)
		}
	}
	format, ext := "-format=ppm", "ppm"
	if gray {
		format, ext = "-format=pgm", "pgm"
	}
	out := filepath.Join(t.TempDir(), "src."+ext)
	if msg, err := exec.Command("ddjvu", format, "-page=1", fmt.Sprintf("-size=%dx%d", w, h), path, out).CombinedOutput(); err != nil {
		t.Fatalf("ddjvu: %v: %s", err, msg)
	}
	return out
}

func TestIW44MatchesC44(t *testing.T) {
	for _, c := range []struct {
		name string
		gray bool
		w, h int
		args []string
	}{
		{"gray", true, 250, 384, nil},
		{"color", false, 250, 384, nil},
		{"odd size", false, 251, 383, nil},
		{"several chunks", false, 250, 384, []string{"-slice", "20,40,60,80,100"}},
		{"chroma delay", false, 250, 384, []string{"-crcbdelay", "5"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := testImage(t, c.gray, c.w, c.h)
			n, worst, total := c44Case(t, src, c.args...)
			if n != 0 {
				t.Errorf("%d of %d samples differ, by up to %d", n, total, worst)
			}
		})
	}
}

// Layers of real books decode as DjVuLibre renders them, extracted on their
// own with djvuextract: the first, middle and last pages of each book.
func TestLayersMatchDjVuLibre(t *testing.T) {
	for _, tool := range []string{"ddjvu", "djvuextract"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("DjVuLibre's %s is not installed", tool)
		}
	}
	dir := t.TempDir()
	for _, path := range corpus(t) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			n := d.PageCount()
			for _, i := range []int{0, n / 2, n - 1} {
				p, err := d.Page(i)
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range []string{"BG44", "FG44"} {
					im, err := decodeLayer(p, id)
					if err != nil {
						t.Fatalf("page %d %s: %v", i+1, id, err)
					}
					if im == nil {
						continue
					}
					layer, ref := filepath.Join(dir, "layer.iw44"), filepath.Join(dir, "layer.ppm")
					if out, err := exec.Command("djvuextract", path, fmt.Sprintf("-page=%d", i+1), id+"="+layer).CombinedOutput(); err != nil {
						t.Fatalf("djvuextract: %v: %s", err, out)
					}
					if out, err := exec.Command("ddjvu", "-format=ppm", layer, ref).CombinedOutput(); err != nil {
						t.Fatalf("ddjvu: %v: %s", err, out)
					}
					w, h, want := readPNM(t, ref)
					if w != im.Width || h != im.Height {
						t.Fatalf("page %d %s: %dx%d, DjVuLibre %dx%d", i+1, id, im.Width, im.Height, w, h)
					}
					img, err := im.Image()
					if err != nil {
						t.Fatal(err)
					}
					if diff, worst := compareRGB(rgbOf(img), want); diff != 0 {
						t.Errorf("page %d %s: %d samples differ by up to %d", i+1, id, diff, worst)
					}
				}
			}
		})
	}
}

// Sharp black-and-white detail overflows the inverse transform's 16 bits,
// and wraps around as it does in DjVuLibre.
func TestIW44Overflow(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44")
	rng := rand.New(rand.NewPCG(3, 4))
	const w, h = 96, 64
	buf := []byte(fmt.Sprintf("P5\n%d %d\n255\n", w, h))
	for range w * h {
		buf = append(buf, byte(255*rng.IntN(2)))
	}
	src := filepath.Join(t.TempDir(), "noise.pgm")
	if err := os.WriteFile(src, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, slices := range []string{"74", "100", "140"} {
		if n, worst, _ := c44Case(t, src, "-slice", slices); n != 0 {
			t.Errorf("%s slices: %d samples differ by up to %d", slices, n, worst)
		}
	}
}
