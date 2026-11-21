package godjvu

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type testChunk struct {
	id   string
	data []byte
}

// writePage writes a single-page DjVu file: an INFO chunk with flags, then
// chunks.
func writePage(t *testing.T, path string, w, h int, flags byte, chunks ...testChunk) {
	t.Helper()
	chunk := func(id string, body []byte) []byte {
		var b bytes.Buffer
		b.WriteString(id)
		binary.Write(&b, binary.BigEndian, uint32(len(body)))
		b.Write(body)
		if len(body)%2 == 1 {
			b.WriteByte(0)
		}
		return b.Bytes()
	}
	info := []byte{byte(w >> 8), byte(w), byte(h >> 8), byte(h), 24, 0, 100, 0, 22, flags}
	var form bytes.Buffer
	form.WriteString("DJVU")
	form.Write(chunk("INFO", info))
	for _, c := range chunks {
		form.Write(chunk(c.id, c.data))
	}
	var file bytes.Buffer
	file.WriteString("AT&T")
	file.Write(chunk("FORM", form.Bytes()))
	if err := os.WriteFile(path, file.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// noiseLayer encodes a w×h image of colour noise with c44, returning its
// IW44 chunks' data: one chunk, as a foreground must be.
func noiseLayer(t *testing.T, w, h int, seed uint64) [][]byte {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 1))
	buf := []byte(fmt.Sprintf("P6\n%d %d\n255\n", w, h))
	for range 3 * w * h {
		buf = append(buf, byte(rng.IntN(256)))
	}
	return c44Layer(t, buf)
}

// whiteLayer encodes a white w×h image with c44.
func whiteLayer(t *testing.T, w, h int) [][]byte {
	t.Helper()
	return c44Layer(t, append([]byte(fmt.Sprintf("P5\n%d %d\n255\n", w, h)), bytes.Repeat([]byte{255}, w*h)...))
}

func c44Layer(t *testing.T, pnm []byte) [][]byte {
	t.Helper()
	dir := t.TempDir()
	src, enc := filepath.Join(dir, "src.pnm"), filepath.Join(dir, "out.djvu")
	if err := os.WriteFile(src, pnm, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("c44", "-slice", "100", src, enc).CombinedOutput(); err != nil {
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
	var out [][]byte
	for _, c := range p.Chunks {
		if c.ID == "BG44" {
			out = append(out, c.Data)
		}
	}
	return out
}

func layerChunks(id string, layer [][]byte) []testChunk {
	var cs []testChunk
	for _, d := range layer {
		cs = append(cs, testChunk{id, d})
	}
	return cs
}

// paletteChunk codes an FGbz chunk giving blit i the colour index[i].
func paletteChunk(t *testing.T, colours [][3]byte, index []int) testChunk {
	t.Helper()
	dir := t.TempDir()
	raw := make([]byte, 0, 2*len(index))
	for _, i := range index {
		raw = append(raw, byte(i>>8), byte(i))
	}
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("bzz", "-e", in, out).CombinedOutput(); err != nil {
		t.Fatalf("bzz: %v: %s", err, msg)
	}
	bz, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var fg bytes.Buffer
	fg.WriteByte(0x80)
	binary.Write(&fg, binary.BigEndian, uint16(len(colours)))
	for _, c := range colours {
		fg.Write([]byte{c[2], c[1], c[0]})
	}
	n := len(index)
	fg.Write([]byte{byte(n >> 16), byte(n >> 8), byte(n)})
	fg.Write(bz)
	return testChunk{"FGbz", fg.Bytes()}
}

// randomBlits returns n shapes of random size and pixels on a w×h page.
func randomBlits(rng *rand.Rand, w, h, n int) []Blit {
	var blits []Blit
	for range n {
		bw, bh := 1+rng.IntN(min(12, w)), 1+rng.IntN(min(12, h))
		s := newBitmap(bw, bh)
		for i := range s.Pix {
			if rng.IntN(4) > 0 {
				s.Pix[i] = 1
			}
		}
		blits = append(blits, Blit{s, rng.IntN(w - bw + 1), rng.IntN(h - bh + 1)})
	}
	return blits
}

// ddjvuPage renders page (from 0) of path with DjVuLibre at full size.
func ddjvuPage(t *testing.T, path string, page int, args ...string) (w, h int, rgb []byte) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "page.ppm")
	args = append([]string{"-format=ppm", fmt.Sprintf("-page=%d", page+1)}, args...)
	if len(args) == 2 {
		args = append(args, "-subsample=1")
	}
	if msg, err := exec.Command("ddjvu", append(args, path, out)...).CombinedOutput(); err != nil {
		t.Fatalf("ddjvu: %v: %s", err, msg)
	}
	// Full-size pages are large; don't keep them until the test ends.
	defer os.Remove(out)
	return readPNM(t, out)
}

// matchesDjVuLibre checks that page 0 of path renders as ddjvu renders it.
func matchesDjVuLibre(t *testing.T, path string) {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Image(0)
	if err != nil {
		t.Fatal(err)
	}
	w, h, want := ddjvuPage(t, path, 0)
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
		t.Fatalf("%dx%d, DjVuLibre %dx%d", b.Dx(), b.Dy(), w, h)
	}
	if n, worst := compareRGB(rgbOf(img), want); n != 0 {
		t.Errorf("%d samples differ by up to %d", n, worst)
	}
}

// Pages of real books render as DjVuLibre renders them at full size: the
// first, middle and last pages of each book, every page of DJVU_TEST_FILE.
func TestPagesMatchDjVuLibre(t *testing.T) {
	needDjVuLibre(t, "ddjvu")
	all := os.Getenv("DJVU_TEST_FILE")
	for _, path := range corpus(t) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			n := d.PageCount()
			pages := []int{0, n / 2, n - 1}
			if path == all {
				pages = pages[:0]
				for i := range n {
					pages = append(pages, i)
				}
			}
			for _, i := range pages {
				img, err := d.Image(i)
				if err != nil {
					t.Fatalf("page %d: %v", i+1, err)
				}
				_, _, want := ddjvuPage(t, path, i)
				if diff, worst := compareRGB(rgbOf(img), want); diff != 0 {
					t.Errorf("page %d: %d samples differ by up to %d", i+1, diff, worst)
				}
			}
		})
	}
}

// Backgrounds at every subsampling factor, on pages that are exact
// multiples of them and on pages they overhang, are enlarged as DjVuLibre
// enlarges them.
func TestBackgroundScaling(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44")
	const bw, bh = 13, 11
	layer := noiseLayer(t, bw, bh, 1)
	for f := 1; f <= 12; f++ {
		for _, short := range []int{0, f - 1} {
			w, h := bw*f-short, bh*f-short
			t.Run(fmt.Sprintf("%dx%d by %d", w, h, f), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "page.djvu")
				writePage(t, path, w, h, 1, layerChunks("BG44", layer)...)
				matchesDjVuLibre(t, path)
			})
		}
	}
}

// Masks show the foreground layer's colours, each foreground pixel
// covering a block, at every subsampling factor.
func TestForegroundLayer(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44")
	rng := rand.New(rand.NewPCG(2, 3))
	const w, h = 70, 50
	bg := noiseLayer(t, (w+2)/3, (h+2)/3, 4)
	for f := 1; f <= 12; f++ {
		t.Run(fmt.Sprint(f), func(t *testing.T) {
			fg := noiseLayer(t, (w+f-1)/f, (h+f-1)/f, uint64(f))
			chunks := []testChunk{{"Sjbz", encodeJB2(w, h, randomBlits(rng, w, h, 40))}}
			chunks = append(chunks, layerChunks("FG44", fg)...)
			chunks = append(chunks, layerChunks("BG44", bg)...)
			path := filepath.Join(t.TempDir(), "page.djvu")
			writePage(t, path, w, h, 1, chunks...)
			matchesDjVuLibre(t, path)
		})
	}
}

// Shapes of palette colours, overlapping at random and in any order, are
// painted as DjVuLibre paints them.
func TestPaletteOverlaps(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44", "bzz")
	rng := rand.New(rand.NewPCG(11, 12))
	const w, h = 60, 45
	bg := whiteLayer(t, w/3, h/3)
	colours := [][3]byte{{40, 30, 20}, {70, 90, 10}, {120, 5, 200}}
	for trial := range 100 {
		t.Run(fmt.Sprint(trial), func(t *testing.T) {
			blits := randomBlits(rng, w, h, 2+rng.IntN(12))
			index := make([]int, len(blits))
			for i := range index {
				index[i] = rng.IntN(len(colours))
			}
			chunks := []testChunk{{"Sjbz", encodeJB2(w, h, blits)}, paletteChunk(t, colours, index)}
			path := filepath.Join(t.TempDir(), "page.djvu")
			writePage(t, path, w, h, 1, append(chunks, layerChunks("BG44", bg)...)...)
			matchesDjVuLibre(t, path)
		})
	}
}

// A page without a background is bitonal: its mask is black, whatever
// colours it is given.
func TestNoBackground(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44", "bzz")
	rng := rand.New(rand.NewPCG(5, 5))
	const w, h = 40, 30
	blits := randomBlits(rng, w, h, 10)
	sjbz := testChunk{"Sjbz", encodeJB2(w, h, blits)}
	index := make([]int, len(blits))
	for name, chunks := range map[string][]testChunk{
		"palette":    {sjbz, paletteChunk(t, [][3]byte{{200, 10, 10}}, index)},
		"foreground": append([]testChunk{sjbz}, layerChunks("FG44", noiseLayer(t, 4, 3, 6))...),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "page.djvu")
			writePage(t, path, w, h, 1, chunks...)
			matchesDjVuLibre(t, path)
		})
	}
}

// Pages are turned as their INFO flags say.
func TestRotation(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44", "bzz")
	rng := rand.New(rand.NewPCG(7, 8))
	const w, h = 31, 20
	// Shapes apart from each other, in two colours, on a coloured
	// background: any turn of the page moves them all.
	var blits []Blit
	var index []int
	for y := 1; y+6 <= h; y += 7 {
		for x := 1; x+6 <= w; x += 7 {
			b := randomBlits(rng, 6, 6, 1)[0]
			b.X, b.Y = x+b.X, y+b.Y
			blits = append(blits, b)
			index = append(index, len(index)%2)
		}
	}
	chunks := []testChunk{{"Sjbz", encodeJB2(w, h, blits)}, paletteChunk(t, [][3]byte{{0, 0, 200}, {200, 0, 0}}, index)}
	chunks = append(chunks, layerChunks("BG44", noiseLayer(t, (w+2)/3, (h+2)/3, 9))...)
	for _, flags := range []byte{1, 5, 2, 6} {
		t.Run(fmt.Sprint(flags), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "page.djvu")
			writePage(t, path, w, h, flags, chunks...)
			matchesDjVuLibre(t, path)
			// Rendered small, the page turns as well.
			d, _ := Open(path)
			full, err := d.Image(0)
			if err != nil {
				t.Fatal(err)
			}
			b := full.Bounds()
			small, err := d.Render(0, b.Dx()/2, b.Dy()/2)
			if err != nil {
				t.Fatal(err)
			}
			want, got := rgbOf(resize(full, b.Dx()/2, b.Dy()/2)), rgbOf(small)
			var sum int
			for k := range got {
				sum += max(int(got[k])-int(want[k]), int(want[k])-int(got[k]))
			}
			if mean := float64(sum) / float64(len(got)); mean > 12 {
				t.Errorf("rendered small, %.1f levels from the page shrunk", mean)
			}
		})
	}
}

// Scaled renderings have the size asked for and stay close to DjVuLibre's
// own, though they are not made the same way.
func TestRender(t *testing.T) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	needDjVuLibre(t, "ddjvu")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Render(0, 0, 10); err == nil {
		t.Error("rendering at 0x10 did not fail")
	}
	for _, i := range []int{0, 1} {
		p, err := d.Page(i)
		if err != nil {
			t.Fatal(err)
		}
		pw, ph := p.Info.Size()
		w, h := pw/3, ph/3
		img, err := d.Render(i, w, h)
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
			t.Fatalf("page %d: %dx%d, asked for %dx%d", i+1, b.Dx(), b.Dy(), w, h)
		}
		_, _, want := ddjvuPage(t, path, i, fmt.Sprintf("-size=%dx%d", w, h))
		got := rgbOf(img)
		var sum int
		for k := range got {
			sum += max(int(got[k])-int(want[k]), int(want[k])-int(got[k]))
		}
		if mean := float64(sum) / float64(len(got)); mean > 4 {
			t.Errorf("page %d: samples differ from DjVuLibre's by %.1f on average", i+1, mean)
		}
	}
}

// Corrupt palettes return an error or a palette; they never panic.
func TestPaletteCorrupt(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	for range 500 {
		junk := make([]byte, rng.IntN(40))
		for i := range junk {
			junk[i] = byte(rng.IntN(256))
		}
		if rng.IntN(2) == 0 && len(junk) > 0 {
			junk[0] = 0x80
		}
		DecodePalette(junk)
	}
}

// Pages made for other devices' gammas are corrected to 2.2, layer by
// layer, so that overlapping palette colours add up corrected; gammas
// outside [0.3, 5] count as the nearer bound.
func TestGamma(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44", "bzz")
	pgm := []byte("P5\n256 3\n255\n")
	for range 3 {
		for v := range 256 {
			pgm = append(pgm, byte(v))
		}
	}
	ramp := c44Layer(t, pgm)
	blits := []Blit{{solid(4, 3), 0, 0}, {solid(4, 3), 2, 0}, {solid(3, 3), 8, 0}}
	pal := paletteChunk(t, [][3]byte{{100, 30, 0}, {120, 10, 200}}, []int{0, 1, 0})
	for _, gamma := range []byte{1, 3, 10, 30, 44, 50, 60, 255} {
		t.Run(fmt.Sprint(gamma), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "page.djvu")
			chunks := append([]testChunk{{"Sjbz", encodeJB2(256, 3, blits)}, pal}, layerChunks("BG44", ramp)...)
			writePage(t, path, 256, 3, 1, chunks...)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// The gamma byte follows INFO's id, size, sizes, version and
			// resolution.
			data[bytes.Index(data, []byte("INFO"))+16] = gamma
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			matchesDjVuLibre(t, path)
		})
	}
}

// Rendering small, straight at the size, looks as the full page shrunk:
// on average within a level or two, for pages of every kind.
func TestRenderSmallMatchesFull(t *testing.T) {
	for _, path := range corpus(t) {
		d, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{0, d.PageCount() / 2} {
			info, err := d.PageInfo(i)
			if err != nil {
				t.Fatal(err)
			}
			for _, div := range []int{3, 5} {
				w, h := info.Width/div, info.Height/div
				full, err := d.Image(i)
				if err != nil {
					t.Fatal(err)
				}
				want := rgbOf(resize(full, w, h))
				img, err := d.Render(i, w, h)
				if err != nil {
					t.Fatal(err)
				}
				got := rgbOf(img)
				var sum int
				for k := range got {
					sum += max(int(got[k])-int(want[k]), int(want[k])-int(got[k]))
				}
				if mean := float64(sum) / float64(len(got)); mean > 2 {
					t.Errorf("%s page %d at 1/%d: %.2f levels apart on average", filepath.Base(path), i+1, div, mean)
				}
			}
		}
	}
}

// BenchmarkRender renders DJVU_TEST_FILE's pages at a screen's size.
func BenchmarkRender(b *testing.B) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		b.Skip("set DJVU_TEST_FILE")
	}
	d, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	i := 0
	for b.Loop() {
		info, _ := d.PageInfo(i)
		d.Render(i, info.Width*1200/info.Height, 1200)
		i = (i + 1) % d.PageCount()
	}
}

// The case the earlier rule of runs missed: a shape of another colour
// opened before the pair keeps it together across a step left.
func TestPaletteGroups(t *testing.T) {
	needDjVuLibre(t, "ddjvu", "c44", "bzz")
	const w, h = 40, 30
	bg := whiteLayer(t, (w+2)/3, (h+2)/3)
	A, B := Blit{solid(7, 3), 10, 2}, Blit{solid(1, 6), 13, 0}
	F := func(x int) Blit { return Blit{solid(2, 2), x, 20} }
	P := func(x int) Blit { return Blit{solid(2, 2), x, 25} }
	for name, c := range map[string]struct {
		blits []Blit
		cols  []int
	}{
		"apart":           {[]Blit{A, F(22), B}, []int{1, 0, 1}},
		"opened before":   {[]Blit{P(5), A, F(22), B}, []int{0, 1, 0, 1}},
		"opened at A":     {[]Blit{P(10), A, F(22), B}, []int{0, 1, 0, 1}},
		"opened right":    {[]Blit{P(11), A, F(22), B}, []int{0, 1, 0, 1}},
		"opened after":    {[]Blit{A, P(10), F(22), B}, []int{1, 0, 0, 1}},
		"three colours":   {[]Blit{P(5), A, F(22), B}, []int{2, 1, 2, 1}},
		"filler between":  {[]Blit{A, F(11), B}, []int{0, 1, 0}},
		"same colour run": {[]Blit{A, F(13), B}, []int{0, 0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			chunks := []testChunk{{"Sjbz", encodeJB2(w, h, c.blits)},
				paletteChunk(t, [][3]byte{{10, 10, 10}, {37, 37, 37}, {90, 20, 5}}, c.cols)}
			path := filepath.Join(t.TempDir(), "page.djvu")
			writePage(t, path, w, h, 1, append(chunks, layerChunks("BG44", bg)...)...)
			matchesDjVuLibre(t, path)
		})
	}
}
