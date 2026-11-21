package godjvu

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// sexpParser parses djvused's print-txt output.
type sexpParser struct {
	s string
	i int
}

func (p *sexpParser) space() {
	for p.i < len(p.s) && strings.ContainsRune(" \t\n\r", rune(p.s[p.i])) {
		p.i++
	}
}

func (p *sexpParser) zone() (*Zone, error) {
	p.space()
	if p.i >= len(p.s) || p.s[p.i] != '(' {
		return nil, fmt.Errorf("expected ( at %d", p.i)
	}
	p.i++
	end := strings.IndexByte(p.s[p.i:], ' ')
	kinds := map[string]ZoneKind{"page": PageZone, "column": ColumnZone, "region": RegionZone, "para": ParagraphZone, "line": LineZone, "word": WordZone, "char": CharacterZone}
	z := &Zone{Kind: kinds[p.s[p.i:p.i+end]]}
	p.i += end
	for _, f := range []*int{&z.XMin, &z.YMin, &z.XMax, &z.YMax} {
		p.space()
		j := p.i
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '-' {
			p.i++
		}
		v, err := strconv.Atoi(p.s[j:p.i])
		if err != nil {
			return nil, err
		}
		*f = v
	}
	for {
		p.space()
		switch p.s[p.i] {
		case ')':
			p.i++
			return z, nil
		case '"':
			p.i++
			var b []byte
			for p.s[p.i] != '"' {
				if p.s[p.i] == '\\' {
					p.i++
					c := p.s[p.i]
					switch {
					case c >= '0' && c <= '7':
						v, _ := strconv.ParseUint(p.s[p.i:p.i+3], 8, 8)
						b = append(b, byte(v))
						p.i += 3
						continue
					case c == 'n':
						c = '\n'
					case c == 't':
						c = '\t'
					}
					b = append(b, c)
					p.i++
					continue
				}
				b = append(b, p.s[p.i])
				p.i++
			}
			p.i++
			z.Text = string(b)
		default:
			c, err := p.zone()
			if err != nil {
				return nil, err
			}
			z.Children = append(z.Children, c)
		}
	}
}

// sameZones compares the zones' kinds, boxes and, for those without
// children, text.
func sameZones(got, want *Zone, where string) error {
	if got.Kind != want.Kind || got.XMin != want.XMin || got.YMin != want.YMin || got.XMax != want.XMax || got.YMax != want.YMax {
		return fmt.Errorf("%s: zone %d %d %d %d %d, djvused %d %d %d %d %d", where, got.Kind, got.XMin, got.YMin, got.XMax, got.YMax, want.Kind, want.XMin, want.YMin, want.XMax, want.YMax)
	}
	// djvused keeps the separators that end some words' text; Text drops
	// them.
	if len(want.Children) == 0 && got.Text != strings.TrimRight(want.Text, separators) {
		return fmt.Errorf("%s: text %q, djvused %q", where, got.Text, want.Text)
	}
	if len(got.Children) != len(want.Children) {
		return fmt.Errorf("%s: %d children, djvused %d", where, len(got.Children), len(want.Children))
	}
	for i := range got.Children {
		if err := sameZones(got.Children[i], want.Children[i], fmt.Sprintf("%s/%d", where, i)); err != nil {
			return err
		}
	}
	return nil
}

// Text layers decode to the zones djvused prints: every page of each book
// that has one.
func TestTextMatchesDjVuLibre(t *testing.T) {
	needDjVuLibre(t, "djvused")
	for _, path := range corpus(t) {
		d, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(path), func(t *testing.T) {
			pages, err := djvusedText(path, d.PageCount())
			if err != nil {
				t.Fatal(err)
			}
			if pages == nil {
				t.Skip("no text")
			}
			for i, want := range pages {
				got, err := d.Text(i)
				if err != nil {
					t.Fatalf("page %d: %v", i+1, err)
				}
				if want == nil {
					if got != nil && got.Page != nil {
						t.Errorf("page %d: text where djvused has none", i+1)
					}
					continue
				}
				if got == nil || got.Page == nil {
					t.Errorf("page %d: no text", i+1)
					continue
				}
				if err := sameZones(got.Page, want, fmt.Sprintf("page %d", i+1)); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// djvusedText returns each page's zones as djvused prints them, nil for a
// page without text, and nil if no page has any.
func djvusedText(path string, n int) ([]*Zone, error) {
	pages := make([]*Zone, n)
	any := false
	for i := range n {
		out, err := exec.Command("djvused", path, "-e", fmt.Sprintf("select %d; print-txt", i+1)).Output()
		if err != nil {
			return nil, err
		}
		s := strings.TrimSpace(string(out))
		if s == "" {
			continue
		}
		p := &sexpParser{s: s}
		z, err := p.zone()
		if err != nil {
			return nil, fmt.Errorf("page %d: %v", i+1, err)
		}
		// A page without text prints as an empty page zone.
		if z.XMax == 0 && z.YMax == 0 && len(z.Children) == 0 {
			continue
		}
		pages[i] = z
		any = true
	}
	if !any {
		return nil, nil
	}
	return pages, nil
}

// Words come in reading order with their lines, and turn with the page:
// each word's box covers the same pixels of the page as rotate shows them.
func TestWordsTurnWithThePage(t *testing.T) {
	const w, h = 7, 5
	r := image.Rect(1, 0, 3, 2)
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			src.Pix[src.PixOffset(x, y)] = 255
		}
	}
	for _, rot := range []Rotation{Rotate0, Rotate90, Rotate180, Rotate270} {
		img := rotate(src, rot)
		box := turn(r, w, h, rot)
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if in := image.Pt(x, y).In(box); in != (img.Pix[img.PixOffset(x, y)] == 255) {
					t.Fatalf("rotation %d: pixel %d,%d marked %v, in the box %v", rot, x, y, !in, in)
				}
			}
		}
	}
}

func TestWords(t *testing.T) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range d.PageCount() {
		words, err := d.Words(i)
		if err != nil {
			t.Fatalf("page %d: %v", i+1, err)
		}
		info, _ := d.PageInfo(i)
		page := image.Rect(0, 0, info.Width, info.Height)
		line := -1
		for _, w := range words {
			if w.Text == "" || strings.ContainsAny(w.Text, separators) {
				t.Errorf("page %d: word %q", i+1, w.Text)
			}
			if !w.Box.In(page) || w.Box.Empty() {
				t.Errorf("page %d: %q at %v on a page of %v", i+1, w.Text, w.Box, page)
			}
			if w.Line < line {
				t.Errorf("page %d: %q on line %d after line %d", i+1, w.Text, w.Line, line)
			}
			line = w.Line
		}
	}
}
