package godjvu

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// copyBook copies DJVU_TEST_FILE into a temporary folder.
func copyBook(t *testing.T) string {
	t.Helper()
	src := os.Getenv("DJVU_TEST_FILE")
	if src == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "book.djvu")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// samePages checks that every page of b has a's chunks.
func samePages(t *testing.T, a, b *Document) {
	t.Helper()
	if a.PageCount() != b.PageCount() {
		t.Fatalf("%d pages, then %d", a.PageCount(), b.PageCount())
	}
	for i := range a.PageCount() {
		pa, err1 := a.Page(i)
		pb, err2 := b.Page(i)
		if err1 != nil || err2 != nil {
			t.Fatalf("page %d: %v, %v", i+1, err1, err2)
		}
		var ka, kb []string
		for _, c := range pa.Chunks {
			if c.ID != "ANTz" && c.ID != "ANTa" {
				ka = append(ka, c.ID+string(c.Data))
			}
		}
		for _, c := range pb.Chunks {
			if c.ID != "ANTz" && c.ID != "ANTa" {
				kb = append(kb, c.ID+string(c.Data))
			}
		}
		if !reflect.DeepEqual(ka, kb) {
			t.Fatalf("page %d's chunks changed", i+1)
		}
	}
}

// A book written with a new outline and metadata keeps its pages, and
// DjVuLibre reads the outline and metadata back.
func TestWriteOutlineAndMetadata(t *testing.T) {
	needDjVuLibre(t, "djvused", "djvudump", "ddjvu")
	path := copyBook(t)
	orig, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	outline := []*Bookmark{
		{Title: "Обложка", URL: "#1"},
		{Title: "Глава «первая»", URL: "#6", Children: []*Bookmark{
			{Title: "Раздел \\ 1", URL: "#7"},
			{Title: "Site", URL: "http://example.com/"},
		}},
		{Title: "Конец", URL: fmt.Sprintf("#%d", orig.PageCount())},
	}
	meta := map[string]string{"title": "Маленькая книжка", "author": `А. "Р." Лурия`, "year": "1968"}
	out := filepath.Join(t.TempDir(), "out.djvu")
	if err := orig.WriteFile(out, Changes{Outline: &outline, Metadata: &meta}); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command("djvudump", out).CombinedOutput(); err != nil {
		t.Fatalf("djvudump: %v: %s", err, msg)
	}
	d, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	samePages(t, orig, d)
	if got, _ := d.Outline(); !reflect.DeepEqual(got, outline) {
		t.Errorf("outline read back %v", got)
	}
	exprs := djvusedExprs(t, out, "print-outline")
	if len(exprs) != 1 || !reflect.DeepEqual(bookmarksOf(exprs[0].List[1:]), outline) {
		t.Errorf("djvused reads the outline as %v", exprs)
	}
	if got, _ := d.Metadata(); !reflect.DeepEqual(got, meta) {
		t.Errorf("metadata read back %v", got)
	}
	if got := djvusedMeta(t, out); !reflect.DeepEqual(got, meta) {
		t.Errorf("djvused reads the metadata as %q", got)
	}
	// Pages still render, with their links and text.
	for _, i := range []int{0, d.PageCount() / 2} {
		img, err := d.Image(i)
		if err != nil {
			t.Fatal(err)
		}
		_, _, want := ddjvuPage(t, out, i)
		if n, _ := compareRGB(rgbOf(img), want); n != 0 {
			t.Errorf("page %d renders differently", i+1)
		}
	}

	// Again, changing and removing: the file it wrote reads and writes.
	meta2 := map[string]string{"title": "Другое"}
	none := []*Bookmark{}
	if err := d.WriteFile(out, Changes{Outline: &none, Metadata: &meta2}); err != nil {
		t.Fatal(err)
	}
	d2, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	samePages(t, orig, d2)
	if o, _ := d2.Outline(); o != nil {
		t.Errorf("outline left: %v", o)
	}
	if got, _ := d2.Metadata(); !reflect.DeepEqual(got, meta2) {
		t.Errorf("metadata %v", got)
	}
}

// A book whose shared_anno.iff is a plain included file, as merged books
// have, holds no metadata for djvused: writing some adds a file of shared
// annotations of its own, shared_anno_1.iff, as djvused does.
func TestWriteMetadataBesideIncludedAnnotations(t *testing.T) {
	needDjVuLibre(t, "djvused")
	path := copyBook(t)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]string{"Creator": "HP Scan"}
	if err := d.WriteFile(path, Changes{Metadata: &old}); err != nil {
		t.Fatal(err)
	}
	if d, err = Open(path); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.Components {
		if c.Type == SharedAnnotations {
			c.Type = Shared
		}
	}
	if err := d.WriteFile(path, Changes{}); err != nil {
		t.Fatal(err)
	}
	if d, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := djvusedMeta(t, path); len(got) != 0 {
		t.Fatalf("djvused reads %q from an included file", got)
	}
	if got, _ := d.Metadata(); len(got) != 0 {
		t.Fatalf("metadata %q from an included file", got)
	}

	meta := map[string]string{"title": "Маленькая книжка"}
	if err := d.WriteFile(path, Changes{Metadata: &meta}); err != nil {
		t.Fatal(err)
	}
	if d, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := djvusedMeta(t, path); !reflect.DeepEqual(got, meta) {
		t.Errorf("djvused reads %q", got)
	}
	var ids []string
	for _, c := range d.Components {
		if c.Type == SharedAnnotations || c.ID == "shared_anno.iff" {
			ids = append(ids, fmt.Sprintf("%s:%d", c.ID, c.Type))
		}
	}
	if want := []string{"shared_anno.iff:0", "shared_anno_1.iff:3"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("components %v, want %v", ids, want)
	}
}

// Rewriting a book unchanged keeps every byte of its pages.
func TestWriteUnchanged(t *testing.T) {
	for _, path := range corpus(t) {
		orig, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		err = orig.Write(&b, Changes{})
		if err == ErrIndirect {
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(path), err)
		}
		d, err := Parse(b.Bytes(), "")
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(path), err)
		}
		samePages(t, orig, d)
		o1, _ := orig.Outline()
		o2, _ := d.Outline()
		if !reflect.DeepEqual(o1, o2) {
			t.Errorf("%s: outline changed", filepath.Base(path))
		}
	}
}

// djvusedMeta returns the metadata djvused's print-meta prints: a key and a
// string to a line.
func djvusedMeta(t *testing.T, path string) map[string]string {
	t.Helper()
	m := map[string]string{}
	exprs := djvusedExprs(t, path, "print-meta")
	for i := 0; i+1 < len(exprs); i += 2 {
		m[exprs[i].Text] = exprs[i+1].Text
	}
	return m
}

// A page alone becomes a document of one page to hold metadata and an
// outline, as djvused makes it.
func TestWriteSinglePage(t *testing.T) {
	needDjVuLibre(t, "djvused", "c44")
	path := filepath.Join(t.TempDir(), "page.djvu")
	writePage(t, path, 20, 10, 1, layerChunks("BG44", whiteLayer(t, 20, 10))...)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	meta := map[string]string{"title": "Одна страница"}
	if err := d.WriteFile(path, Changes{Metadata: &meta}); err != nil {
		t.Fatal(err)
	}
	if got := djvusedMeta(t, path); !reflect.DeepEqual(got, meta) {
		t.Errorf("djvused reads %q", got)
	}
	d, _ = Open(path)
	if got, _ := d.Metadata(); !reflect.DeepEqual(got, meta) {
		t.Errorf("read back %q", got)
	}
	outline := []*Bookmark{{Title: "Страница", URL: "#1"}}
	if err := d.WriteFile(path, Changes{Outline: &outline}); err != nil {
		t.Fatal(err)
	}
	d, _ = Open(path)
	if got, _ := d.Outline(); !reflect.DeepEqual(got, outline) || d.PageCount() != 1 {
		t.Errorf("outline %v, %d pages", got, d.PageCount())
	}
	if got := djvusedMeta(t, path); !reflect.DeepEqual(got, meta) {
		t.Errorf("djvused reads %q after the outline", got)
	}
}
