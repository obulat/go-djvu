package godjvu

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// djvusedExprs runs a djvused command and parses what it prints.
func djvusedExprs(t *testing.T, path, cmd string) []Expr {
	t.Helper()
	out, err := exec.Command("djvused", path, "-e", cmd).Output()
	if err != nil {
		t.Fatalf("djvused %s: %v", cmd, err)
	}
	exprs, err := ParseExprs(string(out))
	if err != nil {
		t.Fatalf("djvused %s printed %q: %v", cmd, out, err)
	}
	return exprs
}

// bookmarksOf turns djvused's (bookmarks ("title" "url" children...) ...)
// into bookmarks.
func bookmarksOf(list []Expr) []*Bookmark {
	var out []*Bookmark
	for _, e := range list {
		if !e.IsList || len(e.List) < 2 {
			continue
		}
		out = append(out, &Bookmark{Title: e.List[0].Text, URL: e.List[1].Text, Children: bookmarksOf(e.List[2:])})
	}
	return out
}

// Outlines decode as djvused prints them.
func TestOutlineMatchesDjVuLibre(t *testing.T) {
	needDjVuLibre(t, "djvused")
	found := 0
	for _, path := range corpus(t) {
		d, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.Outline()
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(path), err)
		}
		var want []*Bookmark
		if exprs := djvusedExprs(t, path, "print-outline"); len(exprs) > 0 && exprs[0].Head() == "bookmarks" {
			want = bookmarksOf(exprs[0].List[1:])
		}
		if len(want) > 0 {
			found++
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: outline %v, djvused %v", filepath.Base(path), got, want)
		}
		for _, b := range got {
			if _, ok := d.PageOf(b.URL, 0); !ok && strings.HasPrefix(b.URL, "#") {
				t.Errorf("%s: %q leads to no page", filepath.Base(path), b.URL)
			}
		}
	}
	if found == 0 {
		t.Skip("no book has an outline")
	}
}

// Pages' own annotations read as djvused prints them.
func TestAnnotationsMatchDjVuLibre(t *testing.T) {
	needDjVuLibre(t, "djvused")
	for _, path := range corpus(t) {
		d, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for i := range d.PageCount() {
			form, err := d.load(d.pages[i])
			if err != nil {
				t.Fatal(err)
			}
			if form.Child("ANTz") == nil && form.Child("ANTa") == nil {
				continue
			}
			text, err := annotationText(form.Children)
			if err != nil {
				t.Fatalf("%s page %d: %v", filepath.Base(path), i+1, err)
			}
			got, err := ParseExprs(text)
			if err != nil {
				t.Errorf("%s page %d: %v", filepath.Base(path), i+1, err)
			}
			want := djvusedExprs(t, path, fmt.Sprintf("select %d; print-ant", i+1))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s page %d:\n got %v\nwant %v", filepath.Base(path), i+1, got, want)
			}
		}
	}
}

// Metadata reads as djvused's print-meta prints what its set-meta wrote.
func TestMetadataMatchesDjVuLibre(t *testing.T) {
	needDjVuLibre(t, "djvused")
	src := os.Getenv("DJVU_TEST_FILE")
	if src == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "book.djvu")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, data, 0o644)
	meta := filepath.Join(dir, "meta.txt")
	os.WriteFile(meta, []byte("title \"Маленькая книжка\"\nauthor \"А. \\\"Р\\\" Лурия\"\nyear \"1968\"\n"), 0o644)
	if out, err := exec.Command("djvused", path, "-e", "set-meta "+meta, "-s").CombinedOutput(); err != nil {
		t.Fatalf("djvused: %v: %s", err, out)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title": "Маленькая книжка", "author": `А. "Р" Лурия`, "year": "1968"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("metadata %q, want %q", got, want)
	}
	// Each page includes the shared annotations, so its own read them too.
	if a, err := d.Annotations(0); err != nil || !reflect.DeepEqual(a.Metadata, want) {
		t.Errorf("page 1's annotations: %v, %v", a.Metadata, err)
	}
}

func TestExprs(t *testing.T) {
	text := `(background #FFFFFF ) (maparea (url "http://x/" "_blank") "a \"b\" \320\226 ;c" (rect 10 20 30 40) (xor)) ; note
	) (metadata (title "T"))`
	exprs, err := ParseExprs(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(exprs) != 3 || exprs[1].List[2].Text != `a "b" Ж ;c` || exprs[0].List[1].Symbol() != "#FFFFFF" {
		t.Fatalf("parsed %v", exprs)
	}
	again, err := ParseExprs(fmt.Sprint(exprs[0], exprs[1], exprs[2]))
	if err != nil || !reflect.DeepEqual(again, exprs) {
		t.Fatalf("written and read again: %v, %v", again, err)
	}
	if _, err := ParseExprs(`(a (b "c`); err == nil {
		t.Error("read an unclosed list")
	}
	deep := strings.Repeat("(", 1000)
	if _, err := ParseExprs(deep); err == nil {
		t.Error("read lists nested a thousand deep")
	}
}

func TestLinks(t *testing.T) {
	exprs, _ := ParseExprs(`(maparea "#3" "" (rect 10 20 30 40) (none))
		(maparea "" "no link" (rect 0 0 5 5))
		(maparea "http://x/" "" (oval 0 0 100 50))
		(maparea "#+1" "" (poly 0 0 100 0 0 100))`)
	a := readAnnotations(exprs, 200, 100)
	if len(a.Links) != 3 {
		t.Fatalf("links %+v", a.Links)
	}
	if r := a.Links[0]; r.Box != image.Rect(10, 40, 40, 80) || !r.Contains(image.Pt(20, 50)) {
		t.Errorf("rect %+v", r)
	}
	oval := a.Links[1]
	if !oval.Contains(image.Pt(50, 75)) || oval.Contains(image.Pt(1, 51)) {
		t.Errorf("oval %+v", oval)
	}
	poly := a.Links[2]
	if !poly.Contains(image.Pt(10, 90)) || poly.Contains(image.Pt(90, 10)) {
		t.Errorf("poly %+v", poly)
	}
}

func TestPageOf(t *testing.T) {
	path := os.Getenv("DJVU_TEST_FILE")
	if path == "" {
		t.Skip("set DJVU_TEST_FILE")
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	n := d.PageCount()
	for url, want := range map[string]int{"#1": 0, "#3": 2, "#+1": 6, "#-2": 3, fmt.Sprintf("#%d", n+1): -1, "#0": -1, "http://x/": -1, "#": -1} {
		got, ok := d.PageOf(url, 5)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q from page 6: %d, want %d", url, got, want)
		}
	}
	if len(d.pages) > 1 {
		if got, ok := d.PageOf("#"+d.pages[1].ID, 0); !ok || got != 1 {
			t.Errorf("by ID %q: %d %v", d.pages[1].ID, got, ok)
		}
	}
}
