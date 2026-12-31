package contract

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// A message of a .proto file.
type message struct {
	full, file string // full has the package
	fields     []protoField
}

type protoField struct {
	label, kind, name string
	number, line      int
}

type rpc struct{ service, name, in, out string }

type protoFile struct {
	pkg      string
	imports  []string
	messages map[string]*message // by the full name
	enums    map[string]bool
	rpcs     []rpc
}

var protoToken = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|[A-Za-z_.][\w.]*|\d[\w.]*|\n|\S`)

type protoReader struct {
	tokens []string
	lines  []int
	at     int
	path   string
	file   *protoFile
}

func readProto(name, text string) *protoFile {
	r := &protoReader{path: name, file: &protoFile{messages: map[string]*message{}, enums: map[string]bool{}}}
	line := 1
	for _, t := range protoToken.FindAllString(text, -1) {
		if t != "\n" && !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "/*") {
			r.tokens, r.lines = append(r.tokens, t), append(r.lines, line)
		}
		line += strings.Count(t, "\n")
	}
	for r.at < len(r.tokens) {
		r.block("", nil, 0)
		r.next() // a bracket too much
	}
	return r.file
}

func (r *protoReader) peek() string {
	if r.at < len(r.tokens) {
		return r.tokens[r.at]
	}
	return ""
}

func (r *protoReader) next() string {
	t := r.peek()
	r.at++
	return t
}

func (r *protoReader) take(t string) bool {
	if r.peek() != t {
		return false
	}
	r.at++
	return true
}

// skip goes to the end of a statement, which is a semicolon or a block.
func (r *protoReader) skip() {
	depth := 0
	for r.at < len(r.tokens) {
		switch r.peek() {
		case ";":
			if depth == 0 {
				r.at++
				return
			}
		case "{", "[":
			depth++
		case "}", "]":
			if depth == 0 {
				if r.peek() == "}" {
					return // of what is around it
				}
				break // one too much
			}
			if depth--; depth == 0 && r.next() == "}" {
				r.take(";")
				return
			} else if depth == 0 {
				continue
			}
		}
		r.at++
	}
}

// block reads what is in a file or a message, up to the bracket that ends it. in
// is the full name of what is around it.
func (r *protoReader) block(in string, m *message, depth int) {
	inside := func(name string) string { return strings.TrimPrefix(in+"."+name, ".") }
	for r.at < len(r.tokens) && r.peek() != "}" {
		start := r.at
		switch t := r.next(); t {
		case ";":
		case "package":
			if m == nil {
				r.file.pkg = r.next()
				in = r.file.pkg
			}
			r.skip()
		case "import":
			for r.at < len(r.tokens) && r.peek() != ";" {
				if s := r.next(); strings.Trim(s, `"'`) != s {
					r.file.imports = append(r.file.imports, strings.Trim(s, `"'`))
				}
			}
		case "message", "oneof":
			name := r.next()
			if !r.take("{") || depth > 50 {
				r.skip()
				continue
			}
			if t == "oneof" {
				r.block(in, m, depth+1)
			} else {
				x := &message{full: inside(name), file: r.path}
				r.file.messages[x.full] = x
				r.block(x.full, x, depth+1)
			}
			r.take("}")
		case "enum":
			r.file.enums[inside(r.next())] = true
			r.skip()
		case "service":
			r.service(r.next())
		case "option", "syntax", "edition", "reserved", "extensions", "extend":
			r.skip()
		default:
			if r.at = start; m != nil {
				r.field(m)
			}
			r.skip()
		}
	}
}

func (r *protoReader) field(m *message) {
	f := protoField{line: r.lines[r.at]}
	switch r.peek() {
	case "repeated", "optional", "required":
		f.label = r.next()
	}
	f.kind = r.next()
	if f.kind == "map" && r.take("<") {
		key := r.next()
		r.take(",")
		f.label, f.kind = "map "+key, r.next()
		r.take(">")
	}
	f.name = r.next()
	if r.take("=") {
		if n, err := strconv.ParseInt(r.peek(), 0, 32); err == nil {
			f.number = int(n)
			m.fields = append(m.fields, f)
		}
	}
}

func (r *protoReader) service(name string) {
	if !r.take("{") {
		r.skip()
		return
	}
	message := func() string {
		r.take("(")
		t := r.next()
		if t == "stream" && r.peek() != ")" {
			t = r.next()
		}
		r.take(")")
		return t
	}
	for r.at < len(r.tokens) && r.peek() != "}" {
		if r.take("rpc") {
			x := rpc{service: name, name: r.next()}
			x.in = message()
			r.take("returns")
			x.out = message()
			if x.name != "" {
				r.file.rpcs = append(r.file.rpcs, x)
			}
		}
		r.skip()
	}
	r.take("}")
}

// protos are the files that one file can use.
type protos struct {
	all  []string // of the repository
	read func(string) string
	used map[string]*protoFile
}

func (s *protos) load(file string) *protoFile {
	if f, ok := s.used[file]; ok {
		return f
	}
	f := readProto(file, s.read(file))
	s.used[file] = f
	for _, name := range f.imports {
		// Which folder the name begins at is only known to the build. Of copies, the
		// nearest one counts.
		best, near := "", -1
		for _, p := range s.all {
			if p != name && !strings.HasSuffix(p, "/"+name) {
				continue
			}
			if n := common(path.Dir(file), path.Dir(p)); n > near {
				best, near = p, n
			}
		}
		if best != "" {
			s.load(best)
		}
	}
	return f
}

// common is the number of folders at the beginning that two have in common.
func common(a, b string) (n int) {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	for n < len(x) && n < len(y) && x[n] == y[n] {
		n++
	}
	return n
}

// find looks up a name from the inside to the outside, as protoc does.
func (s *protos) find(name, in string) (m *message, enum bool) {
	for {
		full := strings.TrimPrefix(in+"."+name, ".")
		if strings.HasPrefix(name, ".") {
			full, in = name[1:], ""
		}
		for _, f := range s.used {
			if f.messages[full] != nil {
				return f.messages[full], false
			}
			if f.enums[full] {
				return nil, true
			}
		}
		if in == "" {
			return nil, false
		}
		in, _ = cut(in)
	}
}

func protoOperations(file string, all []string, read func(string) string) []Operation {
	s := &protos{all: all, read: read, used: map[string]*protoFile{}}
	f := s.load(file)
	var out []Operation
	for _, x := range f.rpcs {
		o := Operation{Key: grpcLink(Declares, x.service, x.name).Key}
		for _, side := range []struct {
			c    *Content
			name string
		}{{&o.Request, x.in}, {&o.Answer, x.out}} {
			if m, _ := s.find(side.name, f.pkg); m != nil {
				s.fields(side.c, m, "", map[*message]bool{})
			} else {
				side.c.open("")
			}
		}
		out = append(out, o)
	}
	return out
}

// wire has the types that are read from the same bytes under one name.
var wire = map[string]string{
	"int32": "varint", "int64": "varint", "uint32": "varint", "uint64": "varint", "bool": "varint", "sint32": "zigzag", "sint64": "zigzag",
	"fixed32": "fixed32", "sfixed32": "fixed32", "fixed64": "fixed64", "sfixed64": "fixed64", "float": "float", "double": "double", "string": "text", "bytes": "text",
}

func (s *protos) fields(c *Content, m *message, in string, above map[*message]bool) {
	if above[m] || strings.Count(in, ".") > deepest || !c.step() {
		c.open(in)
		return
	}
	above[m] = true
	defer delete(above, m)
	for _, f := range m.fields {
		kind := wire[f.kind]
		var of *message
		if kind == "" {
			var enum bool
			switch of, enum = s.find(f.kind, m.full); {
			case enum:
				kind = "varint"
			case of != nil || strings.HasPrefix(strings.TrimPrefix(f.kind, "."), "google.protobuf."):
				kind = "message"
			}
		}
		text := f.kind
		switch {
		case f.label == "repeated":
			text = "repeated " + text
		case strings.HasPrefix(f.label, "map "):
			text = "map<" + strings.TrimPrefix(f.label, "map ") + ", " + text + ">"
		}
		if kind != "" && text != f.kind {
			kind = strings.Fields(f.label)[0] + " " + kind
		}
		c.add(Field{Name: in + f.name, Type: text, Kind: kind, Number: f.number, File: m.file, Line: f.line, Needed: f.label == "required"})
		switch {
		case of != nil:
			s.fields(c, of, in+f.name+".", above)
		case kind == "":
			c.open(in + f.name + ".")
		}
	}
}
