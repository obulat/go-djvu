package godjvu

import (
	"errors"
	"strconv"
	"strings"
)

// Expr is an expression of annotations' parenthesized notation (spec
// 8.3.4): a list, a string, or a symbol or number, which keeps its text.
type Expr struct {
	List   []Expr
	IsList bool
	// Text is a string's or a symbol's text.
	Text     string
	IsString bool
}

// Symbol returns e's text if it is a symbol, "" otherwise.
func (e Expr) Symbol() string {
	if e.IsList || e.IsString {
		return ""
	}
	return e.Text
}

// Head returns the symbol a list starts with, as "maparea" for
// (maparea ...), or "".
func (e Expr) Head() string {
	if !e.IsList || len(e.List) == 0 {
		return ""
	}
	return e.List[0].Symbol()
}

// Int returns e as an integer.
func (e Expr) Int() (int, bool) {
	if e.IsList || e.IsString {
		return 0, false
	}
	n, err := strconv.Atoi(e.Text)
	return n, err == nil
}

// String writes e in the notation.
func (e Expr) String() string {
	var b strings.Builder
	e.write(&b)
	return b.String()
}

func (e Expr) write(b *strings.Builder) {
	switch {
	case e.IsList:
		b.WriteByte('(')
		for i, x := range e.List {
			if i > 0 {
				b.WriteByte(' ')
			}
			x.write(b)
		}
		b.WriteByte(')')
	case e.IsString:
		b.WriteString(quote(e.Text))
	default:
		b.WriteString(e.Text)
	}
}

// quote writes s as a string: UTF-8 as it is, with quotes and backslashes
// escaped, as DjVuLibre's tools read them.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Str returns a string expression.
func Str(s string) Expr { return Expr{Text: s, IsString: true} }

// Sym returns a symbol or number expression.
func Sym(s string) Expr { return Expr{Text: s} }

// List returns a list expression.
func List(items ...Expr) Expr { return Expr{List: items, IsList: true} }

// ParseExprs parses all the expressions of text. The spec names only \"
// as an escape in strings; DjVuLibre's tools also write C's, as \n and
// octal bytes, which are read too. Like a viewer, it skips what it cannot
// read at the end rather than failing for it, and reports that.
func ParseExprs(text string) (_ []Expr, err error) {
	defer caught(&err)
	p := &exprParser{s: text}
	var out []Expr
	for {
		p.space()
		if p.i >= len(p.s) {
			return out, nil
		}
		if p.s[p.i] == ')' {
			// A stray closing parenthesis, as some files have.
			p.i++
			continue
		}
		e, err := p.expr(0)
		if err != nil {
			return out, err
		}
		out = append(out, e)
	}
}

type exprParser struct {
	s string
	i int
}

// maxDepth bounds nesting, against corrupt or hostile annotations.
const maxDepth = 64

func (p *exprParser) space() {
	for p.i < len(p.s) {
		switch c := p.s[p.i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == 0:
			p.i++
		case c == ';':
			// A comment, to the end of the line.
			for p.i < len(p.s) && p.s[p.i] != '\n' {
				p.i++
			}
		default:
			return
		}
	}
}

func (p *exprParser) expr(depth int) (Expr, error) {
	if depth > maxDepth {
		return Expr{}, errors.New("godjvu: annotations nested too deep")
	}
	switch p.s[p.i] {
	case '(':
		p.i++
		l := Expr{IsList: true}
		for {
			p.space()
			if p.i >= len(p.s) {
				return Expr{}, errors.New("godjvu: annotation list not closed")
			}
			if p.s[p.i] == ')' {
				p.i++
				return l, nil
			}
			e, err := p.expr(depth + 1)
			if err != nil {
				return Expr{}, err
			}
			l.List = append(l.List, e)
		}
	case '"':
		return p.str()
	}
	j := p.i
	for p.i < len(p.s) && !strings.ContainsRune(" \t\n\r()\"", rune(p.s[p.i])) && p.s[p.i] != 0 {
		p.i++
	}
	return Expr{Text: p.s[j:p.i]}, nil
}

func (p *exprParser) str() (Expr, error) {
	p.i++
	var b []byte
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return Expr{Text: string(b), IsString: true}, nil
		case c == '\\' && p.i+1 < len(p.s):
			p.i++
			c = p.s[p.i]
			if c >= '0' && c <= '7' {
				v, n := 0, 0
				for n < 3 && p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '7' {
					v = v*8 + int(p.s[p.i]-'0')
					p.i++
					n++
				}
				b = append(b, byte(v))
				continue
			}
			if r, ok := map[byte]byte{'n': '\n', 't': '\t', 'r': '\r', 'b': '\b', 'f': '\f', 'v': '\v', 'a': '\a'}[c]; ok {
				c = r
			}
			b = append(b, c)
			p.i++
		default:
			b = append(b, c)
			p.i++
		}
	}
	return Expr{}, errors.New("godjvu: annotation string not closed")
}
