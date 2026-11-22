package godjvu

import (
	"os"
	"strings"
	"testing"
)

// panicked reports whether err is a panic that caught turned into an
// error: a decoder's bug, which fuzzing is to find.
func panicked(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "godjvu: corrupt data:") {
		t.Fatal(err)
	}
}

// FuzzParse opens documents and reads all there is of their first pages.
func FuzzParse(f *testing.F) {
	f.Add(hugePage())
	if p := os.Getenv("DJVU_FUZZ_SEED"); p != "" {
		if data, err := os.ReadFile(p); err == nil && len(data) < 1<<20 {
			f.Add(data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := Parse(data, "")
		panicked(t, err)
		if err != nil {
			return
		}
		for i := range min(d.PageCount(), 2) {
			_, err = d.Render(i, 40, 40)
			panicked(t, err)
			_, err = d.Words(i)
			panicked(t, err)
			_, err = d.Annotations(i)
			panicked(t, err)
		}
		_, err = d.Outline()
		panicked(t, err)
		_, err = d.Metadata()
		panicked(t, err)
	})
}

func FuzzDecodeBZZ(f *testing.F) {
	f.Add(EncodeBZZ([]byte("(bookmarks (\"One\" \"#1\"))")))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := DecodeBZZ(data)
		panicked(t, err)
	})
}

func FuzzDecodeJB2(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, err := DecodeJB2Blits(data, nil)
		panicked(t, err)
		_, err = DecodeJB2Dict(data, nil)
		panicked(t, err)
	})
}

func FuzzIW44(f *testing.F) {
	f.Add([]byte{0, 74, 1, 2, 0, 64, 0, 64, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		var im IW44
		panicked(t, im.Decode(data))
	})
}
