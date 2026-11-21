package godjvu

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The tests compare with DjVuLibre's tools as a black box, on the books of
// DJVU_CORPUS (a directory searched for .djvu files) or DJVU_TEST_FILE.

func corpus(t *testing.T) []string {
	t.Helper()
	for _, tool := range []string{"djvused", "djvudump", "bzz", "djvmcvt"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("DjVuLibre's %s is not installed", tool)
		}
	}
	var files []string
	if dir := os.Getenv("DJVU_CORPUS"); dir != "" {
		filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && strings.EqualFold(filepath.Ext(p), ".djvu") &&
				!strings.Contains(p, "/.caltrash/") {
				files = append(files, p)
			}
			return nil
		})
	}
	if f := os.Getenv("DJVU_TEST_FILE"); f != "" {
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Skip("set DJVU_CORPUS to a directory of .djvu files, or DJVU_TEST_FILE")
	}
	return files
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return string(out)
}

var (
	sizeRe = regexp.MustCompile(`width=(\d+) height=(\d+)`)
	infoRe = regexp.MustCompile(`\[P(\d+)\][^\n]*\n\s+INFO \[\d+\]\s+DjVu (\d+)x(\d+), v\d+, (\d+) dpi`)
)

// reference returns each page's shown size and resolution as DjVuLibre
// reports them.
func reference(t *testing.T, path string) (sizes [][2]int, dpis map[int]int) {
	n, err := strconv.Atoi(strings.TrimSpace(run(t, "djvused", path, "-e", "n")))
	if err != nil {
		t.Fatal(err)
	}
	var script strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&script, "select %d; size; ", i)
	}
	for _, m := range sizeRe.FindAllStringSubmatch(run(t, "djvused", path, "-e", script.String()), -1) {
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		sizes = append(sizes, [2]int{w, h})
	}
	if len(sizes) != n {
		t.Fatalf("djvused gave %d sizes for %d pages", len(sizes), n)
	}
	dpis = map[int]int{}
	for _, m := range infoRe.FindAllStringSubmatch(run(t, "djvudump", path), -1) {
		p, _ := strconv.Atoi(m[1])
		dpis[p-1], _ = strconv.Atoi(m[4])
	}
	return sizes, dpis
}

func checkDocument(t *testing.T, path string) {
	t.Helper()
	sizes, dpis := reference(t, path)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.PageCount() != len(sizes) {
		t.Fatalf("%d pages, DjVuLibre says %d", d.PageCount(), len(sizes))
	}
	for i := range d.PageCount() {
		p, err := d.Page(i)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := p.Info.Size(); w != sizes[i][0] || h != sizes[i][1] {
			t.Errorf("page %d is %dx%d, DjVuLibre says %dx%d", i+1, w, h, sizes[i][0], sizes[i][1])
		}
		if dpi, ok := dpis[i]; ok && p.Info.DPI != dpi {
			t.Errorf("page %d at %d dpi, DjVuLibre says %d", i+1, p.Info.DPI, dpi)
		}
	}
}

func TestDocumentsMatchDjVuLibre(t *testing.T) {
	for _, path := range corpus(t) {
		t.Run(filepath.Base(path), func(t *testing.T) { checkDocument(t, path) })
	}
}

// The other two kinds of document, made from the first book.
func TestIndirectAndSinglePage(t *testing.T) {
	book := corpus(t)[0]
	dir := t.TempDir()

	index := filepath.Join(dir, "indirect", "index.djvu")
	os.MkdirAll(filepath.Dir(index), 0o755)
	run(t, "djvmcvt", "-i", book, filepath.Dir(index), "index.djvu")
	t.Run("indirect", func(t *testing.T) { checkDocument(t, index) })

	single := filepath.Join(dir, "page.djvu")
	run(t, "djvused", book, "-e", "select 2; save-page-with "+single)
	t.Run("single page", func(t *testing.T) { checkDocument(t, single) })
}

// Every BZZ-compressed chunk decodes as DjVuLibre's bzz decodes it.
func TestChunksDecodeAsDjVuLibre(t *testing.T) {
	dir := t.TempDir()
	for _, path := range corpus(t) {
		t.Run(filepath.Base(path), func(t *testing.T) {
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			checked := 0
			for i := 0; i < d.PageCount() && checked < 40; i++ {
				p, err := d.Page(i)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range p.Chunks {
					switch c.ID {
					case "TXTz", "ANTz", "NAVM":
					default:
						continue
					}
					in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
					os.WriteFile(in, c.Data, 0o644)
					run(t, "bzz", "-d", in, out)
					want, _ := os.ReadFile(out)
					got, err := DecodeBZZ(c.Data)
					if err != nil {
						t.Fatalf("page %d %s: %v", i+1, c.ID, err)
					}
					if !bytes.Equal(got, want) {
						t.Fatalf("page %d %s: decoded %d bytes, bzz %d", i+1, c.ID, len(got), len(want))
					}
					checked++
				}
			}
			t.Logf("%d chunks", checked)
		})
	}
}
