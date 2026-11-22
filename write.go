package godjvu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Changes are edits to write with a document. A nil field keeps what the
// document has.
type Changes struct {
	// Outline replaces the table of contents; an empty one removes it.
	Outline *[]*Bookmark
	// Metadata replaces the document's metadata; an empty map removes it.
	Metadata *map[string]string
}

// ErrIndirect is returned for writing a document whose pages are files of
// their own.
var ErrIndirect = errors.New("godjvu: documents of separate files can't be written yet")

// sharedAnnoID is the ID djvused gives the file of shared annotations.
const sharedAnnoID = "shared_anno.iff"

// Write writes the document with changes to w. Its pages' chunks are
// written as they are, bytes for bytes.
func (d *Document) Write(w *bytes.Buffer, ch Changes) (err error) {
	defer caught(&err)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == nil {
		return errors.New("godjvu: nothing to write")
	}
	var comps []*Component
	var forms []*Chunk
	version := byte(1)
	switch {
	case d.root.Form == "DJVU":
		if ch.Outline == nil && ch.Metadata == nil {
			w.WriteString(magic)
			writeChunk(w, d.root)
			return nil
		}
		// A page alone has nowhere for an outline or the document's
		// metadata: as djvused does, it becomes a document of one page.
		comps = []*Component{{ID: "p0001.djvu", Type: PageComponent, form: d.root}}
		forms = []*Chunk{d.root}
	case !d.bundled():
		return ErrIndirect
	default:
		version = d.root.Child("DIRM").Data[0] & 0x7f
		comps = slices.Clone(d.Components)
		forms = make([]*Chunk, len(comps))
		for i, c := range comps {
			f, err := d.load(c)
			if err != nil {
				return err
			}
			forms[i] = f
		}
	}
	if ch.Metadata != nil {
		var err error
		comps, forms, err = withMetadata(comps, forms, *ch.Metadata)
		if err != nil {
			return err
		}
	}
	navm := d.root.Child("NAVM") // nil for a page alone
	if ch.Outline != nil {
		navm = nil
		if len(*ch.Outline) > 0 {
			data, err := encodeOutline(*ch.Outline)
			if err != nil {
				return err
			}
			navm = &Chunk{ID: "NAVM", Data: EncodeBZZ(data)}
		}
	}
	return writeBundle(w, version, comps, forms, navm)
}

// bundled reports whether a multipage document is one file.
func (d *Document) bundled() bool {
	dirm := d.root.Child("DIRM")
	return dirm != nil && len(dirm.Data) > 0 && dirm.Data[0]&0x80 != 0
}

// WriteFile writes the document with changes to path, through a temporary
// file renamed over it, so that path is whole whatever happens: the
// document may be the one in path.
func (d *Document) WriteFile(path string, ch Changes) error {
	var b bytes.Buffer
	if err := d.Write(&b, ch); err != nil {
		return err
	}
	// Check what is written reads back before it replaces anything.
	if _, err := Parse(b.Bytes(), ""); err != nil {
		return fmt.Errorf("godjvu: the document written does not read back: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		os.Chmod(tmp.Name(), fi.Mode().Perm())
	}
	return os.Rename(tmp.Name(), path)
}

// withMetadata returns comps and forms with the shared annotations holding
// meta: the existing file changed, or a new one every page includes.
func withMetadata(comps []*Component, forms []*Chunk, meta map[string]string) ([]*Component, []*Chunk, error) {
	shared := -1
	for i, c := range comps {
		if c.Type == SharedAnnotations {
			shared = i
			break
		}
	}
	if shared >= 0 {
		f, err := formWithMetadata(forms[shared], meta)
		if err != nil {
			return nil, nil, err
		}
		forms[shared] = f
		return comps, forms, nil
	}
	if len(meta) == 0 {
		return comps, forms, nil
	}
	f, err := formWithMetadata(&Chunk{ID: "FORM", Form: "DJVI"}, meta)
	if err != nil {
		return nil, nil, err
	}
	// A name of its own, as djvused's shared_anno_1.iff beside a
	// shared_anno.iff of another type.
	id := sharedAnnoID
	for n := 1; slices.ContainsFunc(comps, func(c *Component) bool { return c.ID == id }); n++ {
		id = fmt.Sprintf("shared_anno_%d.iff", n)
	}
	c := &Component{ID: id, Name: id, Title: id, Type: SharedAnnotations, form: f}
	// Every page includes it, after its INFO chunk, as djvused has it.
	incl := &Chunk{ID: "INCL", Data: []byte(id)}
	for i, c := range comps {
		if c.Type != PageComponent {
			continue
		}
		page := *forms[i]
		at := 0
		if len(page.Children) > 0 && page.Children[0].ID == "INFO" {
			at = 1
		}
		page.Children = slices.Insert(slices.Clone(page.Children), at, incl)
		forms[i] = &page
	}
	// Before the first page, so that pages include what comes before them.
	first := slices.IndexFunc(comps, func(c *Component) bool { return c.Type == PageComponent })
	first = max(first, 0)
	return slices.Insert(comps, first, c), slices.Insert(forms, first, f), nil
}

// formWithMetadata returns form with its annotations' metadata replaced by
// meta, the rest of them kept, as one ANTz chunk.
func formWithMetadata(form *Chunk, meta map[string]string) (*Chunk, error) {
	text, err := annotationText(form.Children)
	if err != nil {
		return nil, err
	}
	exprs, err := ParseExprs(text)
	if err != nil {
		return nil, fmt.Errorf("godjvu: annotations to rewrite: %w", err)
	}
	exprs = slices.DeleteFunc(exprs, func(e Expr) bool { return e.Head() == "metadata" })
	if len(meta) > 0 {
		m := List(Sym("metadata"))
		for _, k := range slices.Sorted(maps.Keys(meta)) {
			m.List = append(m.List, List(Sym(k), Str(meta[k])))
		}
		exprs = append(exprs, m)
	}
	out := *form
	var kids []*Chunk
	placed := false
	for _, c := range form.Children {
		if c.ID != "ANTa" && c.ID != "ANTz" {
			kids = append(kids, c)
			continue
		}
		if !placed && len(exprs) > 0 {
			kids = append(kids, antz(exprs))
		}
		placed = true
	}
	if !placed && len(exprs) > 0 {
		kids = append(kids, antz(exprs))
	}
	out.Children = kids
	return &out, nil
}

func antz(exprs []Expr) *Chunk {
	var b bytes.Buffer
	for _, e := range exprs {
		b.WriteString(e.String())
		b.WriteByte('\n')
	}
	return &Chunk{ID: "ANTz", Data: EncodeBZZ(b.Bytes())}
}

// encodeOutline lays out an outline as a NAVM chunk holds it, before BZZ
// (spec 8.3.3).
func encodeOutline(bs []*Bookmark) ([]byte, error) {
	var count int
	var body bytes.Buffer
	var write func([]*Bookmark) error
	write = func(bs []*Bookmark) error {
		for _, b := range bs {
			if len(b.Children) > 255 {
				return fmt.Errorf("godjvu: %q has %d entries under it; an outline takes 255", b.Title, len(b.Children))
			}
			count++
			body.WriteByte(byte(len(b.Children)))
			for _, s := range []string{b.Title, b.URL} {
				if len(s) >= 1<<24 {
					return errors.New("godjvu: outline text too long")
				}
				body.Write([]byte{byte(len(s) >> 16), byte(len(s) >> 8), byte(len(s))})
				body.WriteString(s)
			}
			if err := write(b.Children); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write(bs); err != nil {
		return nil, err
	}
	if count > 0xffff {
		return nil, fmt.Errorf("godjvu: %d outline entries; it takes 65535", count)
	}
	return append([]byte{byte(count >> 8), byte(count)}, body.Bytes()...), nil
}

// writeBundle writes a bundled multipage document: its directory, its
// outline, then its components, at the offsets the directory gives.
func writeBundle(w *bytes.Buffer, version byte, comps []*Component, forms []*Chunk, navm *Chunk) error {
	n := len(comps)
	if n > 0xffff {
		return fmt.Errorf("godjvu: %d files in a document", n)
	}
	// The directory's compressed part depends on the sizes only.
	sizes := make([]int, n)
	for i, f := range forms {
		sizes[i] = chunkSize(f)
		if sizes[i] >= 1<<24 {
			return fmt.Errorf("godjvu: file %q of %d bytes; the directory takes 16 MiB", comps[i].ID, sizes[i])
		}
	}
	var dir bytes.Buffer
	for _, s := range sizes {
		dir.Write([]byte{byte(s >> 16), byte(s >> 8), byte(s)})
	}
	for _, c := range comps {
		flag := byte(c.Type) & 0x3f
		if c.Name != "" && c.Name != c.ID {
			flag |= 0x80
		}
		if c.Title != "" && c.Title != c.ID {
			flag |= 0x40
		}
		dir.WriteByte(flag)
	}
	for _, c := range comps {
		dir.WriteString(c.ID)
		dir.WriteByte(0)
		if c.Name != "" && c.Name != c.ID {
			dir.WriteString(c.Name)
			dir.WriteByte(0)
		}
		if c.Title != "" && c.Title != c.ID {
			dir.WriteString(c.Title)
			dir.WriteByte(0)
		}
	}
	packed := EncodeBZZ(dir.Bytes())
	dirmLen := 3 + 4*n + len(packed)

	// Offsets: the magic, the FORM's header and type, the directory, the
	// outline, each padded to an even length.
	off := 4 + 12 + 8 + even(dirmLen)
	if navm != nil {
		off += 8 + even(len(navm.Data))
	}
	dirm := make([]byte, 0, dirmLen)
	dirm = append(dirm, version|0x80, byte(n>>8), byte(n))
	for _, s := range sizes {
		dirm = binary.BigEndian.AppendUint32(dirm, uint32(off))
		off += even(s)
	}
	dirm = append(dirm, packed...)

	kids := []*Chunk{{ID: "DIRM", Data: dirm}}
	if navm != nil {
		kids = append(kids, navm)
	}
	kids = append(kids, forms...)
	w.WriteString(magic)
	writeChunk(w, &Chunk{ID: "FORM", Form: "DJVM", Children: kids})
	return nil
}

func even(n int) int { return n + n%2 }

// chunkSize is a chunk's length with its header, without the padding
// after it.
func chunkSize(c *Chunk) int {
	if c.ID != "FORM" {
		return 8 + len(c.Data)
	}
	n := 8 + 4
	for _, k := range c.Children {
		n = even(n) + chunkSize(k)
	}
	return n
}

// writeChunk writes c, without the padding after it: its FORM pads
// between children, and the file's end needs none.
func writeChunk(w *bytes.Buffer, c *Chunk) {
	w.WriteString(c.ID)
	binary.Write(w, binary.BigEndian, uint32(chunkSize(c)-8))
	if c.ID != "FORM" {
		w.Write(c.Data)
		return
	}
	w.WriteString(c.Form)
	for i, k := range c.Children {
		if i > 0 && chunkSize(c.Children[i-1])%2 == 1 {
			w.WriteByte(0)
		}
		writeChunk(w, k)
	}
}
