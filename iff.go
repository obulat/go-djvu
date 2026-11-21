// Package godjvu decodes DjVu documents in pure Go, written from the DjVu v3
// specification (LizardTech, November 2005) without reference to DjVuLibre's
// source.
package godjvu

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// magic precedes the outermost chunk of a DjVu file (spec 8.1).
const magic = "AT&T"

// Chunk is an IFF85 chunk (spec 8.2.1). A FORM chunk has a Form type, such as
// "DJVU", and Children; any other chunk has Data.
type Chunk struct {
	ID       string
	Form     string
	Data     []byte
	Children []*Chunk
	// Offset is where the chunk's header starts in the data it was parsed
	// from.
	Offset int
}

// Child returns the first child chunk with id, or nil.
func (c *Chunk) Child(id string) *Chunk {
	for _, ch := range c.Children {
		if ch.ID == id {
			return ch
		}
	}
	return nil
}

var errTruncated = errors.New("godjvu: truncated chunk")

// parseFile parses a whole DjVu file: the magic, then one FORM chunk.
func parseFile(data []byte) (*Chunk, error) {
	if len(data) < 4 || string(data[:4]) != magic {
		return nil, errors.New("godjvu: not a DjVu file")
	}
	c, _, err := parseChunk(data, 4)
	if err != nil {
		return nil, err
	}
	if c.ID != "FORM" {
		return nil, fmt.Errorf("godjvu: file starts with %q, not FORM", c.ID)
	}
	return c, nil
}

// parseChunk parses the chunk starting at off in data and returns it with the
// offset just past it.
func parseChunk(data []byte, off int) (*Chunk, int, error) {
	if off+8 > len(data) {
		return nil, 0, errTruncated
	}
	id := string(data[off : off+4])
	size := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
	start, end := off+8, off+8+size
	if size < 0 || end > len(data) {
		return nil, 0, fmt.Errorf("godjvu: chunk %q at %d is %d bytes, past the end", id, off, size)
	}
	c := &Chunk{ID: id, Offset: off}
	if id != "FORM" {
		c.Data = data[start:end]
		return c, end, nil
	}
	if size < 4 {
		return nil, 0, errTruncated
	}
	c.Form = string(data[start : start+4])
	for pos := start + 4; pos < end; {
		// Chunks start on even offsets (spec 8.2.1).
		if pos%2 == 1 {
			pos++
			if pos >= end {
				break
			}
		}
		child, next, err := parseChunk(data, pos)
		if err != nil {
			return nil, 0, err
		}
		c.Children = append(c.Children, child)
		pos = next
	}
	return c, end, nil
}
