package godjvu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Rotation is a page's orientation, clockwise.
type Rotation int

const (
	Rotate0 Rotation = iota
	Rotate90
	Rotate180
	Rotate270
)

// Info is a page's INFO chunk (spec 8.3.11).
type Info struct {
	// Width and Height are the stored image's, before Rotation.
	Width, Height int
	DPI           int
	Gamma         float64
	Version       int
	Rotation      Rotation
}

// Size returns the page's size as shown, after its rotation.
func (i Info) Size() (w, h int) {
	if i.Rotation == Rotate90 || i.Rotation == Rotate270 {
		return i.Height, i.Width
	}
	return i.Width, i.Height
}

func parseInfo(data []byte) (Info, error) {
	if len(data) < 5 {
		return Info{}, fmt.Errorf("godjvu: INFO chunk of %d bytes", len(data))
	}
	info := Info{
		Width:   int(binary.BigEndian.Uint16(data[0:2])),
		Height:  int(binary.BigEndian.Uint16(data[2:4])),
		Version: int(data[4]),
		DPI:     300,
		Gamma:   2.2,
	}
	if len(data) >= 8 {
		// Unlike the sizes, the resolution is least significant byte
		// first.
		if dpi := int(binary.LittleEndian.Uint16(data[6:8])); dpi > 0 {
			info.DPI = dpi
		}
	}
	if len(data) >= 9 && data[8] > 0 {
		info.Gamma = float64(data[8]) / 10
	}
	if len(data) >= 10 {
		// The flags' low 3 bits.
		switch data[9] & 7 {
		case 6:
			info.Rotation = Rotate270 // 90° counter-clockwise
		case 2:
			info.Rotation = Rotate180
		case 5:
			info.Rotation = Rotate90
		}
	}
	if info.Width == 0 || info.Height == 0 {
		return Info{}, fmt.Errorf("godjvu: page of %dx%d pixels", info.Width, info.Height)
	}
	return info, nil
}

// Component is a file of a multipage document (spec 8.3.2): a page, a file
// of data pages share, or thumbnails.
type Component struct {
	ID    string
	Name  string
	Title string
	Type  ComponentType
	// form is the component's FORM chunk, once loaded.
	form *Chunk
}

// ComponentType is what a component holds.
type ComponentType int

const (
	// Shared is a file other files include, as a JB2 dictionary.
	Shared ComponentType = iota
	PageComponent
	Thumbnails
	// SharedAnnotations is the file of annotations every page includes,
	// which holds the document's metadata. The spec lists types 0 to 2
	// only; djvused writes this one as 3.
	SharedAnnotations
)

// Page is a page of a document.
type Page struct {
	Info Info
	// Chunks are the page's own chunks and, in their place, those of the
	// files its INCL chunks include, in order.
	Chunks []*Chunk
}

// Chunk returns the page's first chunk with id, or nil.
func (p *Page) Chunk(id string) *Chunk {
	for _, c := range p.Chunks {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// Document is an open DjVu document: a single page, a bundled multipage
// file, or the index of an indirect one whose components are files next to
// it. Its methods are safe from any goroutine.
type Document struct {
	dir        string
	Components []*Component
	pages      []*Component
	// root is the file's FORM: the page itself, or the DJVM holding the
	// directory and the outline.
	root *Chunk

	// mu guards the components' lazily loaded forms and dicts, the shared
	// JB2 dictionaries decoded so far, by their Djbz chunk.
	mu    sync.Mutex
	dicts map[*Chunk][]*Bitmap
}

// Open reads the document at path.
func Open(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, filepath.Dir(path))
}

// Parse parses a document's data. dir is where an indirect document's
// components are; "" if it has none.
func Parse(data []byte, dir string) (_ *Document, err error) {
	defer caught(&err)
	root, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	d := &Document{dir: dir, root: root}
	switch root.Form {
	case "DJVU":
		c := &Component{ID: "", Type: PageComponent, form: root}
		d.Components = []*Component{c}
		d.pages = d.Components
		return d, nil
	case "DJVM":
		if err := d.parseDirectory(root, data); err != nil {
			return nil, err
		}
		return d, nil
	}
	return nil, fmt.Errorf("godjvu: unknown document form %q", root.Form)
}

// parseDirectory reads a multipage document's DIRM chunk (spec 8.3.2).
func (d *Document) parseDirectory(root *Chunk, data []byte) error {
	dirm := root.Child("DIRM")
	if dirm == nil {
		return errors.New("godjvu: multipage document without a DIRM chunk")
	}
	raw := dirm.Data
	if len(raw) < 3 {
		return errors.New("godjvu: truncated DIRM chunk")
	}
	bundled := raw[0]&0x80 != 0
	n := int(binary.BigEndian.Uint16(raw[1:3]))
	raw = raw[3:]
	var offsets []int
	if bundled {
		if len(raw) < 4*n {
			return errors.New("godjvu: truncated DIRM offsets")
		}
		for i := range n {
			offsets = append(offsets, int(binary.BigEndian.Uint32(raw[4*i:])))
		}
		raw = raw[4*n:]
	}
	dir, err := DecodeBZZ(raw)
	if err != nil {
		return fmt.Errorf("godjvu: DIRM: %w", err)
	}
	// Sizes (3 bytes each), flags (1 byte each), then the strings.
	if len(dir) < 4*n {
		return errors.New("godjvu: truncated DIRM directory")
	}
	flags := dir[3*n : 4*n]
	strs := dir[4*n:]
	next := func() (string, error) {
		i := bytes.IndexByte(strs, 0)
		if i < 0 {
			return "", errors.New("godjvu: unterminated DIRM string")
		}
		s := string(strs[:i])
		strs = strs[i+1:]
		return s, nil
	}
	for i := range n {
		c := &Component{Type: ComponentType(flags[i] & 0x3f)}
		if c.ID, err = next(); err != nil {
			return err
		}
		c.Name, c.Title = c.ID, c.ID
		if flags[i]&0x80 != 0 {
			if c.Name, err = next(); err != nil {
				return err
			}
		}
		if flags[i]&0x40 != 0 {
			if c.Title, err = next(); err != nil {
				return err
			}
		}
		if bundled {
			form, _, err := parseChunk(data, offsets[i])
			if err != nil {
				return fmt.Errorf("godjvu: component %q: %w", c.ID, err)
			}
			if form.ID != "FORM" {
				return fmt.Errorf("godjvu: component %q is a %q chunk", c.ID, form.ID)
			}
			c.form = form
		}
		d.Components = append(d.Components, c)
		if c.Type == PageComponent {
			d.pages = append(d.pages, c)
		}
	}
	return nil
}

// PageCount returns the number of pages.
func (d *Document) PageCount() int { return len(d.pages) }

// component returns a component by ID.
func (d *Document) component(id string) *Component {
	for _, c := range d.Components {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// load returns c's FORM chunk, reading an indirect component's file.
func (d *Document) load(c *Component) (*Chunk, error) {
	if c.form != nil {
		return c.form, nil
	}
	if d.dir == "" {
		return nil, fmt.Errorf("godjvu: component %q is in another file", c.ID)
	}
	data, err := os.ReadFile(filepath.Join(d.dir, filepath.Base(c.Name)))
	if err != nil {
		return nil, err
	}
	form, err := parseFile(data)
	if err != nil {
		return nil, fmt.Errorf("godjvu: component %q: %w", c.ID, err)
	}
	c.form = form
	return form, nil
}

// Page returns page i, counted from 0.
func (d *Document) Page(i int) (_ *Page, err error) {
	defer caught(&err)
	if i < 0 || i >= len(d.pages) {
		return nil, fmt.Errorf("godjvu: page %d out of range [0, %d)", i, len(d.pages))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	form, err := d.load(d.pages[i])
	if err != nil {
		return nil, err
	}
	if form.Form != "DJVU" {
		return nil, fmt.Errorf("godjvu: page %d is a FORM:%s", i+1, form.Form)
	}
	p := &Page{}
	if err := d.collect(p, form, map[string]bool{}); err != nil {
		return nil, err
	}
	info := p.Chunk("INFO")
	if info == nil {
		return nil, fmt.Errorf("godjvu: page %d has no INFO chunk", i+1)
	}
	if p.Info, err = parseInfo(info.Data); err != nil {
		return nil, fmt.Errorf("godjvu: page %d: %w", i+1, err)
	}
	return p, nil
}

// collect appends form's chunks to p, following INCL chunks (spec 8.3.12).
func (d *Document) collect(p *Page, form *Chunk, seen map[string]bool) error {
	for _, c := range form.Children {
		if c.ID != "INCL" {
			p.Chunks = append(p.Chunks, c)
			continue
		}
		id := string(bytes.TrimRight(c.Data, "\x00\n "))
		if seen[id] {
			continue
		}
		seen[id] = true
		inc := d.component(id)
		if inc == nil {
			return fmt.Errorf("godjvu: included file %q is not in the directory", id)
		}
		incForm, err := d.load(inc)
		if err != nil {
			return err
		}
		if err := d.collect(p, incForm, seen); err != nil {
			return err
		}
	}
	return nil
}

// caught turns a panic, as corrupt data could cause past the decoders'
// checks, into the error of the exported function deferring it: a bad
// book fails a page rather than the program.
func caught(err *error) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("godjvu: corrupt data: %v", p)
	}
}
