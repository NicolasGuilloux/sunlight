package vdf

import (
	"bytes"
	"fmt"
	"io"
	"strings"
)

// ParseError reports a syntax error with its position.
type ParseError struct {
	Line, Col int
	Msg       string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("vdf: line %d col %d: %s", e.Line, e.Col, e.Msg)
}

// Parse reads a text KeyValues document. The returned root node is an
// unnamed section whose children are the top-level entries (usually a single
// one such as "libraryfolders" or "AppState").
func Parse(r io.Reader) (*Node, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return ParseBytes(data)
}

// ParseString is a convenience wrapper around ParseBytes.
func ParseString(s string) (*Node, error) { return ParseBytes([]byte(s)) }

// ParseBytes parses a text KeyValues document held in memory.
func ParseBytes(data []byte) (*Node, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // UTF-8 BOM
	p := &parser{lx: lexer{src: data, line: 1, col: 1}}
	root := NewObject("")
	if err := p.parseBody(root, true); err != nil {
		return nil, err
	}
	return root, nil
}

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokString
	tokOpen
	tokClose
	tokCond // [$WIN32] style conditional, ignored
)

type token struct {
	kind      tokenKind
	text      string
	line, col int
}

type lexer struct {
	src       []byte
	pos       int
	line, col int
}

func (l *lexer) advance() byte {
	c := l.src[l.pos]
	l.pos++
	if c == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return c
}

func (l *lexer) errorf(format string, args ...any) error {
	return &ParseError{Line: l.line, Col: l.col, Msg: fmt.Sprintf(format, args...)}
}

func (l *lexer) skipSpaceAndComments() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			l.advance()
		case c == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/':
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.advance()
			}
		default:
			return
		}
	}
}

func (l *lexer) next() (token, error) {
	l.skipSpaceAndComments()
	if l.pos >= len(l.src) {
		return token{kind: tokEOF, line: l.line, col: l.col}, nil
	}
	line, col := l.line, l.col
	c := l.src[l.pos]
	switch c {
	case '{':
		l.advance()
		return token{kind: tokOpen, line: line, col: col}, nil
	case '}':
		l.advance()
		return token{kind: tokClose, line: line, col: col}, nil
	case '[':
		start := l.pos
		for l.pos < len(l.src) && l.src[l.pos] != ']' && l.src[l.pos] != '\n' {
			l.advance()
		}
		if l.pos >= len(l.src) || l.src[l.pos] != ']' {
			return token{}, l.errorf("unterminated conditional")
		}
		l.advance()
		return token{kind: tokCond, text: string(l.src[start:l.pos]), line: line, col: col}, nil
	case '"':
		l.advance()
		var sb strings.Builder
		for {
			if l.pos >= len(l.src) {
				return token{}, &ParseError{Line: line, Col: col, Msg: "unterminated string"}
			}
			ch := l.advance()
			if ch == '"' {
				break
			}
			if ch == '\\' && l.pos < len(l.src) {
				esc := l.src[l.pos]
				switch esc {
				case 'n':
					l.advance()
					sb.WriteByte('\n')
					continue
				case 't':
					l.advance()
					sb.WriteByte('\t')
					continue
				case '\\', '"':
					l.advance()
					sb.WriteByte(esc)
					continue
				}
				// Unknown escape: keep the backslash verbatim (Windows paths
				// written by third-party tools sometimes are not escaped).
			}
			sb.WriteByte(ch)
		}
		return token{kind: tokString, text: sb.String(), line: line, col: col}, nil
	default:
		start := l.pos
		for l.pos < len(l.src) {
			ch := l.src[l.pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '{' || ch == '}' || ch == '"' {
				break
			}
			l.advance()
		}
		return token{kind: tokString, text: string(l.src[start:l.pos]), line: line, col: col}, nil
	}
}

type parser struct {
	lx     lexer
	peeked *token
}

func (p *parser) next() (token, error) {
	if p.peeked != nil {
		t := *p.peeked
		p.peeked = nil
		return t, nil
	}
	return p.lx.next()
}

func (p *parser) peek() (token, error) {
	if p.peeked == nil {
		t, err := p.lx.next()
		if err != nil {
			return t, err
		}
		p.peeked = &t
	}
	return *p.peeked, nil
}

func (p *parser) parseBody(parent *Node, top bool) error {
	for {
		t, err := p.next()
		if err != nil {
			return err
		}
		switch t.kind {
		case tokEOF:
			if !top {
				return &ParseError{Line: t.line, Col: t.col, Msg: "unexpected end of input, missing '}'"}
			}
			return nil
		case tokClose:
			if top {
				return &ParseError{Line: t.line, Col: t.col, Msg: "unexpected '}'"}
			}
			return nil
		case tokOpen:
			return &ParseError{Line: t.line, Col: t.col, Msg: "unexpected '{', expected a key"}
		case tokCond:
			continue // stray conditional
		case tokString:
			key := t.text
			// #include / #base directives are not used by the files we read.
			v, err := p.next()
			if err != nil {
				return err
			}
			switch v.kind {
			case tokString:
				parent.Add(NewValue(key, v.text))
			case tokOpen:
				child := parent.Add(NewObject(key))
				if err := p.parseBody(child, false); err != nil {
					return err
				}
			default:
				return &ParseError{Line: v.line, Col: v.col, Msg: fmt.Sprintf("expected value or '{' after key %q", key)}
			}
			if c, err := p.peek(); err == nil && c.kind == tokCond {
				_, _ = p.next()
			}
		}
	}
}

// Marshal renders a node tree in text KeyValues format (tabs, quoted keys),
// as Steam writes it. The root's children are written at the top level.
func Marshal(root *Node) []byte {
	var b bytes.Buffer
	for _, c := range root.Children {
		writeNode(&b, c, 0)
	}
	return b.Bytes()
}

var escaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)

func writeNode(b *bytes.Buffer, n *Node, depth int) {
	indent := strings.Repeat("\t", depth)
	if n.isObject {
		fmt.Fprintf(b, "%s\"%s\"\n%s{\n", indent, escaper.Replace(n.Key), indent)
		for _, c := range n.Children {
			writeNode(b, c, depth+1)
		}
		fmt.Fprintf(b, "%s}\n", indent)
		return
	}
	fmt.Fprintf(b, "%s\"%s\"\t\t\"%s\"\n", indent, escaper.Replace(n.Key), escaper.Replace(n.Value))
}
