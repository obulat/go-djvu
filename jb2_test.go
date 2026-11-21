package godjvu

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func readPBM(t *testing.T, path string) *Bitmap {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(data))
	var magic string
	var w, h int
	if _, err := fmt.Fscan(r, &magic, &w, &h); err != nil || magic != "P4" {
		t.Fatalf("%s is not a P4 PBM: %v", path, err)
	}
	r.ReadByte()
	b := newBitmap(w, h)
	row := make([]byte, (w+7)/8)
	for y := range h {
		if _, err := io.ReadFull(r, row); err != nil {
			t.Fatal(err)
		}
		for x := range w {
			b.Pix[y*w+x] = row[x/8] >> (7 - x%8) & 1
		}
	}
	return b
}

func writePBM(t *testing.T, path string, b *Bitmap) {
	t.Helper()
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "P4\n%d %d\n", b.Width, b.Height)
	row := make([]byte, (b.Width+7)/8)
	for y := range b.Height {
		clear(row)
		for x := range b.Width {
			if b.Pix[y*b.Width+x] == 1 {
				row[x/8] |= 0x80 >> (x % 8)
			}
		}
		buf.Write(row)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ddjvuMask renders page (from 1) of path's mask with DjVuLibre at full size.
func ddjvuMask(t *testing.T, path string, page, w, h int) *Bitmap {
	t.Helper()
	out := filepath.Join(t.TempDir(), "mask.pbm")
	cmd := exec.Command("ddjvu", "-format=pbm", "-mode=mask", fmt.Sprintf("-page=%d", page),
		fmt.Sprintf("-size=%dx%d", w, h), path, out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ddjvu: %v: %s", err, msg)
	}
	return readPBM(t, out)
}

// pageMask decodes page i's JB2 mask, nil for a page without one.
func pageMask(d *Document, i int) (*Bitmap, *Page, error) {
	p, err := d.Page(i)
	if err != nil {
		return nil, nil, err
	}
	sjbz := p.Chunk("Sjbz")
	if sjbz == nil {
		return nil, p, nil
	}
	var dict []*Bitmap
	if djbz := p.Chunk("Djbz"); djbz != nil {
		if dict, err = DecodeJB2Dict(djbz.Data, nil); err != nil {
			return nil, p, err
		}
	}
	m, err := DecodeJB2(sjbz.Data, dict)
	return m, p, err
}

func diffPixels(a, b *Bitmap) int {
	if a.Width != b.Width || a.Height != b.Height {
		return -1
	}
	n := 0
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			n++
		}
	}
	return n
}

// Masks decode as DjVuLibre renders them: every page of DJVU_TEST_FILE, the
// first, middle and last pages of each book of DJVU_CORPUS.
func TestMasksMatchDjVuLibre(t *testing.T) {
	if _, err := exec.LookPath("ddjvu"); err != nil {
		t.Skip("DjVuLibre's ddjvu is not installed")
	}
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
				m, p, err := pageMask(d, i)
				if err != nil {
					t.Fatalf("page %d: %v", i+1, err)
				}
				if m == nil {
					continue
				}
				if diff := diffPixels(m, ddjvuMask(t, path, i+1, p.Info.Width, p.Info.Height)); diff != 0 {
					t.Errorf("page %d: %d pixels differ", i+1, diff)
				}
			}
		})
	}
}

// Pages encoded afresh by DjVuLibre's cjb2 decode exactly: an encoder other
// than the ones that made the corpus.
func TestCJB2RoundTrip(t *testing.T) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	for _, tool := range []string{"ddjvu", "cjb2"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("DjVuLibre's %s is not installed", tool)
		}
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []int{1, d.PageCount() / 2, d.PageCount() - 1} {
		p, err := d.Page(page)
		if err != nil {
			t.Fatal(err)
		}
		if p.Chunk("Sjbz") == nil {
			continue
		}
		dir := t.TempDir()
		in, enc := filepath.Join(dir, "in.pbm"), filepath.Join(dir, "out.djvu")
		mask := ddjvuMask(t, path, page+1, p.Info.Width, p.Info.Height)
		writePBM(t, in, mask)
		if msg, err := exec.Command("cjb2", in, enc).CombinedOutput(); err != nil {
			t.Fatalf("cjb2: %v: %s", err, msg)
		}
		e, err := Open(enc)
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := pageMask(e, 0)
		if err != nil {
			t.Fatalf("page %d: %v", page+1, err)
		}
		if diff := diffPixels(m, mask); diff != 0 {
			t.Errorf("page %d re-encoded: %d pixels differ", page+1, diff)
		}
	}
}

// Corrupt data returns an error or a wrong image, in bounded time and
// memory; it never panics.
func TestJB2CorruptData(t *testing.T) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	sjbz := p.Chunk("Sjbz")
	if sjbz == nil {
		t.Skip("page 2 has no mask")
	}
	rng := rand.New(rand.NewPCG(5, 6))
	for range 200 {
		bad := bytes.Clone(sjbz.Data)
		for range 1 + rng.IntN(4) {
			bad[rng.IntN(len(bad))] ^= byte(1 + rng.IntN(255))
		}
		bad = bad[:rng.IntN(len(bad)+1)]
		DecodeJB2(bad, nil)
		DecodeJB2Dict(bad, nil)
	}
	for range 100 {
		junk := make([]byte, rng.IntN(64))
		for i := range junk {
			junk[i] = byte(rng.IntN(256))
		}
		DecodeJB2(junk, nil)
	}
}
