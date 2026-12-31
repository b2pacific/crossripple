package contract

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// An Operation is what a specification says about the content of one endpoint or
// of one gRPC method.
type Operation struct {
	Key             string
	Request, Answer Content
}

// Content is what is sent in one direction. Fields in others have the names of
// these in front, as in maker.city. Lists do not show in the names.
type Content struct {
	Fields []Field
	// Open are the beginnings of names below which there can be more fields than
	// are known here. "" stands for all.
	Open    []string
	seen    map[string]bool
	request bool
	steps   int
}

// A Field is a part of a request or an answer in a specification.
type Field struct {
	Name string
	Type string // as people read it
	// Kind is the same for types that can take the place of each other, or "" if
	// it is not known.
	Kind   string
	Number int // in .proto files
	File   string
	Line   int
	Needed bool // it must be there
}

const (
	mostFields = 1000
	deepest    = 4 // fields in fields
	mostSteps  = 5000
)

// step says whether to go on, as types can refer to each other in very many ways.
func (c *Content) step() bool {
	c.steps++
	if c.steps > mostSteps || len(c.Fields) >= mostFields {
		c.open("")
		return false
	}
	return true
}

func (c *Content) add(f Field) {
	if len(c.Fields) >= mostFields {
		c.open("")
		return
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if !c.seen[f.Name] {
		c.seen[f.Name] = true
		c.Fields = append(c.Fields, f)
	}
}

func (c *Content) open(in string) {
	if !slices.Contains(c.Open, in) {
		c.Open = append(c.Open, in)
	}
}

// Knows says whether a field would be here if the specification had it.
func (c *Content) Knows(name string) bool {
	return !slices.ContainsFunc(c.Open, func(in string) bool { return strings.HasPrefix(name, in) })
}

// Operations reads the fields in a .proto or OpenAPI file, which can name others.
// read gives the text of a file of the repository, or "", and protos are its
// .proto files. whole is false if there can be more operations than these.
func Operations(file string, protos []string, read func(string) string) (all []Operation, whole bool) {
	if strings.EqualFold(path.Ext(file), ".proto") {
		return protoOperations(file, protos, read), true
	}
	if text := read(file); isOpenAPI(text) {
		s := &openFiles{read: read, docs: map[string]*yaml.Node{}}
		return s.operations(file)
	}
	return nil, true
}

// openFiles are the files of a specification, as one can be in many.
type openFiles struct {
	read func(string) string
	docs map[string]*yaml.Node
}

// A node is a place in one of the files.
type node struct {
	file string
	*yaml.Node
}

func (s *openFiles) doc(file string) node {
	if _, ok := s.docs[file]; !ok {
		var d yaml.Node
		s.docs[file] = nil
		if yaml.Unmarshal([]byte(s.read(file)), &d) == nil && len(d.Content) == 1 {
			s.docs[file] = d.Content[0]
		}
	}
	return node{file, s.docs[file]}
}

// get is the value of a key, whose node is nil if it is not there.
func (n node) get(key string) node {
	for k, v := range n.each() {
		if k.Value == key {
			return v
		}
	}
	return node{n.file, nil}
}

// each goes through the keys of an object, or the entries of a list.
func (n node) each() func(func(node, node) bool) {
	return func(yield func(node, node) bool) {
		if n.Node == nil {
			return
		}
		step := 1
		if n.Kind == yaml.MappingNode {
			step = 2
		} else if n.Kind != yaml.SequenceNode {
			return
		}
		for i := 0; i+step <= len(n.Content); i += step {
			v := n.Content[i+step-1]
			if v.Kind == yaml.AliasNode {
				v = v.Alias
			}
			if !yield(node{n.file, n.Content[i]}, node{n.file, v}) {
				return
			}
		}
	}
}

func (n node) text() string {
	if n.Node == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

var unescape = strings.NewReplacer("~1", "/", "~0", "~")

// follow goes where a $ref leads. The node is nil if that is not in the
// repository.
func (s *openFiles) follow(n node) node {
	for range 10 {
		ref := n.get("$ref").text()
		if ref == "" {
			return n
		}
		file, at, _ := strings.Cut(ref, "#")
		if strings.Contains(file, "://") {
			return node{}
		}
		if file == "" {
			file = n.file
		} else {
			file = path.Join(path.Dir(n.file), file)
		}
		n = s.doc(file)
		for p := range strings.SplitSeq(strings.Trim(at, "/"), "/") {
			if p == "" {
				continue
			}
			if u, err := url.PathUnescape(p); err == nil {
				p = u
			}
			n = n.get(unescape.Replace(p))
		}
	}
	return node{}
}

func (s *openFiles) operations(file string) (out []Operation, whole bool) {
	root := s.doc(file)
	var doc openDoc
	if root.Node == nil || root.Decode(&doc) != nil {
		return nil, false
	}
	paths := s.follow(root.get("paths"))
	whole = paths.Node != nil
	for p, item := range paths.each() {
		if item = s.follow(item); item.Node == nil {
			whole = false
		}
		for m, op := range item.each() {
			if !methods[strings.ToUpper(m.Value)] {
				continue
			}
			l, ok := httpLink(Declares, m.Value, join(doc.base(), p.Value))
			if !ok {
				continue
			}
			o := Operation{Key: l.Key}
			s.request(&o.Request, item.get("parameters"), op)
			s.answer(&o.Answer, op.get("responses"))
			out = append(out, o)
		}
	}
	return out, whole
}

func (s *openFiles) request(c *Content, shared, op node) {
	c.request = true
	needed := map[string]bool{}
	// Those of the operation replace the ones of the path.
	for _, all := range []node{op.get("parameters"), shared} {
		for _, p := range all.each() {
			p = s.follow(p)
			in, name := p.get("in").text(), p.get("name").text()
			switch in {
			case "body": // Swagger 2
				s.schema(c, p.get("schema"), "", needed, map[*yaml.Node]bool{})
			case "query", "formData":
				kind, text := kindOf(p)
				if t := s.follow(p.get("schema")); t.Node != nil {
					kind, text = kindOf(t)
				}
				if name != "" && !c.seen[name] {
					needed[name] = p.get("required").text() == "true"
					c.add(Field{Name: name, Type: text, Kind: kind, File: p.file, Line: p.Line})
				}
			}
		}
	}
	if body := s.follow(op.get("requestBody")); body.Node != nil {
		s.media(c, body, needed)
	}
	for i, f := range c.Fields {
		c.Fields[i].Needed = needed[f.Name]
	}
}

func (s *openFiles) answer(c *Content, all node) {
	good := false
	read := func(r node) {
		if r = s.follow(r); r.get("schema").Node != nil { // Swagger 2
			s.schema(c, r.get("schema"), "", nil, map[*yaml.Node]bool{})
			return
		}
		s.media(c, r, nil)
	}
	for code, r := range all.each() {
		if strings.HasPrefix(code.Value, "2") {
			good = true
			read(r)
		}
	}
	if !good {
		read(all.get("default"))
	}
}

// media reads the content as JSON, or else the first one that is there.
func (s *openFiles) media(c *Content, n node, needed map[string]bool) {
	var found node
	for k, v := range n.get("content").each() {
		if json := strings.Contains(k.Value, "json"); found.Node == nil || json {
			if found = v.get("schema"); json {
				break
			}
		}
	}
	if found.Node == nil {
		c.open("")
		return
	}
	s.schema(c, found, "", needed, map[*yaml.Node]bool{})
}

// schema reads the fields of an object, or of the ones in a list. needed gets the
// names of those that must be there, if that matters.
func (s *openFiles) schema(c *Content, n node, in string, needed map[string]bool, above map[*yaml.Node]bool) {
	n = s.follow(n)
	if n.Node == nil {
		c.open(in)
		return
	}
	if above[n.Node] || strings.Count(in, ".") > deepest || !c.step() {
		c.open(in)
		return
	}
	above[n.Node] = true
	defer delete(above, n.Node)
	some := false
	for _, x := range n.get("allOf").each() {
		some = true
		s.schema(c, x, in, needed, above)
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		for _, x := range n.get(k).each() {
			if t := s.follow(x); t.get("type").text() == "null" {
				continue
			}
			some = true
			s.schema(c, x, in, nil, above) // none of them has to be there
		}
	}
	if x := n.get("items"); x.Node != nil {
		some = true
		s.schema(c, x, in, nil, above)
	}
	for k, v := range n.get("properties").each() {
		some = true
		t := s.follow(v)
		// A field that only goes the other way does not count.
		if other := map[bool]string{true: "readOnly", false: "writeOnly"}[c.request]; t.get(other).text() == "true" {
			continue
		}
		kind, text := kindOf(t)
		c.add(Field{Name: in + k.Value, Type: text, Kind: kind, File: n.file, Line: k.Line})
		s.schema(c, v, in+k.Value+".", needed, above)
	}
	for _, r := range n.get("required").each() {
		some = true // it is said elsewhere what these are
		if needed != nil {
			needed[in+r.Value] = true
		}
	}
	if kind, _ := kindOf(n); !some && (kind == "" || kind == "object" || kind == "list") {
		c.open(in)
	}
}

var openKinds = map[string]string{"string": "text", "integer": "number", "number": "number", "boolean": "bool", "array": "list", "object": "object"}

// kindOf reads the type of a schema. It can be a list, as in [string, "null"].
func kindOf(n node) (kind, text string) {
	t := n.get("type")
	text = t.text()
	for _, x := range t.each() {
		switch {
		case x.Value == "null":
		case text != "":
			return "", "" // more than one
		default:
			text = x.Value
		}
	}
	if text == "" && n.get("properties").Node != nil {
		text = "object"
	}
	return openKinds[text], cmp.Or(text, "unknown")
}
