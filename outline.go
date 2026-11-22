package godjvu

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Bookmark is an entry of a document's outline, its table of contents
// (spec 8.3.3).
type Bookmark struct {
	Title string
	// URL is where it leads: "#12" for page 12, "#name" for a page's file,
	// or a web address. Document.PageOf resolves it.
	URL      string
	Children []*Bookmark
}

// DecodeOutline decodes a NAVM chunk once BZZ has decompressed it.
func DecodeOutline(data []byte) (_ []*Bookmark, err error) {
	defer caught(&err)
	if len(data) < 2 {
		return nil, errors.New("godjvu: outline too short")
	}
	total := int(data[0])<<8 | int(data[1])
	r := &outlineReader{data: data[2:]}
	var top []*Bookmark
	for r.count < total {
		b, err := r.bookmark(0)
		if err != nil {
			return nil, err
		}
		top = append(top, b)
	}
	return top, nil
}

type outlineReader struct {
	data  []byte
	count int
}

func (r *outlineReader) bookmark(depth int) (*Bookmark, error) {
	if depth > maxDepth {
		return nil, errors.New("godjvu: outline nested too deep")
	}
	if len(r.data) < 1 {
		return nil, errors.New("godjvu: outline truncated")
	}
	children := int(r.data[0])
	r.data = r.data[1:]
	b := &Bookmark{}
	var err error
	if b.Title, err = r.text(); err != nil {
		return nil, err
	}
	if b.URL, err = r.text(); err != nil {
		return nil, err
	}
	r.count++
	for range children {
		c, err := r.bookmark(depth + 1)
		if err != nil {
			return nil, err
		}
		b.Children = append(b.Children, c)
	}
	return b, nil
}

func (r *outlineReader) text() (string, error) {
	if len(r.data) < 3 {
		return "", errors.New("godjvu: outline truncated")
	}
	n := int(r.data[0])<<16 | int(r.data[1])<<8 | int(r.data[2])
	if 3+n > len(r.data) {
		return "", fmt.Errorf("godjvu: outline text of %d bytes in %d", n, len(r.data)-3)
	}
	s := string(r.data[3 : 3+n])
	r.data = r.data[3+n:]
	return s, nil
}

// Outline returns the document's table of contents; nil if it has none.
func (d *Document) Outline() (_ []*Bookmark, err error) {
	defer caught(&err)
	if d.root == nil {
		return nil, nil
	}
	navm := d.root.Child("NAVM")
	if navm == nil {
		return nil, nil
	}
	data, err := DecodeBZZ(navm.Data)
	if err != nil {
		return nil, fmt.Errorf("godjvu: outline: %w", err)
	}
	return DecodeOutline(data)
}

// PageOf returns the page, counted from 0, that a link of the document
// leads to from page from: "#12" is page 12, "#+1" and "#-1" the next and
// the one before, and "#name" the page whose file has that ID, name or
// title. ok is false for a web address or a page there is not.
func (d *Document) PageOf(url string, from int) (page int, ok bool) {
	ref, found := strings.CutPrefix(url, "#")
	if !found || ref == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(ref); err == nil {
		if ref[0] == '+' || ref[0] == '-' {
			page = from + n
		} else {
			page = n - 1
		}
		return page, page >= 0 && page < d.PageCount()
	}
	for i, c := range d.pages {
		if c.ID == ref || c.Name == ref || c.Title == ref {
			return i, true
		}
	}
	return 0, false
}
