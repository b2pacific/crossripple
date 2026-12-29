// Package source reads source files into facts that do not depend on the
// language: symbols, annotations, calls, and the values of their arguments.
package source

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Kinds of symbols.
const (
	Class    = "class"
	Function = "function"
	Method   = "method"
)

// A Symbol is a named piece of code.
type Symbol struct {
	Kind        string
	Name        string
	Full        string // with the names of what is around it, such as Cart.add
	Signature   string
	Parent      int // index of the class or function around it, or -1
	Start, End  int // lines, from 1, both included
	From, To    int // bytes
	Annotations []Annotation
	// Of is the call of a router that gets this function as the handler, or -1.
	Of int
}

// An Annotation is an annotation, a decorator or an attribute.
type Annotation struct {
	Name string // as written, such as app.get
	Args Args
	Line int
}

// A Call is a call of a function or a constructor.
type Call struct {
	Name     string // the last part, such as get
	Receiver string // what is before it, such as axios
	Args     Args
	Line     int
	Symbol   int // the function around it, or -1
	Inside   int // the call that has this one in its arguments, or -1
	On       int // the call that made the receiver, or -1
	from     int
}

// Args are the arguments of a call or an annotation.
type Args struct {
	List  []Value
	Named map[string]Value
}

// A Value is what is known about an expression. In Text, {} stands for every
// part that is not known.
type Value struct {
	Text  string
	Known bool             // at least a part of Text is
	Ident string           // the name, if the expression is only a name
	List  []Value          // of an array
	Field map[string]Value // of an object
	Call  int              // the call that makes the value, or -1
}

// A Var is an assignment.
type Var struct {
	Name   string
	Value  Value
	Symbol int
	from   int
	field  bool // of an object, as in s.client = …
}

// A File is what is known about one file.
type File struct {
	Path    string
	Lang    string
	Text    string
	Symbols []Symbol
	Calls   []Call
	// Literals are the values of structs in Go. Only Name, Args, Line and Symbol
	// are set, and Name has the package.
	Literals []Call
	Vars     []Var
	// Broken is set if parts of the file could not be understood.
	Broken bool
	// Outside finds the text of a name that another file defines.
	Outside func(name string) (string, bool)
}

// Languages lists the names of the languages that Parse knows.
func Languages() []string {
	var out []string
	for _, l := range languages {
		if !slices.Contains(out, l.name) {
			out = append(out, l.name)
		}
	}
	return out
}

// Language returns the language of a file, or "".
func Language(path string) string {
	if l := languageOf(path); l != nil {
		return l.name
	}
	return ""
}

func languageOf(path string) *language {
	ext := strings.ToLower(filepath.Ext(path))
	for _, l := range languages {
		if slices.Contains(l.extensions, ext) {
			return l
		}
	}
	return nil
}

// Parse reads a file. It returns nil if the language is not known.
func Parse(path string, text []byte) *File {
	l := languageOf(path)
	if l == nil {
		return nil
	}
	whole := string(text)
	if e := filepath.Ext(path); e == ".vue" || e == ".svelte" {
		text = scripts(text)
	}
	p := sitter.NewParser()
	defer p.Close()
	if err := p.SetLanguage(l.grammar()); err != nil {
		panic(err) // the grammar does not fit the library: a mistake in go.mod
	}
	tree := p.Parse(text, nil)
	defer tree.Close()
	r := &reader{l: l, text: text, file: &File{Path: path, Lang: l.name, Text: whole, Broken: tree.RootNode().HasError()}, calls: map[uintptr]int{}, settings: findSettings(l.name, whole)}
	r.walk(tree.RootNode(), -1, -1, nil)
	return r.file
}

var script = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`)

// scripts keeps only what is in script elements. All else becomes spaces, so
// that lines and offsets stay as they are.
func scripts(text []byte) []byte {
	out := make([]byte, len(text))
	for i, c := range text {
		if out[i] = ' '; c == '\n' {
			out[i] = c
		}
	}
	for _, m := range script.FindAllSubmatchIndex(text, -1) {
		copy(out[m[2]:m[3]], text[m[2]:m[3]])
	}
	return out
}

type reader struct {
	l     *language
	text  []byte
	file  *File
	calls map[uintptr]int
	depth int
	// settings are texts by the name that code uses for them.
	settings map[string]string
}

func (r *reader) str(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(r.text)
}

func line(n *sitter.Node) int { return int(n.StartPosition().Row) + 1 } // #nosec G115 -- files are small

func offset(n uint) int { return int(n) } // #nosec G115 -- files are small

func children(n *sitter.Node) []*sitter.Node {
	out := make([]*sitter.Node, 0, n.NamedChildCount())
	for i := range n.NamedChildCount() {
		if c := n.NamedChild(i); c != nil && !strings.Contains(c.Kind(), "comment") {
			out = append(out, c)
		}
	}
	return out
}

func child(n *sitter.Node, kinds ...string) *sitter.Node {
	for _, c := range children(n) {
		if slices.Contains(kinds, c.Kind()) {
			return c
		}
	}
	return nil
}

// walk visits a node inside of a symbol and of the arguments of a call. The
// decorators are those that stand before the node.
func (r *reader) walk(n *sitter.Node, symbol, inside int, decorators []*sitter.Node) {
	// Deep nesting is only found in generated files.
	if r.depth > 1000 {
		return
	}
	r.depth++
	defer func() { r.depth-- }()

	kind := n.Kind()
	if sk, name := r.l.symbol(r, n); sk != "" && name != "" {
		symbol = r.symbol(n, sk, name, symbol, decorators)
		inside = -1
	} else if of, name := r.handler(n); of >= 0 {
		symbol = r.symbol(n, Function, name, symbol, nil)
		r.file.Symbols[symbol].Of = of
		inside = -1
	} else if slices.Contains(r.l.assignments, kind) {
		r.assign(n, symbol)
	}
	if slices.Contains(r.l.calls, kind) {
		inside = r.call(n, symbol, inside)
	}
	if kind == "composite_literal" {
		r.structs(n, symbol)
	}
	var before []*sitter.Node
	for _, c := range children(n) {
		if c.Kind() == "decorator" {
			before = append(before, c)
			continue
		}
		use := before
		if len(decorators) > 0 && (kind == "export_statement" || kind == "decorated_definition") {
			use = append(slices.Clone(decorators), before...)
		}
		r.walk(c, symbol, inside, use)
		if kind != "decorated_definition" && kind != "export_statement" {
			before = nil
		}
	}
}

var (
	noName  = []string{"arrow_function", "function_expression", "func_literal", "lambda_expression", "anonymous_method_expression"}
	routing = regexp.MustCompile(`^(?i:(?:map)?(get|post|put|delete|patch|head|options|all|any))$|^(?:HandleFunc|Handle)$`)
	routers = regexp.MustCompile(`(?i)(?:^|\.|_)(?:\w*(?:app|router|server|routes?|mux|engine|group)|fastify|api|srv|http|public|private|admin|v\d+|[reg])$|\.?route\([^()]*\)|\)$`)
	routeOf = regexp.MustCompile(`route\(\s*["'` + "`" + `]([^"'` + "`" + `]*)`)
)

// handler gives a name to a function without one that answers an endpoint, as
// in app.get("/orders", auth, wrap((req, res) => …)): the method and the path.
// It returns the call of the router, or -1.
func (r *reader) handler(n *sitter.Node) (of int, name string) {
	if !slices.Contains(noName, n.Kind()) || r.l.name == "java" {
		return -1, ""
	}
	for range 4 {
		if n = r.receives(n); n == nil {
			break
		}
		at, ok := r.calls[n.Id()]
		if !ok {
			break
		}
		c := r.file.Calls[at]
		m := routing.FindStringSubmatch(c.Name)
		// http.get("/x", callback) in Node.js is a client.
		if m == nil || !routers.MatchString(c.Receiver) || c.Receiver == "http" && r.l.name != "go" {
			continue // wrap(handler)
		}
		path := ""
		if len(c.Args.List) > 0 && c.Args.List[0].Known {
			path = c.Args.List[0].Text
		} else if x := routeOf.FindStringSubmatch(c.Receiver); x != nil {
			path = x[1]
		}
		name = short(path, 100)
		if !strings.Contains(path, " ") { // "GET /orders" in Go
			method := strings.ToUpper(m[1])
			if method == "" || method == "ALL" {
				method = "ANY"
			}
			name = strings.TrimSpace(method + " " + name)
		}
		// More routers in a file can have the same path.
		same := 1
		for _, s := range r.file.Symbols {
			if s.Of >= 0 && (s.Name == name || strings.HasPrefix(s.Name, name+" #")) {
				same++
			}
		}
		if same > 1 {
			name = fmt.Sprintf("%s #%d", name, same)
		}
		return at, name
	}
	return -1, ""
}

// receives is the call that has a node as its last argument, or nil.
func (r *reader) receives(n *sitter.Node) *sitter.Node {
	p := n.Parent()
	if p != nil && p.Kind() == "argument" { // C#
		n, p = p, p.Parent()
	}
	if p == nil || p.Kind() != "arguments" && p.Kind() != "argument_list" {
		return nil
	}
	for s := n.NextNamedSibling(); s != nil; s = s.NextNamedSibling() {
		if !strings.Contains(s.Kind(), "comment") {
			return nil
		}
	}
	return p.Parent()
}

func (r *reader) symbol(n *sitter.Node, kind, name string, parent int, decorators []*sitter.Node) int {
	s := Symbol{Kind: kind, Name: name, Full: name, Parent: parent, Of: -1, Start: line(n), End: int(n.EndPosition().Row) + 1, From: offset(n.StartByte()), To: offset(n.EndByte())} // #nosec G115 -- files are small
	if owner := r.l.owner(r, n); owner != "" {
		s.Full = owner + "." + name
	} else if parent >= 0 {
		s.Full = r.file.Symbols[parent].Full + "." + name
	}
	if len(decorators) > 0 && offset(decorators[0].StartByte()) < s.From {
		s.From, s.Start = offset(decorators[0].StartByte()), line(decorators[0])
	}
	head := string(r.text[n.StartByte():n.EndByte()])
	if body := bodyOf(n); body != nil {
		head = string(r.text[n.StartByte():body.StartByte()])
	}
	s.Signature = short(head, 300)
	at := len(r.file.Symbols)
	r.file.Symbols = append(r.file.Symbols, s)
	for _, a := range append(r.l.annotations(n), decorators...) {
		if x, ok := r.annotation(a); ok {
			r.file.Symbols[at].Annotations = append(r.file.Symbols[at].Annotations, x)
		}
	}
	return at
}

func bodyOf(n *sitter.Node) *sitter.Node {
	if b := n.ChildByFieldName("body"); b != nil {
		return b
	}
	if v := n.ChildByFieldName("value"); v != nil {
		return v.ChildByFieldName("body")
	}
	return nil
}

// short puts a text on one line and cuts it.
func short(s string, most int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > most {
		cut := most
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

func (r *reader) annotation(n *sitter.Node) (Annotation, bool) {
	a := Annotation{Line: line(n)}
	if n.Kind() == "decorator" {
		cs := children(n)
		if len(cs) == 0 {
			return a, false
		}
		n = cs[0]
		if f := n.ChildByFieldName("function"); f != nil {
			a.Name, a.Args = r.str(f), r.args(n.ChildByFieldName("arguments"))
		} else {
			a.Name = r.str(n)
		}
		return a, true
	}
	a.Name = r.str(n.ChildByFieldName("name"))
	args := n.ChildByFieldName("arguments")
	if args == nil {
		args = child(n, "attribute_argument_list")
	}
	a.Args = r.args(args)
	return a, a.Name != ""
}

func (r *reader) call(n *sitter.Node, symbol, inside int) int {
	if at, ok := r.calls[n.Id()]; ok {
		if inside >= 0 && r.file.Calls[at].Inside < 0 && inside != at {
			r.file.Calls[at].Inside = inside
		}
		return at
	}
	at := len(r.file.Calls)
	r.calls[n.Id()] = at
	r.file.Calls = append(r.file.Calls, Call{Line: line(n), Symbol: symbol, Inside: inside, On: -1, from: offset(n.StartByte())})

	f := n.ChildByFieldName("function")
	if f == nil {
		f = n.ChildByFieldName("constructor")
	}
	if f == nil {
		f = n.ChildByFieldName("type")
	}
	var on *sitter.Node
	name := ""
	if f == nil { // Java
		name, on = r.str(n.ChildByFieldName("name")), n.ChildByFieldName("object")
	} else {
		name, on = r.member(f)
	}
	args := n.ChildByFieldName("arguments")
	if args == nil {
		args = child(n, "argument_list", "arguments")
	}
	c := &r.file.Calls[at]
	c.Name, c.Receiver = strings.TrimSpace(name), short(r.str(on), 200)
	// The place of the name is better than the start of a chain of calls.
	if on != nil {
		c.Line = int(on.EndPosition().Row) + 1 // #nosec G115 -- files are small
	}
	if on != nil {
		for on.Kind() == "await_expression" || on.Kind() == "parenthesized_expression" {
			cs := children(on)
			if len(cs) != 1 {
				break
			}
			on = cs[0]
		}
		if slices.Contains(r.l.calls, on.Kind()) {
			made := r.call(on, symbol, inside)
			r.file.Calls[at].On = made
		}
	}
	a := r.args(args) // can add calls
	r.file.Calls[at].Args = a
	return at
}

// member splits a name such as a.b.c into c and the node of a.b.
func (r *reader) member(f *sitter.Node) (string, *sitter.Node) {
	for _, x := range [][2]string{{"field", "operand"}, {"property", "object"}, {"attribute", "object"}, {"name", "expression"}, {"name", "qualifier"}} {
		if name, on := f.ChildByFieldName(x[0]), f.ChildByFieldName(x[1]); name != nil && on != nil {
			return generic(r.str(name)), on
		}
	}
	name := generic(r.str(f))
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return name, nil
}

// generic removes type parameters.
func generic(s string) string {
	if i := strings.IndexByte(s, '<'); i > 0 {
		return s[:i]
	}
	return s
}

func (r *reader) args(n *sitter.Node) Args {
	var a Args
	if n == nil {
		return a
	}
	for _, c := range children(n) {
		var name string
		v := c
		switch c.Kind() {
		case "element_value_pair": // Java
			name, v = r.str(c.ChildByFieldName("key")), c.ChildByFieldName("value")
		case "keyword_argument": // Python
			name, v = r.str(c.ChildByFieldName("name")), c.ChildByFieldName("value")
		case "argument", "attribute_argument": // C#
			cs := children(c)
			if len(cs) == 0 {
				continue
			}
			v = cs[len(cs)-1]
			if x := c.ChildByFieldName("name"); x != nil && len(cs) > 1 {
				name = r.str(x)
			} else if v.Kind() == "assignment_expression" {
				name, v = r.str(v.ChildByFieldName("left")), v.ChildByFieldName("right")
			}
		}
		if name == "" {
			a.List = append(a.List, r.value(v))
			continue
		}
		if a.Named == nil {
			a.Named = map[string]Value{}
		}
		a.Named[name] = r.value(v)
	}
	return a
}

// structs reads kafka.Message{…} and []kafka.Message{{…}, {…}}.
func (r *reader) structs(n *sitter.Node, symbol int) {
	t, body := n.ChildByFieldName("type"), n.ChildByFieldName("body")
	if t == nil || body == nil {
		return
	}
	all := []*sitter.Node{body}
	if e := t.ChildByFieldName("element"); e != nil {
		t, all = e, nil
		for _, c := range children(body) {
			if v := inner(c); v.Kind() == "literal_value" {
				all = append(all, v)
			}
		}
	}
	name := strings.TrimPrefix(generic(r.str(t)), "*")
	if !strings.Contains(name, ".") || strings.ContainsAny(name, " []{}") {
		return
	}
	for _, v := range all {
		r.file.Literals = append(r.file.Literals, Call{Name: name, Args: Args{Named: r.value(v).Field}, Line: line(v), Symbol: symbol, Inside: -1, On: -1, from: offset(v.StartByte())})
	}
}

func (r *reader) assign(n *sitter.Node, symbol int) {
	left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
	if cs := children(n); n.Kind() == "as_pattern" && len(cs) == 2 { // with f() as x
		left, right = cs[1], cs[0]
	}
	if left == nil {
		left, right = n.ChildByFieldName("name"), n.ChildByFieldName("value")
	}
	if right == nil && n.Kind() == "variable_declarator" { // C#
		if cs := children(n); len(cs) > 1 {
			right = cs[len(cs)-1]
		}
	}
	if left == nil || right == nil {
		return
	}
	add := func(l, v *sitter.Node) {
		name, field := r.str(l), false
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name, field = name[i+1:], true
		}
		if name != "" && len(name) < 100 {
			r.file.Vars = append(r.file.Vars, Var{Name: name, Value: r.value(v), Symbol: symbol, from: offset(n.StartByte()), field: field})
		}
	}
	if left.Kind() == "expression_list" || right.Kind() == "expression_list" { // Go
		ls, rs := []*sitter.Node{left}, []*sitter.Node{right}
		if left.Kind() == "expression_list" {
			ls = children(left)
		}
		if right.Kind() == "expression_list" {
			rs = children(right)
		}
		if len(ls) == len(rs) {
			for i := range ls {
				add(ls[i], rs[i])
			}
		} else if len(ls) > 0 && len(rs) == 1 { // x, err := f()
			add(ls[0], rs[0])
		}
		return
	}
	add(left, right)
}

// Lookup finds the value that a name has at a call: the last one that is given
// to it before, in the same function or outside of all functions.
func (f *File) Lookup(name string, symbol, before int) (Value, bool) {
	full := name
	name = name[strings.LastIndexByte(name, '.')+1:]
	var found *Var
	for i := range f.Vars {
		v := &f.Vars[i]
		if v.Name != name {
			continue
		}
		local := v.Symbol >= 0 && f.within(symbol, v.Symbol)
		class := v.Symbol < 0 || f.Symbols[v.Symbol].Kind == Class
		switch {
		case local && !class && v.from < before:
			found = v
		case class && (found == nil || found.Symbol < 0):
			found = v
		}
	}
	if found == nil {
		// Constructors and set-up functions often fill the fields that others use.
		for i := range f.Vars {
			if v := &f.Vars[i]; v.Name == name && v.Symbol >= 0 && symbol >= 0 && f.Symbols[v.Symbol].Parent == f.Symbols[symbol].Parent && f.Symbols[symbol].Parent >= 0 {
				return v.Value, true
			}
		}
		// Fields can also be set by a function that is no method, and globals by
		// any function.
		global := f.Lang == "python" && strings.Contains(f.Text, "global "+name)
		for i := range f.Vars {
			if v := &f.Vars[i]; v.Name == name && (global || full != name && v.field) {
				return v.Value, true
			}
		}
		return Value{Call: -1}, false
	}
	return found.Value, true
}

var constant = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{2,}$`)

// A Const is a name with a fixed text that other files can use.
type Const struct{ Owner, Name, Value string }

// Consts lists the constants of a file. The owner is the class, or the folder
// for a language where that is the package.
func (f *File) Consts() []Const {
	var out []Const
	for _, v := range f.Vars {
		if !v.Value.Known || v.Value.Text == "" || len(v.Value.Text) > 300 || strings.Contains(v.Value.Text, "{}") || !constant.MatchString(v.Name) {
			continue
		}
		owner := path.Base(path.Dir(f.Path))
		if v.Symbol >= 0 {
			if f.Symbols[v.Symbol].Kind != Class {
				continue
			}
			owner = f.Symbols[v.Symbol].Name
		}
		out = append(out, Const{owner, v.Name, v.Value.Text})
	}
	return out
}

func (f *File) within(symbol, outer int) bool {
	for ; symbol >= 0; symbol = f.Symbols[symbol].Parent {
		if symbol == outer {
			return true
		}
	}
	return false
}

// At is the position of a call for Lookup.
func (c *Call) At() int { return c.from }
