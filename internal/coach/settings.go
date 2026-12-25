package coach

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// jnode is an ordered JSON value. Objects keep their keys in file order,
// duplicates included, and scalars and keys keep their exact source text, so
// numbers, escapes and unknown keys come back unchanged.
type jnode struct {
	kind byte   // '{', '[' or 's' for a scalar
	raw  string // a scalar's source text
	end  int    // where a scalar's source text ends in the file
	keys []string
	vals []*jnode
}

// parseSettings decodes b into an ordered tree. A file that is not valid
// JSON is an error carrying the parse error.
func parseSettings(b []byte) (*jnode, error) {
	var probe any
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil, fmt.Errorf("not valid JSON, so it is left untouched: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	p := &jparser{dec: dec, src: b}
	n, err := p.value()
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("not valid JSON: data after the top-level value")
	}
	return n, nil
}

type jparser struct {
	dec  *json.Decoder
	src  []byte
	prev int64
}

// next returns the next token and its source text.
func (p *jparser) next() (json.Token, string, error) {
	tok, err := p.dec.Token()
	if err != nil {
		return nil, "", err
	}
	off := p.dec.InputOffset()
	raw := strings.TrimLeft(string(p.src[p.prev:off]), " \t\r\n,:")
	p.prev = off
	return tok, raw, nil
}

func (p *jparser) value() (*jnode, error) {
	tok, raw, err := p.next()
	if err != nil {
		return nil, err
	}
	return p.from(tok, raw)
}

func (p *jparser) from(tok json.Token, raw string) (*jnode, error) {
	d, ok := tok.(json.Delim)
	if !ok {
		return &jnode{kind: 's', raw: raw, end: int(p.prev)}, nil
	}
	n := &jnode{kind: byte(d)}
	for {
		tok, raw, err := p.next()
		if err != nil {
			return nil, err
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			return n, nil
		}
		if n.kind == '{' {
			n.keys = append(n.keys, raw)
			if tok, raw, err = p.next(); err != nil {
				return nil, err
			}
		}
		v, err := p.from(tok, raw)
		if err != nil {
			return nil, err
		}
		n.vals = append(n.vals, v)
	}
}

// encode writes n in json.MarshalIndent's layout with the given indent, or
// compact when indent is empty.
func (n *jnode) encode(b *strings.Builder, indent string, depth int) {
	if n.kind == 's' {
		b.WriteString(n.raw)
		return
	}
	open, close := "{", "}"
	if n.kind == '[' {
		open, close = "[", "]"
	}
	b.WriteString(open)
	for i, v := range n.vals {
		if i > 0 {
			b.WriteByte(',')
		}
		if indent != "" {
			b.WriteString("\n" + strings.Repeat(indent, depth+1))
		}
		if n.kind == '{' {
			b.WriteString(n.keys[i] + ":")
			if indent != "" {
				b.WriteByte(' ')
			}
		}
		v.encode(b, indent, depth+1)
	}
	if indent != "" && len(n.vals) > 0 {
		b.WriteString("\n" + strings.Repeat(indent, depth))
	}
	b.WriteString(close)
}

// field returns the value under key, matching the decoded key, or nil.
func (n *jnode) field(key string) *jnode {
	if vs := n.fields(key); len(vs) > 0 {
		return vs[0]
	}
	return nil
}

// fields returns every value under key, for a file that repeats it.
func (n *jnode) fields(key string) []*jnode {
	var out []*jnode
	for i, k := range n.keys {
		var s string
		if json.Unmarshal([]byte(k), &s) == nil && s == key {
			out = append(out, n.vals[i])
		}
	}
	return out
}

// isString says whether n is the JSON string s.
func (n *jnode) isString(s string) bool {
	var v string
	return n.kind == 's' && json.Unmarshal([]byte(n.raw), &v) == nil && v == s
}

func (n *jnode) set(key string, v *jnode) {
	n.keys = append(n.keys, quoteJSON(key))
	n.vals = append(n.vals, v)
}

func quoteJSON(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// detectIndent is the leading whitespace of the first indented line, or ""
// for a file on one line.
func detectIndent(b []byte) string {
	lines := strings.Split(string(b), "\n")
	for _, l := range lines[1:] {
		if t := strings.TrimLeft(l, " \t"); t != l && t != "" {
			return l[:len(l)-len(t)]
		}
	}
	if len(lines) > 1 {
		return "  "
	}
	return ""
}

// renderSettings encodes the tree. Output always ends in exactly one
// newline: that is the only normalization a no-op round trip makes.
func renderSettings(n *jnode, indent string) []byte {
	var b strings.Builder
	n.encode(&b, indent, 0)
	b.WriteByte('\n')
	return []byte(b.String())
}

// addAllow adds rule to permissions.allow, creating permissions and allow
// when absent, and returns the new file. A rule already listed is a no-op.
func addAllow(cur []byte, rule string) ([]byte, string, error) {
	if len(bytes.TrimSpace(cur)) == 0 {
		cur = []byte("{\n}\n")
	}
	root, err := parseSettings(cur)
	if err != nil {
		return nil, "", err
	}
	if root.kind != '{' {
		return nil, "", errors.New("the top level is not an object")
	}
	perms := root.field("permissions")
	if perms == nil {
		perms = &jnode{kind: '{'}
		root.set("permissions", perms)
	} else if perms.kind != '{' {
		return nil, "", errors.New("permissions is not an object")
	}
	allow := perms.field("allow")
	if allow == nil {
		allow = &jnode{kind: '['}
		perms.set("allow", allow)
	} else if allow.kind != '[' {
		return nil, "", errors.New("permissions.allow is not an array")
	}
	for _, v := range allow.vals {
		if v.isString(rule) {
			return nil, "already present: permissions.allow lists this rule", nil
		}
	}
	allow.vals = append(allow.vals, &jnode{kind: 's', raw: quoteJSON(rule)})
	return renderSettings(root, detectIndent(cur)), "", nil
}
