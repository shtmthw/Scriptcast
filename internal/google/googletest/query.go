package googletest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Clause is one condition of a Drive search query.
type Clause struct {
	Field string // name, mimeType, trashed, parents or properties
	Op    string // =, !=, in or has
	Key   string // the property key, for properties has { ... }
	Value string // unescaped string, or "true"/"false"
}

// ParseQuery parses the subset of the Drive q language the core uses:
// clauses joined by "and", each one of
//
//	name = 'x'   mimeType = 'x'   mimeType != 'x'   trashed = false   'id' in parents
//	properties has { key='k' and value='v' }
//
// Inside a string, \' is a quote and \\ a backslash; any other backslash, or
// a bare quote, is an error, as it would end the string early on the real
// Drive and change the query's meaning.
func ParseQuery(q string) ([]Clause, error) {
	toks, err := lex(q)
	if err != nil {
		return nil, err
	}
	var out []Clause
	for i := 0; ; {
		if i >= len(toks) {
			return nil, errors.New("query ends early")
		}
		var c Clause
		switch {
		case toks[i].str && i+2 < len(toks) && toks[i+1].text == "in" && !toks[i+1].str && toks[i+2].text == "parents" && !toks[i+2].str:
			c = Clause{Field: "parents", Op: "in", Value: toks[i].text}
			i += 3
		case !toks[i].str && toks[i].text == "properties":
			// properties has { key='k' and value='v' }: 11 tokens.
			want := []string{"properties", "has", "{", "key", "=", "", "and", "value", "=", "", "}"}
			if i+len(want) > len(toks) {
				return nil, errors.New("properties needs has { key='k' and value='v' }")
			}
			for k, w := range want {
				t := toks[i+k]
				if (w == "") != t.str || (w != "" && t.text != w) {
					return nil, fmt.Errorf("properties needs has { key='k' and value='v' }, got %q", t.text)
				}
			}
			c = Clause{Field: "properties", Op: "has", Key: toks[i+5].text, Value: toks[i+9].text}
			i += len(want)
		case !toks[i].str && i+2 < len(toks) && (toks[i+1].text == "=" || toks[i+1].text == "!="):
			c = Clause{Field: toks[i].text, Op: toks[i+1].text, Value: toks[i+2].text}
			switch c.Field {
			case "name", "mimeType":
				if !toks[i+2].str {
					return nil, fmt.Errorf("%s needs a quoted string", c.Field)
				}
			case "trashed":
				if toks[i+2].str || (c.Value != "true" && c.Value != "false") || c.Op != "=" {
					return nil, errors.New("trashed takes = true or = false")
				}
			default:
				return nil, fmt.Errorf("unsupported field %q", c.Field)
			}
			i += 3
		default:
			return nil, fmt.Errorf("cannot parse the query near %q", toks[i].text)
		}
		out = append(out, c)
		if i == len(toks) {
			return out, nil
		}
		if toks[i].str || toks[i].text != "and" {
			return nil, fmt.Errorf("expected and, got %q", toks[i].text)
		}
		i++
	}
}

type token struct {
	text string
	str  bool
}

func lex(q string) ([]token, error) {
	var toks []token
	for i := 0; i < len(q); {
		switch c := q[i]; {
		case c == ' ':
			i++
		case c == '\'':
			var b strings.Builder
			i++
			closed := false
			for i < len(q) {
				if q[i] == '\\' {
					if i+1 >= len(q) || (q[i+1] != '\'' && q[i+1] != '\\') {
						return nil, fmt.Errorf("bad escape at byte %d", i)
					}
					b.WriteByte(q[i+1])
					i += 2
					continue
				}
				if q[i] == '\'' {
					closed = true
					i++
					break
				}
				b.WriteByte(q[i])
				i++
			}
			if !closed {
				return nil, errors.New("unterminated string")
			}
			toks = append(toks, token{text: b.String(), str: true})
		case c == '=' || c == '{' || c == '}':
			toks = append(toks, token{text: string(c)})
			i++
		case c == '!' && i+1 < len(q) && q[i+1] == '=':
			toks = append(toks, token{text: "!="})
			i += 2
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(q) && (q[j] >= 'a' && q[j] <= 'z' || q[j] >= 'A' && q[j] <= 'Z') {
				j++
			}
			toks = append(toks, token{text: q[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("unexpected %q at byte %d", c, i)
		}
	}
	return toks, nil
}

func matchAll(it *Item, cs []Clause) bool {
	for _, c := range cs {
		if !match(it, c) {
			return false
		}
	}
	return true
}

func match(it *Item, c Clause) bool {
	switch c.Field {
	case "parents":
		return slices.Contains(it.Parents, c.Value)
	case "trashed":
		return it.Trashed == (c.Value == "true")
	case "name":
		return (it.Name == c.Value) == (c.Op == "=")
	case "mimeType":
		return (it.MimeType == c.Value) == (c.Op == "=")
	case "properties":
		v, ok := it.Properties[c.Key]
		return ok && v == c.Value
	}
	return false
}
