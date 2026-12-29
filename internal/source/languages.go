package source

import (
	"strings"
	"sync"
	"unsafe"

	sitter "github.com/tree-sitter/go-tree-sitter"
	csharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	golang "github.com/tree-sitter/tree-sitter-go/bindings/go"
	java "github.com/tree-sitter/tree-sitter-java/bindings/go"
	javascript "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	python "github.com/tree-sitter/tree-sitter-python/bindings/go"
	typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

// A language says which nodes of a grammar are what. To add one, add it here.
type language struct {
	name        string
	extensions  []string
	grammar     func() *sitter.Language
	kinds       map[string]string // of symbols
	calls       []string
	assignments []string
}

func grammar(f func() unsafe.Pointer) func() *sitter.Language {
	return sync.OnceValue(func() *sitter.Language { return sitter.NewLanguage(f()) })
}

var (
	jsKinds = map[string]string{
		"class_declaration": Class, "abstract_class_declaration": Class, "interface_declaration": Class,
		"function_declaration": Function, "generator_function_declaration": Function, "method_definition": Method,
		"variable_declarator": Function, "pair": Function, "public_field_definition": Method, "field_definition": Method, "assignment_expression": Function,
	}
	jsCalls  = []string{"call_expression", "new_expression"}
	jsAssign = []string{"variable_declarator", "assignment_expression", "public_field_definition", "field_definition"}
)

var languages = []*language{
	{
		name: "java", extensions: []string{".java"}, grammar: grammar(java.Language),
		kinds: map[string]string{
			"class_declaration": Class, "interface_declaration": Class, "enum_declaration": Class, "record_declaration": Class,
			"method_declaration": Method, "constructor_declaration": Method,
		},
		calls:       []string{"method_invocation", "object_creation_expression"},
		assignments: []string{"variable_declarator", "assignment_expression"},
	},
	{
		name: "csharp", extensions: []string{".cs"}, grammar: grammar(csharp.Language),
		kinds: map[string]string{
			"class_declaration": Class, "interface_declaration": Class, "struct_declaration": Class, "record_declaration": Class, "enum_declaration": Class,
			"method_declaration": Method, "constructor_declaration": Method, "local_function_statement": Function,
		},
		calls:       []string{"invocation_expression", "object_creation_expression"},
		assignments: []string{"variable_declarator", "assignment_expression"},
	},
	{
		name: "python", extensions: []string{".py"}, grammar: grammar(python.Language),
		kinds:       map[string]string{"class_definition": Class, "function_definition": Function},
		calls:       []string{"call"},
		assignments: []string{"assignment", "as_pattern"},
	},
	{
		name: "go", extensions: []string{".go"}, grammar: grammar(golang.Language),
		kinds:       map[string]string{"type_spec": Class, "function_declaration": Function, "method_declaration": Method},
		calls:       []string{"call_expression"},
		assignments: []string{"short_var_declaration", "assignment_statement", "const_spec", "var_spec"},
	},
	{name: "javascript", extensions: []string{".js", ".jsx", ".mjs", ".cjs"}, grammar: grammar(javascript.Language), kinds: jsKinds, calls: jsCalls, assignments: jsAssign},
	{name: "typescript", extensions: []string{".ts", ".mts", ".cts", ".vue", ".svelte"}, grammar: grammar(typescript.LanguageTypescript), kinds: jsKinds, calls: jsCalls, assignments: jsAssign},
	{name: "typescript", extensions: []string{".tsx"}, grammar: grammar(typescript.LanguageTSX), kinds: jsKinds, calls: jsCalls, assignments: jsAssign},
}

// symbol returns the kind and the name of the symbol that a node is, if any.
func (l *language) symbol(r *reader, n *sitter.Node) (kind, name string) {
	kind = l.kinds[n.Kind()]
	if kind == "" {
		return "", ""
	}
	named := n.ChildByFieldName("name")
	switch n.Kind() {
	case "type_spec":
		if t := n.ChildByFieldName("type"); t == nil || t.Kind() != "struct_type" && t.Kind() != "interface_type" {
			return "", ""
		}
	case "variable_declarator", "public_field_definition", "field_definition", "pair", "assignment_expression":
		// In JavaScript these are functions only if their value is.
		value := n.ChildByFieldName("value")
		switch n.Kind() {
		case "pair":
			named = n.ChildByFieldName("key")
		case "field_definition":
			named = n.ChildByFieldName("property")
		case "assignment_expression":
			named, value = n.ChildByFieldName("left"), n.ChildByFieldName("right")
		}
		if value == nil || value.Kind() != "arrow_function" && value.Kind() != "function_expression" && value.Kind() != "function" {
			return "", ""
		}
	case "function_definition":
		if p := n.Parent(); p != nil && p.Parent() != nil {
			if p.Kind() == "decorated_definition" {
				p = p.Parent()
			}
			if p.Parent() != nil && p.Parent().Kind() == "class_definition" {
				kind = Method
			}
		}
	}
	name = strings.Trim(r.str(named), `"'`)
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return kind, name
}

// owner is the type of a method that is not written inside of the type.
func (l *language) owner(r *reader, n *sitter.Node) string {
	if n.Kind() != "method_declaration" || l.name != "go" {
		return ""
	}
	t := strings.Trim(r.str(n.ChildByFieldName("receiver")), "()")
	if i := strings.LastIndexAny(t, " *"); i >= 0 {
		t = t[i+1:]
	}
	if i := strings.IndexByte(t, '['); i >= 0 {
		t = t[:i]
	}
	return t
}

// annotations are those that a grammar puts inside of the declaration.
func (l *language) annotations(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for _, c := range children(n) {
		switch c.Kind() {
		case "modifiers":
			for _, a := range children(c) {
				if a.Kind() == "annotation" || a.Kind() == "marker_annotation" {
					out = append(out, a)
				}
			}
		case "attribute_list":
			for _, a := range children(c) {
				if a.Kind() == "attribute" {
					out = append(out, a)
				}
			}
		}
	}
	return out
}
