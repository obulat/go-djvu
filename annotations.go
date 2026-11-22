package godjvu

import (
	"fmt"
	"image"
	"strings"
)

// Annotations are a page's ANTa and ANTz chunks, its own and those of the
// files it includes, read as one (spec 8.3.4).
type Annotations struct {
	// Exprs are all the expressions, in order, as read.
	Exprs []Expr
	Links []Link
	// Metadata holds the (metadata (key "value") ...) lists, as
	// DjVuLibre's djvused writes them; the spec names none.
	Metadata map[string]string
}

// Link is an area of a page that leads somewhere: a maparea with a URL
// (spec 8.3.4.2).
type Link struct {
	// URL is a web address, or "#12", "#+1" or "#name" for a page of the
	// document; Document.PageOf resolves those. Target is the frame it
	// opens in, as "_blank", if given.
	URL, Target string
	// Comment is shown as the pointer rests on the area.
	Comment string
	// Shape is "rect", "oval", "poly", "line" or "text".
	Shape string
	// Box bounds the area in the page's pixels as shown, rows from the
	// top. Points are a poly's or a line's, likewise.
	Box    image.Rectangle
	Points []image.Point
}

// Contains reports whether p, in the page's pixels, is in the link's area.
func (l Link) Contains(p image.Point) bool {
	if !p.In(l.Box) {
		return false
	}
	switch l.Shape {
	case "oval":
		cx, cy := float64(l.Box.Min.X+l.Box.Max.X)/2, float64(l.Box.Min.Y+l.Box.Max.Y)/2
		rx, ry := float64(l.Box.Dx())/2, float64(l.Box.Dy())/2
		dx, dy := (float64(p.X)-cx)/rx, (float64(p.Y)-cy)/ry
		return dx*dx+dy*dy <= 1
	case "poly":
		// Even-odd crossings of a ray to the right.
		in := false
		for i, a := range l.Points {
			b := l.Points[(i+1)%len(l.Points)]
			if (a.Y > p.Y) != (b.Y > p.Y) &&
				float64(p.X) < float64(b.X-a.X)*float64(p.Y-a.Y)/float64(b.Y-a.Y)+float64(a.X) {
				in = !in
			}
		}
		return in
	}
	return true
}

// annotationText returns the text of the ANTa and ANTz chunks among
// chunks, in order.
func annotationText(chunks []*Chunk) (string, error) {
	var b strings.Builder
	for _, c := range chunks {
		switch c.ID {
		case "ANTa":
			b.Write(c.Data)
		case "ANTz":
			data, err := DecodeBZZ(c.Data)
			if err != nil {
				return "", fmt.Errorf("godjvu: annotations: %w", err)
			}
			b.Write(data)
		default:
			continue
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// Annotations returns page i's annotations, counted from 0. Expressions
// it cannot read are left out, as viewers do.
func (d *Document) Annotations(i int) (_ *Annotations, err error) {
	defer caught(&err)
	p, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	text, err := annotationText(p.Chunks)
	if err != nil {
		return nil, err
	}
	exprs, _ := ParseExprs(text)
	w, h := p.Info.Size()
	return readAnnotations(exprs, w, h), nil
}

func readAnnotations(exprs []Expr, w, h int) *Annotations {
	a := &Annotations{Exprs: exprs, Metadata: metadataOf(exprs)}
	for _, e := range exprs {
		if l, ok := linkOf(e, w, h); ok {
			a.Links = append(a.Links, l)
		}
	}
	return a
}

// metadataOf collects the keys and values of exprs' metadata lists.
func metadataOf(exprs []Expr) map[string]string {
	var m map[string]string
	for _, e := range exprs {
		if e.Head() != "metadata" {
			continue
		}
		if m == nil {
			m = map[string]string{}
		}
		for _, kv := range e.List[1:] {
			if k := kv.Head(); k != "" && len(kv.List) >= 2 {
				m[k] = kv.List[1].Text
			}
		}
	}
	return m
}

// linkOf reads a maparea with a URL, on a w×h page as shown. Coordinates
// count from the page's bottom left (spec 8.3.4.2.3).
func linkOf(e Expr, w, h int) (Link, bool) {
	if e.Head() != "maparea" || len(e.List) < 4 {
		return Link{}, false
	}
	var l Link
	switch u := e.List[1]; {
	case u.IsString:
		l.URL = u.Text
	case u.Head() == "url" && len(u.List) >= 2:
		l.URL = u.List[1].Text
		if len(u.List) >= 3 {
			l.Target = u.List[2].Text
		}
	}
	if l.URL == "" {
		return Link{}, false
	}
	l.Comment = e.List[2].Text
	area := e.List[3]
	l.Shape = area.Head()
	var nums []int
	for _, x := range area.List[min(1, len(area.List)):] {
		n, ok := x.Int()
		if !ok {
			return Link{}, false
		}
		nums = append(nums, n)
	}
	flip := func(x, y int) image.Point { return image.Pt(x, h-y) }
	switch l.Shape {
	case "rect", "oval", "text":
		if len(nums) != 4 {
			return Link{}, false
		}
		x, y, rw, rh := nums[0], nums[1], nums[2], nums[3]
		l.Box = image.Rect(x, h-y-rh, x+rw, h-y)
	case "poly", "line":
		if len(nums) < 4 || len(nums)%2 != 0 {
			return Link{}, false
		}
		for i := 0; i < len(nums); i += 2 {
			p := flip(nums[i], nums[i+1])
			l.Points = append(l.Points, p)
			l.Box = l.Box.Union(image.Rectangle{Min: p, Max: p.Add(image.Pt(1, 1))})
		}
	default:
		return Link{}, false
	}
	l.Box = l.Box.Intersect(image.Rect(0, 0, w, h))
	return l, !l.Box.Empty()
}

// sharedAnnotations returns the file of annotations the pages share, which
// holds the document's metadata, or nil.
func (d *Document) sharedAnnotations() (*Component, error) {
	// Only the type djvused writes: it reads the metadata from no other,
	// as an included file of annotations some books carry from merging.
	for _, c := range d.Components {
		if c.Type != SharedAnnotations {
			continue
		}
		form, err := d.load(c)
		if err != nil {
			return nil, err
		}
		if form.Child("ANTz") != nil || form.Child("ANTa") != nil {
			return c, nil
		}
	}
	return nil, nil
}

// Metadata returns the document's metadata, as djvused's set-meta writes
// it: in the annotations the pages share, or a single page's own. Keys
// are such as "title", "author" and "year".
func (d *Document) Metadata() (_ map[string]string, err error) {
	defer caught(&err)
	d.mu.Lock()
	defer d.mu.Unlock()
	var chunks []*Chunk
	switch {
	case d.root != nil && d.root.Form == "DJVU":
		chunks = d.root.Children
	default:
		c, err := d.sharedAnnotations()
		if err != nil || c == nil {
			return nil, err
		}
		chunks = c.form.Children
	}
	text, err := annotationText(chunks)
	if err != nil {
		return nil, err
	}
	exprs, _ := ParseExprs(text)
	return metadataOf(exprs), nil
}
