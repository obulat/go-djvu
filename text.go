package godjvu

import (
	"errors"
	"fmt"
	"image"
	"strings"
)

// separators are the characters text zones end with (spec 8.3.5).
const separators = " \n\r\t\v\x00\x1d\x1e\x1f"

// ZoneKind is what a zone of a page's text holds (spec 8.3.5).
type ZoneKind int

const (
	PageZone ZoneKind = 1 + iota
	ColumnZone
	RegionZone
	ParagraphZone
	LineZone
	WordZone
	CharacterZone
)

// Zone is a part of a page's text and where it is on the page.
type Zone struct {
	Kind ZoneKind
	// The bounding box in DjVu's coordinates: columns from the left, rows
	// from the bottom, the maximums excluded.
	XMin, YMin, XMax, YMax int
	// Text is the zone's part of the page's text: a word's letters, or a
	// line's words with the spaces between them.
	Text     string
	Children []*Zone

	// begin and end are where Text is in the page's text, in bytes.
	begin, end int
}

// Text is a page's hidden text: its characters and their layout.
type Text struct {
	Text string
	// Page is the zone of the whole page, nil when the chunk gives only
	// the characters.
	Page *Zone
}

// DecodeText decodes a TXTa chunk's data, or a TXTz chunk's once BZZ has
// decompressed it.
func DecodeText(data []byte) (_ *Text, err error) {
	defer caught(&err)
	if len(data) < 3 {
		return nil, errors.New("godjvu: text chunk too short")
	}
	n := int(data[0])<<16 | int(data[1])<<8 | int(data[2])
	data = data[3:]
	if n > len(data) {
		return nil, fmt.Errorf("godjvu: text of %d bytes in %d", n, len(data))
	}
	t := &Text{Text: string(data[:n])}
	data = data[n:]
	if len(data) == 0 {
		return t, nil
	}
	if data[0] != 1 {
		return nil, fmt.Errorf("godjvu: text version %d", data[0])
	}
	r := &zoneReader{data: data[1:], text: t.Text}
	if len(r.data) == 0 {
		return t, nil
	}
	page, err := r.zone(nil, nil, 0)
	if err != nil {
		return nil, err
	}
	t.Page = page
	return t, nil
}

type zoneReader struct {
	data  []byte
	text  string
	zones int
}

// maxZones bounds a page's zones, against corrupt counts.
const maxZones = 1 << 20

// zone reads a zone and its children. parent and prev are the zones its
// position is relative to; start is where its text begins.
func (r *zoneReader) zone(parent, prev *Zone, start int) (*Zone, error) {
	if len(r.data) < 17 {
		return nil, errors.New("godjvu: text zone truncated")
	}
	if r.zones++; r.zones > maxZones {
		return nil, errors.New("godjvu: too many text zones")
	}
	d := r.data
	r.data = r.data[17:]
	u16 := func(i int) int { return int(d[i])<<8 | int(d[i+1]) - 0x8000 }
	u24 := func(i int) int { return int(d[i])<<16 | int(d[i+1])<<8 | int(d[i+2]) }
	z := &Zone{Kind: ZoneKind(d[0])}
	if z.Kind < PageZone || z.Kind > CharacterZone {
		return nil, fmt.Errorf("godjvu: text zone of kind %d", d[0])
	}
	x, y, w, h := u16(1), u16(3), u16(5), u16(7)
	offset, length, children := u16(9), u24(11), u24(14)
	switch {
	case prev != nil && (z.Kind == ColumnZone || z.Kind == RegionZone || z.Kind == WordZone || z.Kind == CharacterZone):
		// From the previous zone's lower right to this one's lower left,
		// up. The spec leaves regions out of either list; they go here.
		z.XMin = prev.XMax + x
		z.YMin = prev.YMin + y
	case prev != nil:
		// From the previous zone's lower left to this one's upper left,
		// down.
		z.XMin = prev.XMin + x
		z.YMin = prev.YMin - y - h
	case parent != nil:
		// From the parent's upper left to this one's upper left, down.
		z.XMin = parent.XMin + x
		z.YMin = parent.YMax - y - h
	default:
		z.XMin, z.YMin = x, y
	}
	z.XMax, z.YMax = z.XMin+w, z.YMin+h

	start += offset
	if start < 0 || length < 0 || start+length > len(r.text) {
		return nil, fmt.Errorf("godjvu: text zone of bytes %d+%d in %d", start, length, len(r.text))
	}
	// A zone's text ends with the separators after it: a space after a
	// word, a newline after a line, and so on.
	z.Text = strings.TrimRight(r.text[start:start+length], separators)
	z.begin, z.end = start, start+length

	var last *Zone
	childStart := start
	for range children {
		c, err := r.zone(z, last, childStart)
		if err != nil {
			return nil, err
		}
		z.Children = append(z.Children, c)
		childStart = c.end
		last = c
	}
	return z, nil
}

// Text returns page i's hidden text, counted from 0; nil if it has none.
func (d *Document) Text(i int) (_ *Text, err error) {
	defer caught(&err)
	p, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	if c := p.Chunk("TXTz"); c != nil {
		data, err := DecodeBZZ(c.Data)
		if err != nil {
			return nil, fmt.Errorf("godjvu: page %d text: %w", i+1, err)
		}
		return DecodeText(data)
	}
	if c := p.Chunk("TXTa"); c != nil {
		return DecodeText(c.Data)
	}
	return nil, nil
}

// Word is a word of a page's text, where the page shows it.
type Word struct {
	Text string
	// Box is in the page's pixels as shown, turned as its INFO chunk says:
	// rows from the top.
	Box image.Rectangle
	// Line numbers the page's lines in reading order: words with the same
	// Line are on one line.
	Line int
}

// Words returns page i's words in reading order, nil if it has no text.
// Where a page's text stops at lines, each line counts as a word.
func (d *Document) Words(i int) (_ []Word, err error) {
	defer caught(&err)
	t, err := d.Text(i)
	if err != nil || t == nil || t.Page == nil {
		return nil, err
	}
	p, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	w, h := p.Info.Width, p.Info.Height
	var words []Word
	line := -1
	var walk func(z *Zone, inLine bool)
	walk = func(z *Zone, inLine bool) {
		if z.Kind == LineZone {
			line++
			inLine = true
		}
		if z.Kind == WordZone || len(z.Children) == 0 {
			if !inLine {
				line++
			}
			// Separators turn up inside words too.
			text := strings.TrimSpace(strings.Map(func(r rune) rune {
				if r < ' ' {
					return -1
				}
				return r
			}, z.Text))
			if text != "" {
				// From DjVu's rows counted from the bottom to the stored
				// image's from the top, then turned.
				// OCR boxes can stick out past the page by a pixel.
				box := image.Rect(z.XMin, h-z.YMax, z.XMax, h-z.YMin).Intersect(image.Rect(0, 0, w, h))
				if box.Empty() {
					return
				}
				words = append(words, Word{Text: text, Box: turn(box, w, h, p.Info.Rotation), Line: line})
			}
			return
		}
		for _, c := range z.Children {
			walk(c, inLine)
		}
	}
	walk(t.Page, false)
	return words, nil
}

// turn moves r, on a w×h image, to where rotate puts it.
func turn(r image.Rectangle, w, h int, rot Rotation) image.Rectangle {
	switch rot {
	case Rotate90:
		return image.Rect(h-r.Max.Y, r.Min.X, h-r.Min.Y, r.Max.X)
	case Rotate180:
		return image.Rect(w-r.Max.X, h-r.Max.Y, w-r.Min.X, h-r.Min.Y)
	case Rotate270:
		return image.Rect(r.Min.Y, w-r.Max.X, r.Max.Y, w-r.Min.X)
	}
	return r
}
