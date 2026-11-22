package godjvu

import (
	"errors"
	"fmt"
	"image/color"
)

// Palette is a page's FGbz chunk (spec 8.3.10): the colours of the mask's
// shapes.
type Palette struct {
	Colors []color.RGBA
	// Index holds each blit's colour, in the order the mask places them;
	// nil when the chunk gives none.
	Index []int
}

// DecodePalette decodes an FGbz chunk. The spec leaves the layout of the
// indices vague: the blit count is a plain 24-bit integer after the colours,
// and only the 16-bit indices that follow are BZZ-coded.
func DecodePalette(data []byte) (_ *Palette, err error) {
	defer caught(&err)
	if len(data) < 3 {
		return nil, errors.New("godjvu: FGbz chunk too short")
	}
	version := data[0]
	if version&0x7f != 0 {
		return nil, fmt.Errorf("godjvu: FGbz version %d", version&0x7f)
	}
	n := int(data[1])<<8 | int(data[2])
	data = data[3:]
	if len(data) < 3*n {
		return nil, fmt.Errorf("godjvu: FGbz chunk too short for %d colours", n)
	}
	p := &Palette{Colors: make([]color.RGBA, n)}
	for i := range p.Colors {
		b := data[3*i:]
		p.Colors[i] = color.RGBA{b[2], b[1], b[0], 0xff}
	}
	data = data[3*n:]
	if version&0x80 == 0 {
		return p, nil
	}
	if len(data) < 3 {
		return nil, errors.New("godjvu: FGbz chunk without its blit count")
	}
	count := int(data[0])<<16 | int(data[1])<<8 | int(data[2])
	raw, err := DecodeBZZ(data[3:])
	if err != nil {
		return nil, fmt.Errorf("godjvu: FGbz indices: %w", err)
	}
	if len(raw) < 2*count {
		return nil, fmt.Errorf("godjvu: FGbz has %d of %d indices", len(raw)/2, count)
	}
	p.Index = make([]int, count)
	for i := range p.Index {
		v := int(raw[2*i])<<8 | int(raw[2*i+1])
		if v >= n {
			return nil, fmt.Errorf("godjvu: FGbz index %d of %d colours", v, n)
		}
		p.Index[i] = v
	}
	return p, nil
}
