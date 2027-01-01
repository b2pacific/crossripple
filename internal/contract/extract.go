package contract

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

var inName = regexp.MustCompile(`(?i)^(?:http|map|do|try)?_?(get|post|put|delete|patch|head|options)`)

// Consts are the constants of a repository by their names.
type Consts map[string][]source.Const

// find looks up a name such as Topics.PAID. If more constants have the name,
// the owner decides.
func (cs Consts) find(name string) (string, bool) {
	owner, last := cut(name)
	_, owner = cut(owner)
	var text string
	found := false
	for _, c := range cs[last] {
		if c.Owner == owner {
			return c.Value, true
		}
		if found && c.Value != text {
			return "", false
		}
		text, found = c.Value, true
	}
	return text, found
}

// Extract finds the links in a file.
func (rs Rules) Extract(f *source.File, consts Consts) []Link {
	f.Outside = consts.find
	known := imports(f)
	var out []Link
	add := func(l Link, r *Rule, line, symbol int) {
		l.Rule, l.Line = r.ID, line
		if symbol >= 0 && l.Symbol == "" {
			l.Symbol = f.Symbols[symbol].Full
		}
		same := func(x Link) bool { return x.Kind == l.Kind && x.Role == l.Role && x.Key == l.Key && x.Line == l.Line }
		if !slices.ContainsFunc(out, same) {
			out = append(out, l)
		}
	}
	for _, r := range rs {
		if len(r.Languages) > 0 && !slices.Contains(r.Languages, f.Lang) {
			continue
		}
		if len(r.Needs) > 0 && !slices.ContainsFunc(r.Needs, func(s string) bool { return strings.Contains(f.Text, s) }) {
			continue
		}
		if slices.ContainsFunc(r.Without, func(s string) bool { return strings.Contains(f.Text, s) }) {
			continue
		}
		if len(r.Annotation) > 0 {
			for i, s := range f.Symbols {
				if s.Kind == source.Class || !r.fits(f, i) {
					continue
				}
				for _, a := range s.Annotations {
					recv, last := cut(a.Name)
					if !matches(r.Annotation, last) || !r.receiver.MatchString(recv) || annotated(s, r.Unless) != nil {
						continue
					}
					resolve := resolver(f, i, s.From)
					host, front := r.service(f, i)
					if f.Lang == "csharp" {
						resolve = tokens(f, i, resolve)
					}
					before := r.classes(f, i)
					if g := r.group(f, recv, -1, i, s.From, 0); g != "" {
						before = []string{g}
					}
					if r.mountable(f) {
						own := ""
						if len(before) == 1 {
							own = before[0]
						}
						if all := consts.mounted(f, recv, i, own); all != nil {
							before = all
						}
					}
					if front != "" {
						if len(before) == 0 {
							before = []string{""}
						}
						for i, b := range before {
							before[i] = join(front, b)
						}
					}
					from := []source.Args{a.Args}
					if _, ok := pick(a.Args, r.Path, resolve); !ok { // [HttpGet] [Route("{id}")]
						if b := annotated(s, r.Beside); b != nil {
							from = b
						}
					}
					for _, args := range from {
						for _, l := range r.links(args, last, recv, "", before, resolve) {
							if l.Host == "" {
								l.Host = host
							}
							add(l, r, a.Line, i)
						}
					}
				}
			}
			continue
		}
		for _, c := range f.Literals {
			if !matches(r.Literal, c.Name) {
				continue
			}
			for _, l := range r.links(c.Args, c.Name, "", "", nil, resolver(f, c.Symbol, c.At())) {
				add(l, r, c.Line, c.Symbol)
			}
		}
		for at, c := range f.Calls {
			if !matches(r.Call, c.Name) {
				continue
			}
			before := r.group(f, c.Receiver, c.On, c.Symbol, c.At(), 0)
			if before == "" {
				before = r.base(f, known, consts, c)
			}
			if before == "" && !r.receiver.MatchString(c.Receiver) {
				continue
			}
			for in := c.Inside; in >= 0; in = f.Calls[in].Inside { // r.Route("/a", func(r) { r.Get("/b") })
				if o := f.Calls[in]; matches(r.Group, o.Name) {
					if v, ok := pick(o.Args, r.GroupPath, resolver(f, o.Symbol, o.At())); ok {
						before = join(join(r.group(f, o.Receiver, o.On, o.Symbol, o.At(), 0), v.Text), before)
					}
				}
			}
			var mounted []string
			if r.mountable(f) {
				mounted = consts.mounted(f, c.Receiver, c.Symbol, "")
			}
			for _, l := range r.links(c.Args, c.Name, c.Receiver, before, mounted, resolver(f, c.Symbol, c.At())) {
				if n := len(c.Args.List); r.Handler && n > 0 {
					l.Symbol = handler(f, c.Args.List[n-1])
					if i := slices.IndexFunc(f.Symbols, func(s source.Symbol) bool { return s.Of == at }); i >= 0 {
						l.Symbol = f.Symbols[i].Full // a function without a name
					}
				}
				add(l, r, c.Line, c.Symbol)
			}
		}
	}
	for _, l := range slices.Concat(grpcLinks(f), dubboLinks(f), fileRoutes(f), generated(f), addresses(f, out)) {
		same := func(x Link) bool {
			return x.Kind == l.Kind && x.Role == l.Role && x.Key == l.Key && x.Symbol == l.Symbol && x.Host == l.Host
		}
		if !slices.ContainsFunc(out, same) {
			out = append(out, l)
		}
	}
	return slices.Concat(out, rs.springTypes(f), javaVariables(f), streamCode(f), zuulProxies(f), gatewayCode(f), aspireHost(f), netSettingUses(f))
}

// annotated are the arguments of the annotations of a symbol with these names.
func annotated(s source.Symbol, names []string) (out []source.Args) {
	for _, a := range s.Annotations {
		if _, last := cut(a.Name); matches(names, last) {
			out = append(out, a.Args)
		}
	}
	return out
}

// tokens puts in the names that ASP.NET knows for [controller] and [action].
func tokens(f *source.File, symbol int, resolve func(source.Value) source.Value) func(source.Value) source.Value {
	controller := ""
	if p := f.Symbols[symbol].Parent; p >= 0 {
		controller = strings.ToLower(strings.TrimSuffix(f.Symbols[p].Name, "Controller"))
	}
	names := strings.NewReplacer("[controller]", controller, "[action]", strings.ToLower(f.Symbols[symbol].Name))
	return func(v source.Value) source.Value {
		v = resolve(v)
		v.Text = names.Replace(v.Text)
		return v
	}
}

// handler is the name of the function that is given to a router.
func handler(f *source.File, v source.Value) string {
	if v.Ident == "" && v.Call >= 0 { // wrap(handler)
		if a := f.Calls[v.Call].Args.List; len(a) > 0 {
			return handler(f, a[len(a)-1])
		}
		return f.Calls[v.Call].Name // s.handleOrders()
	}
	_, last := cut(v.Ident)
	for _, s := range f.Symbols {
		if s.Name == last {
			return s.Full
		}
	}
	return last
}

func cut(name string) (receiver, last string) {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}

func resolver(f *source.File, symbol, at int) func(source.Value) source.Value {
	return func(v source.Value) source.Value {
		for range 3 {
			if v.Known || v.List != nil || v.Field != nil || v.Ident == "" {
				break
			}
			x, ok := f.Lookup(v.Ident, symbol, at)
			if !ok || x.Ident == v.Ident {
				if f.Outside != nil {
					if text, ok := f.Outside(v.Ident); ok {
						return source.Value{Known: true, Text: text, Call: -1}
					}
				}
				break
			}
			if !x.Known && x.List == nil && x.Field == nil && x.Ident == "" {
				break
			}
			v = x
		}
		return v
	}
}

func (r *Rule) links(a source.Args, name, receiver, before string, classes []string, resolve func(source.Value) source.Value) []Link {
	v, ok := pick(a, r.Path, resolve)
	texts := []string{}
	switch {
	case ok && v.List != nil:
		for _, x := range v.List {
			if x = resolve(x); x.Known {
				texts = append(texts, x.Text)
			}
		}
	case ok && v.Known:
		texts = append(texts, v.Text)
	case r.Default != nil && (!ok || len(r.Call) > 0 && before != ""): // router.route("/a").get(handler)
		texts = append(texts, *r.Default)
	}
	if len(classes) == 0 {
		classes = []string{""}
	}
	var out []Link
	for _, t := range texts {
		if r.Kind == Topic {
			if l, ok := topicLink(r.Role, t); ok {
				out = append(out, l)
			}
			continue
		}
		for _, m := range r.methods(a, name, receiver, &t, resolve) {
			if r.Role == Uses && !strings.Contains(t, "/") && before == "" && (len(r.Annotation) == 0 || t == "" && classes[0] == "") {
				continue // a key or a word, not a path
			}
			for i, c := range classes {
				if rest := strings.TrimPrefix(t, "~"); r.Rooted && strings.HasPrefix(rest, "/") {
					if c, t = "", rest; i > 0 {
						break
					}
				}
				full := join(c, join(before, t))
				if l, ok := httpLink(r.Role, m, full); ok {
					out = append(out, l)
				}
			}
		}
	}
	return out
}

func (r *Rule) methods(a source.Args, name, receiver string, text *string, resolve func(source.Value) source.Value) []string {
	for _, w := range r.Method {
		switch {
		case w == "=GET?": // GET, unless there are options that cannot be read
			if len(a.List) > 1 && resolve(a.List[1]).Field == nil {
				return []string{"ANY"}
			}
			return []string{"GET"}
		case strings.HasPrefix(w, "="):
			return []string{w[1:]}
		case w == "name":
			if m := inName.FindStringSubmatch(name); m != nil {
				return []string{m[1]}
			}
		case w == "receiver":
			all := regexp.MustCompile(`(?i)\.(get|post|put|delete|patch|head)\(\)`).FindAllStringSubmatch(receiver, -1)
			if len(all) > 0 {
				return []string{all[len(all)-1][1]}
			}
		case w == "path": // "GET /orders"
			if m, p, ok := strings.Cut(*text, " "); ok && methods[strings.ToUpper(m)] {
				*text = strings.TrimSpace(p)
				return []string{m}
			}
		default:
			if v, ok := pick(a, []string{w}, resolve); ok {
				var out []string
				for _, x := range append(v.List, v) {
					t := x.Text
					if !x.Known {
						t = x.Ident
					}
					if m := Method(t); m != "ANY" {
						out = append(out, m)
					}
				}
				if len(out) > 0 {
					return out
				}
			}
		}
	}
	return []string{"ANY"}
}

func join(a, b string) string {
	if a == "" || strings.Contains(b, "://") {
		return b
	}
	if b == "" {
		return a
	}
	return strings.TrimSuffix(a, "/") + "/" + strings.TrimPrefix(b, "/")
}

// classes finds the first parts of the path in the annotations of the class.
func (r *Rule) classes(f *source.File, symbol int) []string {
	if len(r.Class) == 0 {
		return nil
	}
	for p := f.Symbols[symbol].Parent; p >= 0; p = f.Symbols[p].Parent {
		for _, a := range f.Symbols[p].Annotations {
			if _, last := cut(a.Name); matches(r.Class, last) {
				v, ok := pick(a.Args, r.Path, resolver(f, p, f.Symbols[p].From))
				if !ok {
					continue
				}
				var out []string
				for _, x := range append(slices.Clone(v.List), v) {
					if x.Known {
						class := strings.TrimSuffix(f.Symbols[p].Name, "Controller")
						t := strings.NewReplacer("[controller]", strings.ToLower(class), "[action]", strings.ToLower(f.Symbols[symbol].Name)).Replace(x.Text)
						out = append(out, t)
					}
				}
				return out
			}
		}
		if f.Lang == "java" && f.Symbols[p].Kind == source.Class {
			break // Spring does not look at the class around it
		}
	}
	return nil
}

// fits says whether the class around a function has the right annotations.
func (r *Rule) fits(f *source.File, symbol int) bool {
	p := f.Symbols[symbol].Parent
	for p >= 0 && f.Symbols[p].Kind != source.Class {
		p = f.Symbols[p].Parent
	}
	has := func(names []string) bool { return p >= 0 && annotated(f.Symbols[p], names) != nil }
	return (len(r.Inside) == 0 || has(r.Inside)) && !has(r.Outside)
}

// service is the name in an annotation such as FeignClient("orders"), and the path
// that it puts in front.
func (r *Rule) service(f *source.File, symbol int) (host, front string) {
	for p := symbol; p >= 0; p = f.Symbols[p].Parent {
		for _, a := range f.Symbols[p].Annotations {
			_, last := cut(a.Name)
			if !matches(r.Service, last) {
				continue
			}
			resolve := resolver(f, p, f.Symbols[p].From)
			if v, ok := pick(a.Args, []string{"name", "value", "0"}, resolve); ok && name.MatchString(v.Text) {
				host = v.Text
			}
			if v, ok := pick(a.Args, []string{"path"}, resolve); ok && v.Known {
				front = v.Text
			}
			return host, front
		}
	}
	return "", ""
}

// group follows a router back to where it was made: v1 := r.Group("/v1").
func (r *Rule) group(f *source.File, receiver string, on, symbol, at, depth int) string {
	if len(r.Group) == 0 || depth > 5 {
		return ""
	}
	if on < 0 && receiver != "" {
		if v, ok := f.Lookup(receiver, symbol, at); ok {
			if v.Call < 0 || v.Call >= len(f.Calls) {
				return ""
			}
			on = v.Call
		}
	}
	if on < 0 {
		return ""
	}
	c := f.Calls[on]
	before := ""
	if c.Receiver != receiver {
		before = r.group(f, c.Receiver, c.On, c.Symbol, c.At(), depth+1)
	}
	if matches(r.Group, c.Name) {
		if v, ok := pick(c.Args, r.GroupPath, resolver(f, c.Symbol, c.At())); ok && v.Known {
			return join(before, v.Text)
		}
	}
	return before
}

var (
	verb  = regexp.MustCompile(`['"](GET|POST|PUT|PATCH|DELETE)['"]`)
	group = regexp.MustCompile(`^\(.*\)$|^@`)
)

// fileRoutes finds the endpoints of Next.js, where the path of a file is the
// path of the endpoint.
func fileRoutes(f *source.File) []Link {
	if f.Lang != "javascript" && f.Lang != "typescript" {
		return nil
	}
	p := "/" + strings.TrimSuffix(f.Path, path.Ext(f.Path))
	var out []Link
	add := func(route, method, symbol string, line int) {
		var parts []string
		for s := range strings.SplitSeq(route, "/") {
			if s != "" && !group.MatchString(s) {
				if strings.HasPrefix(s, "[") {
					s = "{}"
				}
				parts = append(parts, s)
			}
		}
		if l, ok := httpLink(Provides, method, "/"+strings.Join(parts, "/")); ok {
			l.Symbol, l.Line, l.Rule = symbol, line, "nextjs"
			out = append(out, l)
		}
	}
	if i := strings.LastIndex(p, "/pages/api/"); i >= 0 && strings.Contains(f.Text, "export default") {
		route := strings.TrimSuffix(p[i+len("/pages"):], "/index")
		symbol, line := "", 1
		for _, s := range f.Symbols {
			if s.Parent < 0 && (symbol == "" || strings.EqualFold(s.Name, "handler")) {
				symbol, line = s.Full, s.Start
			}
		}
		var seen []string
		for _, m := range verb.FindAllStringSubmatch(f.Text, -1) {
			if !slices.Contains(seen, m[1]) {
				seen = append(seen, m[1])
				add(route, m[1], symbol, line)
			}
		}
		if len(seen) == 0 {
			add(route, "", symbol, line)
		}
	}
	if route, ok := strings.CutSuffix(p, "/route"); ok {
		if i := strings.LastIndex(route, "/app/"); i >= 0 {
			for _, s := range f.Symbols {
				if s.Parent < 0 && methods[s.Name] {
					add(route[i+len("/app"):], s.Name, s.Full, s.Start)
				}
			}
		}
	}
	return out
}

// addresses finds the addresses of other programs that no rule used. They go to
// a client that is made in another place.
func addresses(f *source.File, have []Link) []Link {
	var out []Link
	add := func(name string, v source.Value, line, symbol int) {
		if !v.Known || !webAddress.MatchString(v.Text) {
			return
		}
		l, _ := httpLink(Uses, "", v.Text)
		if m := ownAddress.FindStringSubmatch(v.Text); m != nil && ownName.MatchString(name) {
			l.Host = "localhost:" + m[1] // the settings of the other one can have this port
		}
		if l.Host == "" || l.Host == "localhost" || slices.ContainsFunc(slices.Concat(have, out), func(x Link) bool { return x.Host == l.Host }) {
			return
		}
		l.Rule, l.Line = Address, line
		if symbol >= 0 {
			l.Symbol = f.Symbols[symbol].Full
		}
		out = append(out, l)
	}
	// A path below a base that is not known, given to something as its "url". It
	// counts only if there is such an endpoint.
	path := func(name string, v source.Value, line, symbol int) {
		if !v.Known || !strings.HasPrefix(v.Text, "{}/") && !strings.HasPrefix(v.Text, "http://{}/") || !urlName.MatchString(name) {
			return
		}
		l, ok := httpLink(Uses, "", v.Text)
		if !ok || slices.ContainsFunc(slices.Concat(have, out), func(x Link) bool { return x.Path == l.Path }) {
			return
		}
		l.Rule, l.Line = Address, line
		if symbol >= 0 {
			l.Symbol = f.Symbols[symbol].Full
		}
		out = append(out, l)
	}
	for _, v := range f.Vars {
		line := 1
		if v.Symbol >= 0 {
			line = f.Symbols[v.Symbol].Start
		}
		add(v.Name, v.Value, line, v.Symbol)
		path(v.Name, v.Value, line, v.Symbol)
	}
	for _, c := range f.Calls {
		for _, v := range c.Args.List {
			add("", v, c.Line, c.Symbol)
		}
		for k, v := range c.Args.Named {
			add(k, v, c.Line, c.Symbol)
			path(k, v, c.Line, c.Symbol)
		}
	}
	return out
}

// webAddress also fits https+http://orders, where .NET takes what there is.
var webAddress = regexp.MustCompile(`^(?:https?\+)?https?://`)

// An address on the own computer counts only for a client. Others are often there
// to send people back, or to allow requests from a page.
var (
	ownAddress = regexp.MustCompile(`^https?://(?:localhost|127\.0\.0\.1):(\d+)`)
	ownName    = regexp.MustCompile(`(?i)(^|[._])(authority|address|(base|api|gateway|service)_?(address|url|uri))$`)
)

var urlName = regexp.MustCompile(`(?i)(url|uri|endpoint)$`)

// Address is the rule of a use for which only the address is known.
const Address = "address"

var (
	kiotaPath   = regexp.MustCompile(`"\{\+baseurl\}(/[^"]*?)(?:\{[?&][^"]*)?"`)
	kiotaMethod = regexp.MustCompile(`\bHttpMethod\.(GET|POST|PUT|PATCH|DELETE|Get|Post|Put|Patch|Delete)\b|\bMethod\.(GET|POST|PUT|PATCH|DELETE)\b`)
)

// generated finds the requests in clients that a program made from an OpenAPI
// file. They describe a request in an object, or have a template of the path.
func generated(f *source.File) []Link {
	var out []Link
	if strings.Contains(f.Text, "{+baseurl}") {
		m := kiotaPath.FindStringSubmatchIndex(f.Text)
		if m == nil {
			return nil
		}
		class := -1
		for i, s := range f.Symbols {
			if s.Kind == source.Class {
				class = i
				break
			}
		}
		for _, v := range kiotaMethod.FindAllStringSubmatch(f.Text, -1) {
			if l, ok := httpLink(Uses, v[1]+v[2], f.Text[m[2]:m[3]]); ok {
				l.Open, l.Rule, l.Line = true, "kiota", 1+strings.Count(f.Text[:m[2]], "\n")
				if class >= 0 {
					l.Symbol = f.Symbols[class].Full
				}
				out = append(out, l)
			}
		}
		return out
	}
	if f.Lang != "javascript" && f.Lang != "typescript" {
		return nil
	}
	object := func(v source.Value, line, symbol int) {
		method, ok := v.Field["method"]
		_, server := v.Field["handler"] // a route of fastify or hapi
		if !ok || server || !methods[strings.ToUpper(method.Text)] {
			return
		}
		for _, k := range []string{"url", "uri"} {
			u, ok := v.Field[k]
			if !ok || !u.Known {
				continue
			}
			if l, ok := httpLink(Uses, method.Text, u.Text); ok {
				l.Rule, l.Line = "request-object", line
				if symbol >= 0 {
					l.Symbol = f.Symbols[symbol].Full
				}
				out = append(out, l)
			}
		}
	}
	for _, c := range f.Calls {
		for _, v := range c.Args.List {
			object(v, c.Line, c.Symbol)
		}
	}
	for _, v := range f.Vars {
		if v.Symbol >= 0 {
			object(v.Value, f.Symbols[v.Symbol].Start, v.Symbol)
		}
	}
	return out
}
