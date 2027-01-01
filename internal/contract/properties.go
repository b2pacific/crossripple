package contract

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// documents reads YAML. One file can have more documents, one for each profile.
func documents(text string) (out []*yaml.Node) {
	for d := yaml.NewDecoder(strings.NewReader(text)); ; {
		var n yaml.Node
		if d.Decode(&n) != nil {
			return out
		}
		out = append(out, &n)
	}
}

var (
	aboutRoutes = regexp.MustCompile(`^(spring\.cloud\.(gateway|stream)|zuul)\.`)
	nextProfile = regexp.MustCompile(`^[#!]---\s*$`)
	index       = regexp.MustCompile(`\[(\d+)\]`)
	escaped     = regexp.MustCompile(`\\(.)`)
)

// A property is a part of the name of a setting, with what is below it.
type property struct {
	value string
	line  int
	below map[string]*property
}

// properties reads the routes of a gateway and the topics in a .properties file into
// the form that they have in YAML: a.b[0].c=d is {a: {b: [{c: d}]}}.
func properties(text string) (out []*yaml.Node) {
	top := &property{}
	end := func() {
		if top.below != nil {
			out = append(out, top.node(""))
		}
		top = &property{}
	}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		at := i + 1
		s := strings.TrimSpace(lines[i])
		if s == "" || s[0] == '#' || s[0] == '!' {
			if nextProfile.MatchString(s) {
				end()
			}
			continue
		}
		for more(s) { // it goes on in the next line
			s = s[:len(s)-1]
			if i++; i == len(lines) {
				break
			}
			s += strings.TrimSpace(lines[i])
		}
		key, value := separate(s)
		if !aboutRoutes.MatchString(key) {
			continue
		}
		parts := strings.Split(index.ReplaceAllString(key, ".[$1]"), ".")
		if len(parts) > 20 {
			continue // no setting is that deep
		}
		p := top
		for _, k := range parts {
			if p.below == nil {
				p.below = map[string]*property{}
			}
			if p.below[k] == nil {
				p.below[k] = &property{line: at}
			}
			p = p.below[k]
		}
		p.value, p.line = value, at
	}
	end()
	return out
}

// more says whether a line ends with a backslash that is not escaped itself.
func more(s string) bool {
	return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1
}

// separate cuts a line at the first =, : or space.
func separate(s string) (key, value string) {
	i := 0
	for i < len(s) && !strings.ContainsRune("=: \t", rune(s[i])) {
		if s[i] == '\\' {
			i++
		}
		i++
	}
	i = min(i, len(s))
	value = strings.TrimSpace(s[i:])
	if value != "" && (value[0] == '=' || value[0] == ':') {
		value = strings.TrimSpace(value[1:])
	}
	return escaped.ReplaceAllString(s[:i], "$1"), escaped.ReplaceAllString(value, "$1")
}

func (p *property) node(name string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Value: p.value, Line: p.line}
	if p.below == nil {
		if name == "predicates" || name == "filters" { // a list in one line
			n = &yaml.Node{Kind: yaml.SequenceNode, Line: p.line}
			for s := range strings.SplitSeq(p.value, ",") {
				n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: strings.TrimSpace(s), Line: p.line})
			}
		}
		return n
	}
	var keys []string
	list := true
	for k := range p.below {
		keys = append(keys, k)
		list = list && k[:min(len(k), 1)] == "["
	}
	if list {
		number := func(k string) int { i, _ := strconv.Atoi(strings.Trim(k, "[]")); return i }
		slices.SortFunc(keys, func(a, b string) int { return number(a) - number(b) })
		n = &yaml.Node{Kind: yaml.SequenceNode, Line: p.line}
		for _, k := range keys {
			n.Content = append(n.Content, p.below[k].node(""))
		}
		return n
	}
	slices.Sort(keys)
	n = &yaml.Node{Kind: yaml.MappingNode, Line: p.line}
	for _, k := range keys {
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k, Line: p.line}, p.below[k].node(k))
	}
	return n
}
