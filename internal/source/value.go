package source

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

var (
	verbs = regexp.MustCompile(`%[-+ #0]*\d*(?:\.\d+)?[a-zA-Z]`)
	holes = regexp.MustCompile(`\{[^{}]*\}`)
)

func unknown() Value { return Value{Text: "{}", Call: -1} }

func text(s string) Value { return Value{Text: s, Known: true, Call: -1} }

// value works out what it can about an expression, without running anything.
func (r *reader) value(n *sitter.Node) Value {
	if n == nil {
		return unknown()
	}
	if r.depth > 1000 {
		return unknown()
	}
	r.depth++
	defer func() { r.depth-- }()

	kind := n.Kind()
	if o := n.ChildByFieldName("operand"); kind == "unary_expression" && o != nil && strings.HasPrefix(r.str(n), "&") && o.Kind() == "identifier" {
		return r.value(o) // &topic
	}
	switch kind {
	case "string_literal", "string", "template_string", "interpolated_string_expression", "interpreted_string_literal", "raw_string_literal", "verbatim_string_literal":
		return r.literal(n)
	case "decimal_integer_literal", "integer", "int_literal", "number", "integer_literal":
		return text(r.str(n))
	case "parenthesized_expression", "await_expression", "await", "expression_list", "as_expression", "non_null_expression", "satisfies_expression":
		if cs := children(n); len(cs) > 0 {
			return r.value(cs[0])
		}
	case "concatenated_string":
		out := text("")
		for _, c := range children(n) {
			out.Text += r.value(c).Text
		}
		return out
	case "binary_expression", "binary_operator":
		left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
		switch r.str(n.ChildByFieldName("operator")) {
		case "+":
			a, b := r.known(r.value(left), n), r.known(r.value(right), n)
			return Value{Text: a.Text + b.Text, Known: a.Known || b.Known, Call: -1}
		case "%":
			if a := r.value(left); a.Known {
				return text(verbs.ReplaceAllString(a.Text, "{}"))
			}
		case "||", "??": // a setting or its default
			if b := r.value(right); b.Known {
				return b
			}
			return r.value(left)
		}
	case "boolean_operator": // Python: a or b
		if b := r.value(n.ChildByFieldName("right")); b.Known {
			return b
		}
	case "identifier", "field_identifier", "scoped_identifier", "qualified_name", "shorthand_property_identifier", "property_identifier",
		"field_access", "member_expression", "attribute", "selector_expression", "member_access_expression":
		v := unknown()
		v.Ident = short(r.str(n), 200)
		return v
	case "subscript": // app.config["ORDERS_URL"]
		if m := setting.FindStringSubmatch(r.str(n)); m != nil {
			v := unknown()
			v.Ident = m[1]
			return v
		}
	case "array", "list", "tuple", "element_value_array_initializer", "array_initializer", "initializer_expression":
		v := unknown()
		for _, c := range children(n) {
			v.List = append(v.List, r.value(c))
		}
		return v
	case "array_creation_expression", "implicit_array_creation_expression", "composite_literal", "unary_expression", "reference_expression":
		for _, c := range children(n) {
			switch c.Kind() {
			case "array_initializer", "initializer_expression", "literal_value", "composite_literal":
				return r.value(c)
			}
		}
	case "object", "dictionary", "literal_value":
		v := unknown()
		v.Field = map[string]Value{}
		for _, c := range children(n) {
			key, value := c.ChildByFieldName("key"), c.ChildByFieldName("value")
			switch {
			case c.Kind() == "shorthand_property_identifier":
				v.Field[r.str(c)] = r.value(c)
			case c.Kind() == "keyed_element": // Go
				if cs := children(c); len(cs) == 2 {
					v.Field[r.str(cs[0])] = r.value(inner(cs[1]))
				}
			case c.Kind() == "literal_element":
				v.List = append(v.List, r.value(inner(c)))
			case key != nil && value != nil:
				v.Field[strings.Trim(r.str(key), `"'`)] = r.value(value)
			}
		}
		return v
	}
	if kind == "implicit_object_creation_expression" { // Address = new("http://orders")
		if args := child(n, "argument_list"); args != nil {
			if cs := children(args); len(cs) == 1 && cs[0].NamedChildCount() == 1 {
				if v := r.value(cs[0].NamedChild(0)); v.Known && strings.Contains(v.Text, "://") {
					return v
				}
			}
		}
	}
	if slices.Contains(r.l.calls, kind) {
		return r.made(n)
	}
	return unknown()
}

func inner(n *sitter.Node) *sitter.Node {
	if n.Kind() == "literal_element" {
		if cs := children(n); len(cs) == 1 {
			return cs[0]
		}
	}
	return n
}

// known replaces a name with its value in the same file.
func (r *reader) known(v Value, at *sitter.Node) Value {
	if v.Known || v.Ident == "" {
		return v
	}
	symbol := -1
	for i, s := range r.file.Symbols {
		if from := offset(at.StartByte()); s.From <= from && from < s.To {
			symbol = i
		}
	}
	if x, ok := r.file.Lookup(v.Ident, symbol, offset(at.StartByte())); ok && x.Known {
		return x
	}
	if s, ok := r.settings[v.Ident[strings.LastIndexByte(v.Ident, '.')+1:]]; ok {
		return text(s)
	}
	return v
}

// made is the value of a call. Some functions only put texts together.
func (r *reader) made(n *sitter.Node) Value {
	at := r.call(n, r.symbolAt(n), -1)
	c := r.file.Calls[at]
	v := Value{Text: "{}", Call: at}
	first := func() (Value, bool) {
		if len(c.Args.List) == 0 {
			return v, false
		}
		x := r.known(c.Args.List[0], n)
		return x, x.Known
	}
	if s, ok := r.settings[c.Name+"()"]; ok && (c.Receiver == "" || c.Receiver == "this") {
		v.Text, v.Known = s, true
		return v
	}
	switch c.Name {
	case "Sprintf", "format", "Format", "formatted":
		x, ok := first()
		if f := n.ChildByFieldName("function"); f != nil { // Python: "…".format()
			if o := f.ChildByFieldName("object"); o != nil && o.Kind() == "string" {
				x, ok = r.value(o), true
			}
		}
		if o := n.ChildByFieldName("object"); c.Name == "formatted" && o != nil { // Java
			x = r.value(o)
			ok = x.Known
		}
		if ok {
			args := c.Args.List
			if len(args) > 0 && args[0].Known && args[0].Text == x.Text {
				args = args[1:]
			}
			// The values are put in where they are known, such as the default of a host.
			i := 0
			v.Text = holes.ReplaceAllStringFunc(verbs.ReplaceAllString(x.Text, "{}"), func(string) string {
				i++
				if i <= len(args) {
					if a := r.known(args[i-1], n); a.Known && a.Text != "" {
						return a.Text
					}
				}
				return "{}"
			})
			v.Known = true
		}
	case "URL", "Uri", "URI", "create", "fromHttpUrl", "fromUriString", "encodeURI", "parse", "valueOf", "String", "TrimSuffix", "url":
		if x, ok := first(); ok {
			v.Text, v.Known = x.Text, true
		}
	case "concat", "path":
		// In JavaScript, a list has this function too.
		o := n.ChildByFieldName("object")
		if r.l.name != "java" || o == nil || c.Name == "path" && !strings.Contains(c.Receiver, "UriComponentsBuilder") {
			break
		}
		a := r.known(r.value(o), n)
		if b, _ := first(); a.Known || b.Known {
			v.Text, v.Known = a.Text+b.Text, true
		}
	case "build", "buildAndExpand", "encode", "queryParam", "queryParams", "toUri", "toUriString", "toString":
		// UriComponentsBuilder.fromUriString("…").build(id)
		if o := n.ChildByFieldName("object"); r.l.name == "java" && o != nil && strings.Contains(c.Receiver, "UriComponentsBuilder") {
			if x := r.value(o); x.Known {
				v.Text, v.Known = x.Text, true
			}
		}
	case "getenv", "get", "Getenv", "getOrDefault", "GetEnvironmentVariable", "env":
		// A setting with a default: getenv("ORDERS_URL", "http://orders").
		if strings.Contains(strings.ToLower(c.Receiver+c.Name), "env") && len(c.Args.List) == 2 {
			if x := c.Args.List[1]; x.Known {
				v.Text, v.Known = x.Text, true
			}
		}
	}
	return v
}

var (
	setting  = regexp.MustCompile(`^\S*config\[["'](\w+)["']\]$`)
	configs  = regexp.MustCompile(`config\[["'](\w+)["']\]\s*=\s*\(?\s*f?["'](https?://[^"']*|/[^"']*)["']`)
	injected = regexp.MustCompile(`@Value\(\s*"([^"]*)"\s*\)\s*(?:(?:private|public|protected|final|static)\s+)*String\s+(\w+)`)
	defaults = regexp.MustCompile(`\$\{[^{}:]*(?::([^{}]*))?\}`)
	builder  = regexp.MustCompile(`\b(\w*(?:[uU][rR][lLiI]|[eE]ndpoint|[tT]opic|[qQ]ueue)\w*)\s*\([^(){}]*\)[^;{}()]*\{`)
	built    = regexp.MustCompile(`"(https?://[^"\s]*)"((?:\s*,\s*\w+)*)|\breturn "([^"\s]+)"`)
)

// findSettings looks for addresses and names that are set in one place and used
// in another, also further up: injected settings, the configuration of an
// application, and small functions that only build an address.
func findSettings(lang, s string) map[string]string {
	out := map[string]string{}
	switch lang {
	case "python":
		for _, m := range configs.FindAllStringSubmatch(s, -1) {
			out[m[1]] = holes.ReplaceAllString(m[2], "{}")
		}
	case "java":
		for _, m := range injected.FindAllStringSubmatch(s, -1) {
			out[m[2]] = defaults.ReplaceAllStringFunc(m[1], func(x string) string {
				if d := defaults.FindStringSubmatch(x); d[1] != "" {
					return d[1]
				}
				return "{}"
			})
		}
	}
	if lang == "python" {
		return out
	}
	for _, m := range builder.FindAllStringSubmatchIndex(s, -1) {
		body := s[m[1]:min(len(s), m[1]+800)]
		if i := strings.Index(body, "\n}"); i >= 0 {
			body = body[:i]
		}
		if all := built.FindAllStringSubmatch(body, -1); all != nil {
			last := all[len(all)-1]
			name := s[m[2]:m[3]]
			if _, ok := out[name+"()"]; !ok {
				args := strings.Split(last[2], ",")
				i := 0
				out[name+"()"] = holes.ReplaceAllStringFunc(verbs.ReplaceAllString(last[1]+last[3], "{}"), func(string) string {
					if i++; i < len(args) { // the first part is what stands before the first comma
						if v := out[strings.TrimSpace(args[i])]; v != "" {
							return v
						}
					}
					return "{}"
				})
			}
		}
	}
	return out
}

func (r *reader) symbolAt(n *sitter.Node) int {
	symbol, from := -1, offset(n.StartByte())
	for i, s := range r.file.Symbols {
		if s.From <= from && from < s.To {
			symbol = i
		}
	}
	return symbol
}

// literal reads a string. What is put in at run time becomes {}.
func (r *reader) literal(n *sitter.Node) Value {
	cs := children(n)
	if len(cs) == 0 {
		s := r.str(n)
		if u, err := strconv.Unquote(s); err == nil {
			return text(u)
		}
		return text(strings.Trim(s, "`\"'@$"))
	}
	var b strings.Builder
	last := -1
	for _, c := range cs {
		switch k := c.Kind(); {
		case k == "interpolation" || k == "template_substitution":
			// Template strings of some grammars have no node for the text between.
			if last >= 0 && offset(c.StartByte()) > last {
				b.Write(r.text[last:c.StartByte()])
			}
			if v := r.hole(c); v != "" {
				b.WriteString(v)
			} else {
				b.WriteString("{}")
			}
		case strings.Contains(k, "start") || strings.Contains(k, "end"):
			last = -1
			continue
		default:
			b.WriteString(r.str(c))
		}
		last = offset(c.EndByte())
	}
	return text(strings.TrimPrefix(b.String(), `"`))
}

// hole is the value of ${NAME} if the file says what it is.
func (r *reader) hole(n *sitter.Node) string {
	cs := slices.DeleteFunc(children(n), func(c *sitter.Node) bool { return strings.Contains(c.Kind(), "brace") })
	if len(cs) != 1 {
		return ""
	}
	if v := r.known(r.value(cs[0]), n); v.Known {
		return v.Text
	}
	return ""
}
