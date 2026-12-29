package source

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// A Type is a class or a struct whose values can be sent to other programs.
type Type struct {
	Name   string
	Bases  []string // types whose fields it has too
	Fields []Field
}

// A Field is a part of a type, or of an object that is written in the code.
type Field struct {
	Name   string // as others see it, such as in JSON
	Type   string // as written; "" if it is not known
	Line   int
	Needed bool    // a request must have it
	Fields []Field // of an object that has no type of its own
}

// A Shape is an object that the code sends as an answer.
type Shape struct {
	Line   int
	Fields []Field
	// Open says that it can have more fields than the code shows here.
	Open bool
}

// Shapes finds the types in a file, and the answers that are written as objects.
func Shapes(path string, text []byte) ([]Type, []Shape) {
	l := languageOf(path)
	if l == nil {
		return nil, nil
	}
	if strings.HasSuffix(path, ".vue") || strings.HasSuffix(path, ".svelte") {
		text = scripts(text)
	}
	p := sitter.NewParser()
	defer p.Close()
	if err := p.SetLanguage(l.grammar()); err != nil {
		panic(err) // the grammar does not fit the library: a mistake in go.mod
	}
	tree := p.Parse(text, nil)
	defer tree.Close()
	s := &shaper{reader: reader{l: l, text: text}}
	s.visit(tree.RootNode())
	return s.types, s.shapes
}

type shaper struct {
	reader
	types  []Type
	shapes []Shape
}

func (s *shaper) visit(n *sitter.Node) {
	if s.depth > 1000 {
		return
	}
	s.depth++
	defer func() { s.depth-- }()
	switch n.Kind() {
	case "type_spec", "class_declaration", "record_declaration", "struct_declaration", "class_definition", "interface_declaration", "type_alias_declaration", "abstract_class_declaration":
		if t := s.typeOf(n); t.Name != "" && len(t.Fields)+len(t.Bases) > 0 {
			s.types = append(s.types, t)
		}
	case "return_statement":
		if s.l.name == "python" || s.l.name == "typescript" || s.l.name == "javascript" {
			if cs := children(n); len(cs) == 1 && isObject(cs[0]) {
				s.shape(cs[0], n)
			}
		}
	case "call_expression", "call", "invocation_expression":
		s.answer(n)
	}
	for _, c := range children(n) {
		s.visit(c)
	}
}

func isObject(n *sitter.Node) bool {
	switch n.Kind() {
	case "object", "dictionary", "anonymous_object_creation_expression":
		return true
	}
	return false
}

var answers = regexp.MustCompile(`^(?:json|jsonify|send|JSON|IndentedJSON|Json|Ok|Created|Accepted|JSONResponse|Encode|Marshal)$`)

// answer reads res.json({…}), jsonify(a=1), c.JSON(200, gin.H{…}) and Ok(new { … }).
func (s *shaper) answer(n *sitter.Node) {
	name, _ := s.member(n.ChildByFieldName("function"))
	args := n.ChildByFieldName("arguments")
	if args == nil || !answers.MatchString(name) {
		return
	}
	cs := children(args)
	if len(cs) == 0 {
		return
	}
	if name == "jsonify" && cs[0].Kind() == "keyword_argument" {
		sh := Shape{Line: line(n)}
		for _, c := range cs {
			if c.Kind() != "keyword_argument" {
				sh.Open = true
				continue
			}
			sh.Fields = append(sh.Fields, s.pair(s.str(c.ChildByFieldName("name")), c.ChildByFieldName("value"), c))
		}
		s.shapes = append(s.shapes, sh)
		return
	}
	last := cs[len(cs)-1]
	if s.l.name == "python" {
		last = cs[0] // JSONResponse({…}, status_code=200)
	}
	if last.Kind() == "argument" {
		if in := children(last); len(in) > 0 {
			last = in[len(in)-1]
		}
	}
	s.shape(last, n)
}

func (s *shaper) shape(v, at *sitter.Node) {
	fields, open, ok := s.object(v)
	s.shapes = append(s.shapes, Shape{Line: line(at), Fields: fields, Open: open || !ok})
}

// object reads the fields of an object, or of the first one in a list.
func (s *shaper) object(n *sitter.Node) (out []Field, open, ok bool) {
	switch n.Kind() {
	case "array", "list":
		if cs := children(n); len(cs) > 0 {
			return s.object(cs[0])
		}
		return nil, true, false
	case "composite_literal": // map[string]any{…} and gin.H{…}; others have a type
		t := s.str(n.ChildByFieldName("type"))
		if !strings.HasPrefix(t, "map[string]") && !strings.HasSuffix(t, ".H") && !strings.HasSuffix(t, ".Map") {
			return nil, true, false
		}
		n = n.ChildByFieldName("body")
	case "anonymous_object_creation_expression":
		return s.anonymous(n), false, true
	case "object", "dictionary":
	default:
		return nil, true, false
	}
	for _, c := range children(n) {
		key, value := c.ChildByFieldName("key"), c.ChildByFieldName("value")
		switch {
		case c.Kind() == "shorthand_property_identifier":
			out = append(out, Field{Name: s.str(c), Line: line(c)})
		case key == nil || value == nil || key.Kind() == "computed_property_name":
			open = true
		default:
			name := strings.Trim(s.str(key), "\"'`")
			if k := inner(key).Kind(); s.l.name != "javascript" && s.l.name != "typescript" && !strings.Contains(k, "string") {
				open = true // the name is in a variable
				continue
			}
			out = append(out, s.pair(name, inner(value), c))
		}
	}
	return out, open, true
}

func (s *shaper) pair(name string, value, at *sitter.Node) Field {
	f := Field{Name: name, Line: line(at)}
	switch k := value.Kind(); {
	case strings.Contains(k, "template") || strings.Contains(k, "string"):
		f.Type = "string"
	case k == "true" || k == "false" || k == "boolean_literal":
		f.Type = "bool"
	case k == "number" || strings.HasPrefix(k, "int") || k == "float" || k == "float_literal":
		f.Type = "number"
	default:
		f.Fields, _, _ = s.object(value)
	}
	return f
}

var member = regexp.MustCompile(`^(?:@?(\w+)\s*=[^=]|(?:[\w.?!()]+\.)?(\w+)\s*$)`)

func (s *shaper) anonymous(n *sitter.Node) []Field {
	text := s.str(n)
	from, to := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if from < 0 || to < from {
		return nil
	}
	var out []Field
	for _, part := range split(text[from+1 : to]) {
		if m := member.FindStringSubmatch(strings.TrimSpace(part)); m != nil {
			out = append(out, Field{Name: lower(m[1] + m[2]), Line: line(n)})
		}
	}
	return out
}

// split cuts a text at the commas that are in no brackets.
func split(s string) []string {
	var out []string
	depth, from := 0, 0
	for i, c := range s {
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out, from = append(out, s[from:i]), i+1
			}
		}
	}
	return append(out, s[from:])
}

// lower is how .NET writes the name of a property in JSON.
func lower(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}

var (
	goTag    = regexp.MustCompile(`json:"([^",]*)([^"]*)"`)
	goNeeded = regexp.MustCompile(`(?:binding|validate):"[^"]*\brequired\b`)
	renamed  = regexp.MustCompile(`(?:JsonProperty|JsonPropertyName|SerializedName)\(\s*(?:value\s*=\s*|PropertyName\s*=\s*)?"([^"]+)"`)
	hidden   = regexp.MustCompile(`JsonIgnore\b|\bstatic\b|\bconst\b|\btransient\b`)
	notNull  = regexp.MustCompile(`@(?:NotNull|NotBlank|NotEmpty)\b|\[Required\b|\brequired\b`)
	alias    = regexp.MustCompile(`\b(?:serialization_)?alias\s*=\s*["']([^"']+)["']`)
	words    = regexp.MustCompile(`[\w$]+`)
)

func (s *shaper) typeOf(n *sitter.Node) Type {
	t := Type{Name: s.str(n.ChildByFieldName("name"))}
	t.Name = generic(t.Name)
	bases := func(c *sitter.Node) {
		if c != nil {
			t.Bases = append(t.Bases, words.FindAllString(s.str(c), -1)...)
		}
	}
	add := func(name, kind string, needed bool, at *sitter.Node) {
		if name != "" {
			t.Fields = append(t.Fields, Field{Name: name, Type: kind, Line: line(at), Needed: needed})
		}
	}
	body := n.ChildByFieldName("body")
	switch s.l.name {
	case "go":
		st := n.ChildByFieldName("type")
		if st == nil || st.Kind() != "struct_type" {
			return Type{}
		}
		list := child(st, "field_declaration_list")
		if list == nil {
			return Type{}
		}
		for _, f := range children(list) {
			tag := s.str(f.ChildByFieldName("tag"))
			m := goTag.FindStringSubmatch(tag)
			kind := s.str(f.ChildByFieldName("type"))
			if m != nil && m[1] == "-" && m[2] == "" {
				continue
			}
			names := 0
			for i := range f.ChildCount() {
				if f.FieldNameForChild(uint32(i)) != "name" { // #nosec G115 -- files are small
					continue
				}
				names++
				name := s.str(f.Child(i))
				if r, _ := utf8.DecodeRuneInString(name); !unicode.IsUpper(r) {
					continue
				}
				if m != nil && m[1] != "" {
					name = m[1]
				}
				add(name, kind, goNeeded.MatchString(tag), f)
			}
			switch {
			case names == 0 && m != nil && m[1] != "":
				add(m[1], kind, false, f)
			case names == 0:
				t.Bases = append(t.Bases, kind[strings.LastIndexAny(kind, ".*")+1:])
			}
		}
	case "java", "csharp":
		if n.Kind() == "interface_declaration" {
			return Type{}
		}
		bases(n.ChildByFieldName("superclass"))
		bases(child(n, "base_list"))
		params := n.ChildByFieldName("parameters")
		if params == nil {
			params = child(n, "parameter_list")
		}
		all := []*sitter.Node{}
		if params != nil && n.Kind() == "record_declaration" {
			all = children(params)
		}
		if body != nil {
			all = append(all, children(body)...)
		}
		for _, f := range all {
			var name *sitter.Node
			switch f.Kind() {
			case "field_declaration":
				if s.l.name == "java" {
					if d := f.ChildByFieldName("declarator"); d != nil {
						name = d.ChildByFieldName("name")
					}
				}
			case "property_declaration", "formal_parameter", "parameter":
				name = f.ChildByFieldName("name")
			}
			if name == nil {
				continue
			}
			before := string(s.text[f.StartByte():name.StartByte()])
			if hidden.MatchString(before) {
				continue
			}
			as := s.str(name)
			if s.l.name == "csharp" {
				as = lower(as)
			}
			if m := renamed.FindStringSubmatch(before); m != nil {
				as = m[1]
			}
			add(as, s.str(f.ChildByFieldName("type")), notNull.MatchString(before), f)
		}
	case "python":
		if c := n.ChildByFieldName("superclasses"); c != nil {
			bases(c)
		}
		if body == nil {
			return Type{}
		}
		for _, x := range children(body) {
			f := child(x, "assignment")
			if f == nil || f.ChildByFieldName("type") == nil {
				continue
			}
			kind, value := s.str(f.ChildByFieldName("type")), s.str(f.ChildByFieldName("right"))
			name := s.str(f.ChildByFieldName("left"))
			if strings.HasPrefix(name, "_") || strings.HasPrefix(kind, "ClassVar") {
				continue
			}
			if m := alias.FindStringSubmatch(value); m != nil {
				name = m[1]
			}
			needed := value == "" || strings.HasPrefix(value, "...") || strings.HasPrefix(value, "Field(...") || strings.HasPrefix(value, "Field(") && !strings.Contains(value, "default") && !strings.Contains(value, "None")
			add(name, kind, needed, f)
		}
	case "typescript", "javascript":
		if h := child(n, "class_heritage", "extends_type_clause"); h != nil {
			bases(h)
		}
		if v := n.ChildByFieldName("value"); v != nil { // type A = B & { … }
			switch v.Kind() {
			case "object_type":
				body = v
			case "intersection_type":
				for _, c := range children(v) {
					if c.Kind() == "object_type" {
						t.Fields = append(t.Fields, s.signatures(c)...)
					} else {
						bases(c)
					}
				}
			}
		}
		if body != nil {
			t.Fields = append(t.Fields, s.signatures(body)...)
		}
	}
	return t
}

// signatures are the fields of an interface, an object type or a class.
func (s *shaper) signatures(body *sitter.Node) []Field {
	var out []Field
	for _, c := range children(body) {
		if c.Kind() != "property_signature" && c.Kind() != "public_field_definition" {
			continue
		}
		name := c.ChildByFieldName("name")
		if name == nil {
			continue
		}
		f := Field{Name: strings.Trim(s.str(name), `"'`), Line: line(c)}
		if t := c.ChildByFieldName("type"); t != nil && len(children(t)) > 0 {
			v := children(t)[0]
			f.Type = s.str(v)
			if v.Kind() == "array_type" && len(children(v)) == 1 {
				v = children(v)[0]
			}
			if v.Kind() == "object_type" {
				f.Fields = s.signatures(v)
			}
		}
		text := string(s.text[c.StartByte():c.EndByte()])
		if hidden.MatchString(string(s.text[c.StartByte():name.StartByte()])) || strings.Contains(string(s.text[c.StartByte():name.StartByte()]), "private") {
			continue
		}
		rest := strings.TrimSpace(string(s.text[name.EndByte():c.EndByte()]))
		f.Needed = !strings.HasPrefix(rest, "?") && c.ChildByFieldName("value") == nil && !strings.Contains(text, "@IsOptional")
		out = append(out, f)
	}
	return out
}
