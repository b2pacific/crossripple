package contract

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/source"
)

// A gatewayRoute is a route of Spring Cloud Gateway. Its predicates and filters are in
// the short form, such as Path=/orders/** and StripPrefix=1.
type gatewayRoute struct {
	URI        string      `yaml:"uri"`
	Predicates []shortForm `yaml:"predicates"`
	Filters    []shortForm `yaml:"filters"`
}

type shortForm struct {
	text string
	line int
}

// UnmarshalYAML also reads the long form, with name and args.
func (s *shortForm) UnmarshalYAML(n *yaml.Node) error {
	s.text, s.line = n.Value, n.Line
	if n.Kind != yaml.MappingNode {
		return nil
	}
	var long struct {
		Name string    `yaml:"name"`
		Args yaml.Node `yaml:"args"`
	}
	if n.Decode(&long) != nil {
		return nil
	}
	// The arguments have names of their own, which are not the same everywhere.
	named := map[string][]string{}
	var all []string
	flat(&long.Args, "", 0, func(key string, v *yaml.Node) {
		key, _, _ = strings.Cut(key, "[")
		named[key] = append(named[key], v.Value)
		if key != "matchTrailingSlash" {
			all = append(all, v.Value)
		}
	})
	if long.Name == "RewritePath" && named["regexp"] != nil && named["replacement"] != nil {
		all = []string{named["regexp"][0], named["replacement"][0]}
	}
	s.text = long.Name + "=" + strings.Join(all, ",")
	return nil
}

// rewritePath is for the usual form, where only the beginning of a path changes:
// RewritePath=/orders/(?<path>.*), /api/$\{path}
var rewritePath = regexp.MustCompile(`^RewritePath=\^?(/[\w/.-]*?)(?:/\??)?\(\?<\w+>(?:/\??)?\.\*\)\$?\s*,\s*(/?[\w/.-]*?)\$\\?\{\w+\}$`)

// links gives a link for each path of a route.
func (r gatewayRoute) links() []Link {
	_, host, _ := strings.Cut(usual(r.URI), "://")
	host, _, _ = strings.Cut(host, "/")
	host, _, _ = strings.Cut(host, ":")
	strip, from, to, front := 0, "", "", ""
	for _, f := range r.Filters {
		if n, ok := strings.CutPrefix(f.text, "StripPrefix="); ok {
			strip, _ = strconv.Atoi(strings.TrimSpace(n))
		}
		if p, ok := strings.CutPrefix(f.text, "PrefixPath="); ok && !strings.Contains(p, "{") {
			front = strings.Trim(strings.TrimSpace(p), "/")
		}
		if m := rewritePath.FindStringSubmatch(f.text); m != nil {
			from, to = m[1], m[2]
		}
	}
	var out []Link
	for _, p := range r.Predicates {
		paths, ok := strings.CutPrefix(p.text, "Path=")
		if !ok {
			continue
		}
		for s := range strings.SplitSeq(paths, ",") {
			l, ok := httpLink(Routes, "", strings.TrimSuffix(strings.TrimSpace(s), "/**"))
			if !ok {
				continue
			}
			parts := strings.Split(strings.Trim(l.Path, "/"), "/")
			l.To = strings.Join(parts[min(max(strip, 0), len(parts)):], "/")
			if l.To != "" {
				l.To = "/" + l.To
			}
			if from != "" && from == l.Path {
				l.To = strings.TrimSuffix(to, "/")
			}
			if front != "" {
				l.To = "/" + front + l.To
			}
			l.Host, l.Line, l.Rule = host, p.line, "spring-gateway"
			out = append(out, l)
		}
	}
	return out
}

// springGateway reads the routes of Spring Cloud Gateway in its settings. They
// have been at more than one place over the years.
func springGateway(docs []*yaml.Node) []Link {
	type at struct {
		Routes []gatewayRoute `yaml:"routes"`
	}
	var out []Link
	for _, d := range docs {
		var doc struct {
			Spring struct {
				Cloud struct {
					Gateway struct {
						Routes []gatewayRoute `yaml:"routes"`
						MVC    at             `yaml:"mvc"`
						Server struct {
							Flux at `yaml:"webflux"`
							MVC  at `yaml:"webmvc"`
						} `yaml:"server"`
					} `yaml:"gateway"`
				} `yaml:"cloud"`
			} `yaml:"spring"`
		}
		if d.Decode(&doc) != nil {
			continue
		}
		g := doc.Spring.Cloud.Gateway
		for _, r := range slices.Concat(g.Routes, g.MVC.Routes, g.Server.Flux.Routes, g.Server.MVC.Routes) {
			out = append(out, r.links()...)
		}
	}
	return out
}

// javaFilters are the filters that change a path, by the name of their method.
var javaFilters = map[string]string{"stripPrefix": "StripPrefix", "prefixPath": "PrefixPath", "rewritePath": "RewritePath"}

// gatewayCode finds the routes of Spring Cloud Gateway that are written in Java:
// .route(r -> r.path("/orders/**").filters(f -> f.stripPrefix(1)).uri("lb://orders"))
func gatewayCode(f *source.File) (out []Link) {
	if f.Lang != "java" || !strings.Contains(f.Text, "RouteLocatorBuilder") {
		return nil
	}
	text := func(c source.Call) []string {
		var all []string
		resolve := resolver(f, c.Symbol, c.At())
		for _, v := range c.Args.List {
			if v = resolve(v); v.Known {
				all = append(all, v.Text)
			}
		}
		return all
	}
	for _, c := range f.Calls {
		if c.Name != "uri" || len(c.Args.List) != 1 || c.On < 0 {
			continue
		}
		var r gatewayRoute
		if all := text(c); len(all) == 1 {
			r.URI = strings.ReplaceAll(all[0], "{}", "")
		}
		for at := c.On; at >= 0; at = f.Calls[at].On {
			switch o := f.Calls[at]; o.Name {
			case "path":
				if all := text(o); len(all) > 0 {
					r.Predicates = append(r.Predicates, shortForm{"Path=" + strings.Join(all, ","), o.Line})
				}
			case "filters":
				for _, in := range f.Calls {
					if name := javaFilters[in.Name]; in.Inside == at && name != "" {
						r.Filters = append(r.Filters, shortForm{name + "=" + strings.Join(text(in), ","), in.Line})
					}
				}
			}
		}
		for _, l := range r.links() {
			if c.Symbol >= 0 {
				l.Symbol = f.Symbols[c.Symbol].Full
			}
			out = append(out, l)
		}
	}
	return out
}

// zuulOption is a setting of one route: "orders.path: /o/**".
var zuulOption = regexp.MustCompile(`^(.+)\.(path|url|service-?[iI]d|strip-?[pP]refix|sensitive-?[hH]eaders|retryable)$`)

// dotted are the first parts of the keys that apart takes apart.
var dotted = []string{"spring", "cloud", "gateway", "server", "mvc", "webflux", "webmvc", "zuul"}

// apart gives the settings of a gateway one key for each level, as keys can be
// together in YAML: "spring.cloud.gateway: …".
func apart(n *yaml.Node, depth int) {
	if depth > 20 || n.Kind != yaml.MappingNode && n.Kind != yaml.DocumentNode {
		return
	}
	if n.Kind == yaml.DocumentNode {
		for _, c := range n.Content {
			apart(c, depth+1)
		}
		return
	}
	var all []*yaml.Node
	splits := func(name string) bool { return name == "routes" || slices.Contains(dotted, name) }
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if first, rest, ok := strings.Cut(k.Value, "."); ok && rest != "" && splits(first) {
			below := *k
			below.Value = rest
			v = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: k.Line, Content: []*yaml.Node{&below, v}}
			above := *k
			above.Value = first
			k = &above
		}
		same := -1
		for j := 0; j < len(all); j += 2 {
			if all[j].Value == k.Value {
				same = j + 1
			}
		}
		switch {
		case same < 0 || !splits(k.Value):
			all = append(all, k, v)
		case all[same].Kind == yaml.MappingNode && v.Kind == yaml.MappingNode:
			both := *all[same]
			both.Content = append(slices.Clone(both.Content), v.Content...)
			all[same] = &both
		}
	}
	n.Content = all
	for i := 0; i+1 < len(all); i += 2 {
		if all[i].Value == "routes" && all[i+1].Kind == yaml.MappingNode {
			together(all[i+1])
		}
	}
	for i := 0; i+1 < len(all); i += 2 {
		if slices.Contains(dotted, all[i].Value) {
			apart(all[i+1], depth+1)
		}
	}
}

// together joins the settings of each route of Zuul that are in a line of their own.
func together(routes *yaml.Node) {
	var all []*yaml.Node
	at := map[string]*yaml.Node{}
	for i := 0; i+1 < len(routes.Content); i += 2 {
		k, v := routes.Content[i], routes.Content[i+1]
		m := zuulOption.FindStringSubmatch(k.Value)
		if m == nil {
			all = append(all, k, v)
			continue
		}
		name, option := *k, *k
		name.Value, option.Value = m[1], m[2]
		if at[m[1]] == nil {
			at[m[1]] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: k.Line}
			all = append(all, &name, at[m[1]])
		}
		at[m[1]].Content = append(at[m[1]].Content, &option, v)
	}
	routes.Content = all
}
