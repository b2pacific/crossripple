package contract

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

// A router is often made in one file and gets the first part of its path in
// another one, and a client is made in one file and used in others. What a file
// says about others is kept with the constants, under names that no code has.
const (
	mountName  = "mount "  // then the module of the router
	clientName = "client " // then the module and the name of the client
)

// A mount puts a router below a path.
type mount struct {
	parent string // the module and the name of the router above
	own    string // the path that the router above got when it was made
	name   string // of the router; "" for what the module exports as a whole
	path   string // "=NAME" if only another file knows it
	// instead says that the path replaces the one that the router was made with.
	instead bool
}

func (m mount) value() string {
	how := "+"
	if m.instead {
		how = "="
	}
	return strings.Join([]string{how, m.name, m.own, m.path}, "\t")
}

func mountOf(c source.Const) (m mount, ok bool) {
	p := strings.SplitN(c.Value, "\t", 4)
	if len(p) != 4 {
		return m, false
	}
	return mount{parent: c.Owner, instead: p[0] == "=", name: p[1], own: p[2], path: p[3]}, true
}

// module is the name under which other files import a file.
func module(file string) string {
	file = "/" + strings.TrimSuffix(file, path.Ext(file))
	for _, whole := range []string{"/index", "/__init__"} {
		file = strings.TrimSuffix(file, whole)
	}
	return file
}

// An imported name is something of another file.
type imported struct {
	modules []string // where it can be
	name    string   // "" for the module as a whole, or for its default
}

var (
	jsImport  = regexp.MustCompile(`\bimport\s+(?:type\s+)?([\w$]+)?\s*,?\s*(?:\{([^}]*)\}|\*\s+as\s+([\w$]+))?\s*from\s*['"]([^'"]+)['"]`)
	jsRequire = regexp.MustCompile(`\b(?:const|let|var)\s+(?:([\w$]+)|\{([^}]*)\})\s*=\s*require\(\s*['"]([^'"]+)['"]\s*\)(?:\.([\w$]+))?`)
	pyFrom    = regexp.MustCompile(`(?m)^[ \t]*from[ \t]+(\.*)([\w.]*)[ \t]+import[ \t]+(?:\(([^)]*)\)|([^\n#(]+))`)
	pyImport  = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+([\w.]+)(?:[ \t]+as[ \t]+(\w+))?[ \t]*(?:#.*)?$`)
	pyComment = regexp.MustCompile(`#[^\n]*`)
	exported  = regexp.MustCompile(`(?m)(?:\bmodule\.exports\s*=|\bexport\s+default)\s+([\w$]+)\s*;?\s*$|\bexport\s*\{[^}]*?([\w$]+)\s+as\s+default\b`)
	firstName = regexp.MustCompile(`^(?:this\.|self\.)?([\w$]+)`)
)

// below are the places where a module can be that is named from a folder above
// the file. Which folder that is, only the configuration says.
func below(file, name string) []string {
	var out []string
	for d := path.Dir("/" + file); ; d = path.Dir(d) {
		out = append(out, path.Join(d, name))
		if d == "/" {
			return out
		}
	}
}

func jsModules(file, from string) []string {
	if e := path.Ext(from); slices.Contains([]string{".js", ".ts", ".mjs", ".cjs", ".mts", ".cts", ".jsx", ".tsx"}, e) {
		from = strings.TrimSuffix(from, e)
	}
	var out []string
	switch {
	case strings.HasPrefix(from, "."):
		out = []string{path.Join(path.Dir("/"+file), from)}
	case strings.HasPrefix(from, "@/") || strings.HasPrefix(from, "~/"):
		out = append(below(file, from[2:]), below(file, "src/"+from[2:])...)
	}
	for i := range out {
		if out[i] = strings.TrimSuffix(out[i], "/index"); out[i] == "" {
			out[i] = "/"
		}
	}
	return out
}

func pyModules(file, dots, name string) []string {
	name = strings.ReplaceAll(name, ".", "/")
	if dots == "" {
		return below(file, name)
	}
	d := path.Dir("/" + file)
	for range len(dots) - 1 {
		d = path.Dir(d)
	}
	return []string{path.Join(d, name)}
}

// each reads "a, b as c" and "a, b: c".
func each(list string, do func(name, as string)) {
	for s := range strings.SplitSeq(list, ",") {
		w := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(s), "type "), ":", " as "))
		switch {
		case len(w) == 1:
			do(w[0], w[0])
		case len(w) == 3 && w[1] == "as":
			do(w[0], w[2])
		}
	}
}

// imports are the names that a file has from other files of the repository.
func imports(f *source.File) map[string]imported {
	out := map[string]imported{}
	switch f.Lang {
	case "javascript", "typescript":
		for _, m := range jsImport.FindAllStringSubmatch(f.Text, -1) {
			from := jsModules(f.Path, m[4])
			if from == nil {
				continue
			}
			each(m[2], func(name, as string) {
				if name == "default" {
					name = ""
				}
				out[as] = imported{from, name}
			})
			for _, whole := range []string{m[1], m[3]} {
				if whole != "" {
					out[whole] = imported{from, ""}
				}
			}
		}
		for _, m := range jsRequire.FindAllStringSubmatch(f.Text, -1) {
			if from := jsModules(f.Path, m[3]); from != nil {
				each(m[2], func(name, as string) { out[as] = imported{from, name} })
				if m[1] != "" {
					out[m[1]] = imported{from, strings.TrimSuffix(m[4], "default")}
				}
			}
		}
	case "python":
		for _, m := range pyFrom.FindAllStringSubmatch(f.Text, -1) {
			from := pyModules(f.Path, m[1], m[2])
			each(pyComment.ReplaceAllString(m[3], "")+m[4], func(name, as string) { out[as] = imported{from, name} })
		}
		for _, m := range pyImport.FindAllStringSubmatch(f.Text, -1) {
			as := m[2]
			if as == "" {
				as = m[1]
			}
			out[as] = imported{pyModules(f.Path, "", m[1]), ""}
		}
	}
	return out
}

// origin says where the thing is made that a file calls by a name.
func origin(f *source.File, known map[string]imported, name string) imported {
	name = strings.TrimPrefix(strings.TrimPrefix(name, "this."), "self.")
	if i, ok := known[name]; ok {
		return i
	}
	owner, last := cut(name)
	i, ok := known[owner]
	switch {
	case owner == "" || !ok:
		return imported{[]string{module(f.Path)}, last}
	case i.name == "": // orders.router, of a whole module
		return imported{i.modules, last}
	}
	// "from routers import orders": orders is a module here.
	var in []string
	for _, m := range i.modules {
		in = append(in, path.Join(m, i.name))
	}
	return imported{in, last}
}

func first(name string) string {
	if m := firstName.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

// Shared lists what a file says about routers and clients that other files make
// or use.
func (rs Rules) Shared(f *source.File) []source.Const {
	var out []source.Const
	if f.Lang != "javascript" && f.Lang != "typescript" && f.Lang != "python" {
		return nil
	}
	known := imports(f)
	for _, c := range f.Calls {
		out = append(out, rs.mounts(f, known, c)...)
	}
	whole := ""
	if m := exported.FindStringSubmatch(f.Text); m != nil {
		whole = m[1] + m[2]
	}
	seen := map[string]bool{}
	for _, v := range f.Vars {
		if v.Value.Call < 0 || v.Value.Call >= len(f.Calls) || seen[v.Name] {
			continue
		}
		if base := rs.address(f, v.Value.Call); base != "" {
			seen[v.Name] = true
			out = append(out, source.Const{Name: clientName + module(f.Path) + "#" + v.Name, Value: base})
			if v.Name == whole {
				out = append(out, source.Const{Name: clientName + module(f.Path) + "#", Value: base})
			}
		}
	}
	if whole == "" && (strings.Contains(f.Text, "export default") || strings.Contains(f.Text, "module.exports")) {
		for i := range f.Calls { // export default axios.create({ … })
			made := slices.ContainsFunc(f.Vars, func(v source.Var) bool { return v.Value.Call == i })
			if base := rs.address(f, i); base != "" && !made && f.Calls[i].Symbol < 0 {
				return append(out, source.Const{Name: clientName + module(f.Path) + "#", Value: base})
			}
		}
	}
	return out
}

// address is the one that a client was made with.
func (rs Rules) address(f *source.File, call int) string {
	for _, r := range rs {
		if len(r.Base) > 0 && (len(r.Languages) == 0 || slices.Contains(r.Languages, f.Lang)) {
			if base := r.made(f, call); base != "" {
				return base
			}
		}
	}
	return ""
}

func (r *Rule) made(f *source.File, call int) string {
	c := f.Calls[call]
	v, ok := pick(c.Args, r.Base, resolver(f, c.Symbol, c.At()))
	switch {
	case !ok:
		return ""
	case v.Known:
		return v.Text
	}
	return "{}" // there is one, but it is not known
}

// base is the address of the client that makes a call, which can come from
// another file.
func (r *Rule) base(f *source.File, known map[string]imported, consts Consts, c source.Call) string {
	if len(r.Base) == 0 {
		return ""
	}
	on := c.On
	if on < 0 && c.Receiver != "" {
		if v, ok := f.Lookup(c.Receiver, c.Symbol, c.At()); ok {
			on = v.Call
		}
	}
	if on >= 0 && on < len(f.Calls) {
		return r.made(f, on)
	}
	from := origin(f, known, c.Receiver)
	for _, m := range from.modules {
		if all := consts[clientName+m+"#"+from.name]; m != module(f.Path) && len(all) > 0 {
			return all[0].Value
		}
	}
	return ""
}

func (rs Rules) mounts(f *source.File, known map[string]imported, c source.Call) []source.Const {
	var routers, paths []source.Value
	instead := false
	resolve := resolver(f, c.Symbol, c.At())
	args := c.Args.List
	switch {
	case f.Lang != "python" && c.Name == "use" && len(args) > 0: // app.use("/orders", auth, orders)
		at := resolve(args[0])
		switch {
		case at.Known:
			paths, routers = []source.Value{at}, args[1:]
		case at.List != nil:
			paths, routers = at.List, args[1:]
		default:
			routers = args
		}
	case f.Lang == "python" && (c.Name == "include_router" || c.Name == "register_blueprint"):
		names := []string{"0", "router"}
		field := "prefix"
		if c.Name == "register_blueprint" {
			names, field = []string{"0", "blueprint"}, "url_prefix"
		}
		v, ok := pick(c.Args, names, func(v source.Value) source.Value { return v })
		if !ok {
			return nil
		}
		routers = []source.Value{v}
		if p, ok := c.Args.Named[field]; ok {
			// The path of a blueprint counts only if it gets no other one.
			paths, instead = []source.Value{resolve(p)}, c.Name == "register_blueprint" && p.Ident != "None"
		}
	default:
		return nil
	}
	if len(paths) == 0 {
		paths = []source.Value{{Known: true}}
	}
	above := first(c.Receiver)
	if above == "" {
		return nil
	}
	own := ""
	for _, r := range rs {
		if own == "" && r.mountable(f) {
			own = r.group(f, c.Receiver, c.On, c.Symbol, c.At(), 0)
		}
	}
	var out []source.Const
	for _, v := range routers {
		var from imported
		switch {
		case v.Ident != "":
			from = origin(f, known, v.Ident)
		case v.Call >= 0 && v.Call < len(f.Calls):
			made := f.Calls[v.Call]
			if made.Name == "require" && len(made.Args.List) == 1 {
				from.modules = jsModules(f.Path, made.Args.List[0].Text)
			} else if from = origin(f, known, strings.TrimPrefix(made.Receiver+"."+made.Name, ".")); len(from.modules) == 1 && from.modules[0] == module(f.Path) && made.Receiver != "" {
				continue // express.json()
			}
		}
		for _, p := range paths {
			m := mount{own: own, name: from.name, path: p.Text, instead: instead}
			if !p.Known {
				if m.path = "{}"; p.Ident != "" {
					m.path = "=" + p.Ident
				}
			}
			for _, to := range from.modules {
				out = append(out, source.Const{Owner: module(f.Path) + "#" + above, Name: mountName + to, Value: m.value()})
			}
		}
	}
	return out
}

// mountable says whether a rule is for routers that another file can mount.
func (r *Rule) mountable(f *source.File) bool {
	return r.Role == Provides && len(r.Group) > 0 && f.Lang != "go" && slices.Contains(r.Languages, f.Lang)
}

// prefixes are the paths that a router has in front. own is the one that it was
// made with. It returns nil if no file mounts the router.
func (cs Consts) prefixes(router, own string, fits func(name string) bool, depth int) []string {
	at, _, _ := strings.Cut(router, "#")
	var out []string
	if depth > 5 {
		return nil
	}
	for _, c := range cs[mountName+at] {
		m, ok := mountOf(c)
		if !ok || !fits(m.name) || m.parent == router {
			continue
		}
		above := cs.above(m, depth)
		p := m.path
		if name, ok := strings.CutPrefix(p, "="); ok {
			if p, ok = cs.find(name); !ok {
				p = "{}"
			}
		}
		for _, a := range above {
			full := join(a, p)
			if !m.instead {
				full = join(full, own)
			}
			if !slices.Contains(out, full) && len(out) < 20 {
				out = append(out, full)
			}
		}
	}
	return out
}

func (cs Consts) above(m mount, depth int) []string {
	_, name, _ := strings.Cut(m.parent, "#")
	// Only the name is known here, so a default export fits if it is the same.
	all := cs.prefixes(m.parent, m.own, func(s string) bool { return s == name || s == "" }, depth+1)
	if all == nil {
		return []string{m.own}
	}
	return all
}

// mounted are the paths in front of an endpoint of a router.
func (cs Consts) mounted(f *source.File, receiver string, symbol int, own string) []string {
	router := first(receiver)
	if router == "" {
		return nil
	}
	return cs.prefixes(module(f.Path)+"#"+router, own, func(name string) bool {
		if name == "" { // what the file exports
			m := exported.FindStringSubmatch(f.Text)
			if m == nil {
				return f.Lang != "python"
			}
			name = m[1] + m[2]
		}
		if name == router {
			return true
		}
		for s := symbol; s >= 0; s = f.Symbols[s].Parent { // a function that makes the router
			if f.Symbols[s].Name == name {
				return true
			}
		}
		return false
	}, 0)
}
