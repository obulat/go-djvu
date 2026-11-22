package godjvu

import (
	"encoding/binary"
	"testing"
)

// hugePage is a page whose INFO claims 65535x65535 pixels, and nothing
// else.
func hugePage() []byte {
	info := []byte{0xff, 0xff, 0xff, 0xff, 24, 0, 0x2c, 0x01, 22, 1}
	form := append([]byte("DJVUINFO"), 0, 0, 0, byte(len(info)))
	form = append(form, info...)
	out := append([]byte("AT&TFORM"), 0, 0, 0, 0)
	binary.BigEndian.PutUint32(out[8:], uint32(len(form)))
	return append(out, form...)
}

// A page claiming more pixels than MaxRenderPixels renders small, and
// refuses to render whole rather than ask for gigabytes.
func TestHugePage(t *testing.T) {
	d, err := Parse(hugePage(), "")
	if err != nil {
		t.Fatal(err)
	}
	if info, err := d.PageInfo(0); err != nil || info.Width != 65535 {
		t.Fatalf("info %+v, %v", info, err)
	}
	if _, err := d.Image(0); err == nil {
		t.Error("rendered a 65535x65535 page whole")
	}
	if _, err := d.Render(0, 65535, 65535); err == nil {
		t.Error("rendered 65535x65535 pixels")
	}
	img, err := d.Render(0, 200, 200)
	if err != nil || img.Bounds().Dx() != 200 {
		t.Fatalf("small render: %v", err)
	}
}
