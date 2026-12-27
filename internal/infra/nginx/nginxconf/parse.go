// Package nginxconf reads nginx configuration text without changing it.
//
// The parser keeps the byte offset of every argument, so callers can replace
// one value and leave comments, indentation, and unknown directives exactly as
// the operator wrote them.
package nginxconf

import (
	"fmt"
	"sort"
	"strings"
)

// Arg is one directive argument.
type Arg struct {
	// Value is the argument with surrounding quotes and escapes removed.
	Value string
	// Start and End delimit the raw argument in the source, quotes included.
	Start, End int
	// Quoted reports whether the argument was written in quotes.
	Quoted bool
}

// Directive is a simple directive or a block.
type Directive struct {
	Name string
	Args []Arg
	// Block holds child directives; IsBlock separates `x {}` from `x;`.
	Block   []*Directive
	IsBlock bool
	Line    int
	// Start is the offset of the name; End is just past the closing ; or }.
	Start, End int
	// Origin names the included file the directive came from. It is empty for
	// directives written in the parsed source itself.
	Origin string
}

// ParseError points at the line that could not be parsed.
type ParseError struct {
	Line    int
	Message string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line, e.Message)
}

type token struct {
	kind       byte // 'w' word, ';', '{', '}', 0 end of input
	text       string
	start, end int
	line       int
	quoted     bool
}

type parser struct {
	src  string
	pos  int
	line int
}

// Parse returns the top-level directives of src.
func Parse(src string) ([]*Directive, error) {
	p := &parser{src: src, line: 1}
	return p.block(0)
}

func (p *parser) errorf(line int, format string, args ...any) error {
	return &ParseError{Line: line, Message: fmt.Sprintf(format, args...)}
}

func (p *parser) block(openLine int) ([]*Directive, error) {
	var out []*Directive
	for {
		tok, err := p.next()
		if err != nil {
			return nil, err
		}
		switch tok.kind {
		case 0:
			if openLine > 0 {
				return nil, p.errorf(openLine, `block opened here is never closed, expecting "}"`)
			}
			return out, nil
		case '}':
			if openLine == 0 {
				return nil, p.errorf(tok.line, `unexpected "}"`)
			}
			return out, nil
		case ';', '{':
			return nil, p.errorf(tok.line, "unexpected %q", string(tok.kind))
		}

		d := &Directive{Name: tok.text, Line: tok.line, Start: tok.start}
	args:
		for {
			arg, err := p.next()
			if err != nil {
				return nil, err
			}
			switch arg.kind {
			case 'w':
				d.Args = append(d.Args, Arg{Value: arg.text, Start: arg.start, End: arg.end, Quoted: arg.quoted})
			case ';':
				d.End = arg.end
				break args
			case '{':
				d.IsBlock = true
				if strings.HasSuffix(d.Name, "_by_lua_block") {
					if err := p.skipRawBlock(arg.line); err != nil {
						return nil, err
					}
				} else if d.Block, err = p.block(arg.line); err != nil {
					return nil, err
				}
				d.End = p.pos
				break args
			case '}':
				return nil, p.errorf(d.Line, `directive %q is not terminated by ";"`, d.Name)
			default:
				return nil, p.errorf(d.Line, `unexpected end of file, directive %q is not terminated by ";"`, d.Name)
			}
		}
		out = append(out, d)
	}
}

func (p *parser) next() (token, error) {
	for p.pos < len(p.src) {
		switch c := p.src[p.pos]; {
		case c == '\n':
			p.line++
			p.pos++
		case c == ' ' || c == '\t' || c == '\r':
			p.pos++
		case c == '#':
			for p.pos < len(p.src) && p.src[p.pos] != '\n' {
				p.pos++
			}
		case c == ';' || c == '{' || c == '}':
			p.pos++
			return token{kind: c, start: p.pos - 1, end: p.pos, line: p.line}, nil
		case c == '"' || c == '\'':
			return p.quoted(c)
		default:
			return p.word(), nil
		}
	}
	return token{start: p.pos, end: p.pos, line: p.line}, nil
}

func (p *parser) quoted(quote byte) (token, error) {
	start, line := p.pos, p.line
	var b strings.Builder
	p.pos++
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case c == '\\' && p.pos+1 < len(p.src):
			// nginx only unescapes quotes and backslashes that matter here;
			// regex escapes such as \. must survive.
			if n := p.src[p.pos+1]; n == quote || n == '\\' {
				b.WriteByte(n)
			} else {
				b.WriteByte(c)
				b.WriteByte(n)
			}
			if p.src[p.pos+1] == '\n' {
				p.line++
			}
			p.pos += 2
			continue
		case c == quote:
			p.pos++
			return token{kind: 'w', text: b.String(), start: start, end: p.pos, line: line, quoted: true}, nil
		case c == '\n':
			p.line++
		}
		b.WriteByte(c)
		p.pos++
	}
	return token{}, p.errorf(line, "quote is never closed")
}

func (p *parser) word() token {
	start, line := p.pos, p.line
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '\\' && p.pos+1 < len(p.src) {
			p.pos += 2
			continue
		}
		// ${var} is one word even though it contains braces.
		if c == '$' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '{' {
			if end := strings.IndexByte(p.src[p.pos:], '}'); end > 0 && !strings.ContainsAny(p.src[p.pos:p.pos+end], " \t\r\n;") {
				p.pos += end + 1
				continue
			}
		}
		if strings.IndexByte(" \t\r\n;{", c) >= 0 {
			break
		}
		p.pos++
	}
	return token{kind: 'w', text: p.src[start:p.pos], start: start, end: p.pos, line: line}
}

// skipRawBlock moves past the closing brace of a Lua block.
func (p *parser) skipRawBlock(openLine int) error {
	depth := 1
	for p.pos < len(p.src) {
		switch c := p.src[p.pos]; c {
		case '\n':
			p.line++
		case '"', '\'':
			for p.pos++; p.pos < len(p.src) && p.src[p.pos] != c && p.src[p.pos] != '\n'; p.pos++ {
				if p.src[p.pos] == '\\' {
					p.pos++
				}
			}
		case '-':
			if strings.HasPrefix(p.src[p.pos:], "--") {
				for p.pos < len(p.src) && p.src[p.pos] != '\n' {
					p.pos++
				}
				continue
			}
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				p.pos++
				return nil
			}
		}
		p.pos++
	}
	return p.errorf(openLine, "Lua block opened here is never closed")
}

// Walk visits directives depth first. Returning false skips the children.
func Walk(dirs []*Directive, visit func(*Directive) bool) {
	for _, d := range dirs {
		if visit(d) {
			Walk(d.Block, visit)
		}
	}
}

// First returns the first direct child with the given name.
func First(dirs []*Directive, name string) *Directive {
	for _, d := range dirs {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// Arg returns the value of argument i, or "".
func (d *Directive) Arg(i int) string {
	if d == nil || i < 0 || i >= len(d.Args) {
		return ""
	}
	return d.Args[i].Value
}

// Edit replaces src[Start:End] with Text.
type Edit struct {
	Start, End int
	Text       string
}

// Apply performs edits on src. Edits must not overlap.
func Apply(src string, edits []Edit) (string, error) {
	sorted := append([]Edit(nil), edits...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	var b strings.Builder
	last := 0
	for _, e := range sorted {
		if e.Start < last || e.End < e.Start || e.End > len(src) {
			return "", fmt.Errorf("overlapping or invalid edit at offset %d", e.Start)
		}
		b.WriteString(src[last:e.Start])
		b.WriteString(e.Text)
		last = e.End
	}
	b.WriteString(src[last:])
	return b.String(), nil
}

// Quote returns value as an nginx argument, quoting it only when needed.
func Quote(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\r\n;{}\"'\\#") {
		return value
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}
