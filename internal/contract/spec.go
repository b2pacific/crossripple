package contract

import (
	"cmp"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Spec reads files that are not code: .proto, OpenAPI and the configuration of
// the gateways nginx, Kong, Spring Cloud Gateway and Zuul. It returns nothing for
// all others.
func Spec(path, text string) []Link {
	var out []Link
	for _, n := range Names(path, text) {
		out = append(out, Link{Kind: "name", Role: Named, Key: n, Host: n, Line: 1, Rule: "spring-name"})
	}
	return slices.Concat(out, spec(path, text), streamBindings(path, text), registrySettings(path, text))
}

var (
	settings     = regexp.MustCompile(`(?i)^(application|bootstrap)([-.].*)?\.(ya?ml|properties)$`)
	nameProperty = regexp.MustCompile(`(?m)^[ \t]*spring\.application\.name[ \t]*[=:][ \t]*(\S+)[ \t\r]*$`)
	nameDefault  = regexp.MustCompile(`^\$\{[^{}:]+:([^{}]*)\}$`)
)

// Settings says whether a file can have the name of a Spring program.
func Settings(path string) bool { return settings.MatchString(filepath.Base(path)) }

// Names are the names that a Spring program has for others, which can differ
// from the one of its folder. There can be one for each profile.
func Names(path, text string) []string {
	if !Settings(path) || !strings.Contains(text, "name") {
		return nil
	}
	var out []string
	add := func(s string) {
		s = usual(s)
		if name.MatchString(s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".properties") {
		for _, m := range nameProperty.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
		return out
	}
	// Keys can be together, as in "application.name: orders".
	var find func(m map[string]any, key string)
	find = func(m map[string]any, key string) {
		for k, v := range m {
			if s, ok := v.(string); ok && k == key {
				add(s)
			} else if rest, ok := strings.CutPrefix(key, k+"."); ok {
				if m, ok := v.(map[string]any); ok {
					find(m, rest)
				}
			}
		}
	}
	for d := yaml.NewDecoder(strings.NewReader(text)); ; {
		var doc map[string]any
		if d.Decode(&doc) != nil {
			return out
		}
		find(doc, "spring.application.name")
	}
}

func spec(path, text string) []Link {
	if strings.Contains(text, "proxy_pass") && (strings.HasSuffix(path, ".conf") || strings.Contains(path, ".conf.") || strings.Contains(strings.ToLower(filepath.Base(path)), "nginx")) {
		return nginx(text)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".proto":
		return Proto(text)
	case ".properties":
		docs := properties(text)
		return append(springGateway(docs), zuul(docs)...)
	case ".yaml", ".yml", ".json":
	default:
		return nil
	}
	switch {
	case isOpenAPI(text):
		return openAPI(text)
	case strings.Contains(text, "services:") && strings.Contains(text, "routes:") && strings.Contains(text, "_format_version"):
		return kong(text)
	case strings.Contains(text, "gateway:") && strings.Contains(text, "predicates:"):
		return springGateway(documents(text))
	case strings.Contains(text, "zuul:") && strings.Contains(text, "routes:"):
		return zuul(documents(text))
	}
	return nil
}

func isOpenAPI(text string) bool {
	head := text[:min(len(text), 4000)]
	return strings.Contains(text, "paths") && (strings.Contains(head, "openapi") || strings.Contains(head, "swagger"))
}

type openDoc struct {
	BasePath string `yaml:"basePath"`
	Servers  []struct {
		URL string `yaml:"url"`
	} `yaml:"servers"`
	Paths map[string]yaml.Node `yaml:"paths"`
}

// base is the path in front of all others.
func (d openDoc) base() string {
	if d.BasePath == "" && len(d.Servers) > 0 {
		if p, _, _, ok := Path(d.Servers[0].URL); ok && !strings.Contains(p, "{}") {
			return p
		}
	}
	return d.BasePath
}

func openAPI(text string) []Link {
	var doc openDoc
	if yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	base := doc.base()
	var out []Link
	for p, node := range doc.Paths {
		for i := 0; i+1 < len(node.Content); i += 2 {
			m := node.Content[i]
			if !methods[strings.ToUpper(m.Value)] {
				continue
			}
			if l, ok := httpLink(Declares, m.Value, join(base, p)); ok {
				l.Line, l.Rule = m.Line, "openapi"
				out = append(out, l)
			}
		}
	}
	slices.SortFunc(out, func(a, b Link) int { return a.Line - b.Line })
	return out
}

func kong(text string) []Link {
	var doc struct {
		Services []struct {
			Name   string `yaml:"name"`
			URL    string `yaml:"url"`
			Host   string `yaml:"host"`
			Path   string `yaml:"path"`
			Routes []struct {
				Paths []yaml.Node `yaml:"paths"`
				Strip *bool       `yaml:"strip_path"`
			} `yaml:"routes"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	var out []Link
	for _, s := range doc.Services {
		to, host, _, _ := Path(s.URL)
		if s.URL == "" {
			to, host = s.Path, s.Host
		}
		for _, r := range s.Routes {
			for _, n := range r.Paths {
				p := strings.TrimPrefix(n.Value, "~")
				if strings.ContainsAny(p, "()[]\\^$|") {
					continue // an expression
				}
				l, _ := httpLink(Routes, "", p)
				l.Host, l.Line, l.Rule = host, n.Line, "kong"
				l.To = strings.TrimSuffix(to, "/")
				if r.Strip != nil && !*r.Strip { // Kong removes the path if nothing is said
					l.To = strings.TrimSuffix(join(to, l.Path), "/")
				}
				out = append(out, l)
			}
		}
	}
	return out
}

// usual is the value of a setting that has a default, as in ${ORDERS:http://orders}.
func usual(s string) string {
	if m := nameDefault.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// springGateway reads the routes of Spring Cloud Gateway.
func springGateway(docs []*yaml.Node) []Link {
	type routes []struct {
		URI        string      `yaml:"uri"`
		Predicates []yaml.Node `yaml:"predicates"`
		Filters    []yaml.Node `yaml:"filters"`
	}
	type gateway struct {
		Routes routes `yaml:"routes"`
		Server struct {
			Flux struct {
				Routes routes `yaml:"routes"`
			} `yaml:"webflux"`
			MVC struct {
				Routes routes `yaml:"routes"`
			} `yaml:"webmvc"`
		} `yaml:"server"`
	}
	var out []Link
	for _, d := range docs {
		var doc struct {
			Spring struct {
				Cloud struct {
					Gateway gateway `yaml:"gateway"`
				} `yaml:"cloud"`
			} `yaml:"spring"`
		}
		if d.Decode(&doc) != nil {
			continue
		}
		g := doc.Spring.Cloud.Gateway
		for _, r := range slices.Concat(g.Routes, g.Server.Flux.Routes, g.Server.MVC.Routes) {
			_, host, _ := strings.Cut(usual(r.URI), "://")
			host, _, _ = strings.Cut(host, "/")
			host, _, _ = strings.Cut(host, ":")
			strip, from, to := 0, "", ""
			for _, f := range r.Filters {
				if n, ok := strings.CutPrefix(f.Value, "StripPrefix="); ok {
					strip, _ = strconv.Atoi(n)
				}
				if m := rewritePath.FindStringSubmatch(f.Value); m != nil {
					from, to = m[1], m[2]
				}
			}
			for _, p := range r.Predicates {
				paths, ok := strings.CutPrefix(p.Value, "Path=")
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
					l.Host, l.Line, l.Rule = host, p.Line, "spring-gateway"
					out = append(out, l)
				}
			}
		}
	}
	return out
}

// rewritePath is for the usual form, where only the beginning of a path changes:
// RewritePath=/orders/(?<path>.*), /api/$\{path}
var rewritePath = regexp.MustCompile(`^RewritePath=\^?(/[\w/.-]*?)(?:/\??)?\(\?<\w+>(?:/\??)?\.\*\)\$?\s*,\s*(/?[\w/.-]*?)\$\\?\{\w+\}$`)

// zuul reads the routes of Zuul. What it learns from a registry while it runs is
// in no file; see Registry.
func zuul(docs []*yaml.Node) []Link {
	var out []Link
	for _, d := range docs {
		var doc struct {
			Zuul struct {
				Prefix string               `yaml:"prefix"`
				Strip  *bool                `yaml:"stripPrefix"`
				Strip2 *bool                `yaml:"strip-prefix"`
				Routes map[string]yaml.Node `yaml:"routes"`
			} `yaml:"zuul"`
		}
		if d.Decode(&doc) != nil {
			continue
		}
		z := doc.Zuul
		z.Strip = cmp.Or(z.Strip, z.Strip2)
		for name, n := range z.Routes {
			r := struct {
				Path     string `yaml:"path"`
				Service  string `yaml:"serviceId"`
				Service2 string `yaml:"service-id"`
				URL      string `yaml:"url"`
				Strip    *bool  `yaml:"stripPrefix"`
				Strip2   *bool  `yaml:"strip-prefix"`
			}{}
			if n.Kind == yaml.ScalarNode { // orders: /orders/**
				r.Path = n.Value
			} else if n.Decode(&r) != nil {
				continue
			}
			r.Strip = cmp.Or(r.Strip, r.Strip2)
			host, base := usual(cmp.Or(r.Service, r.Service2, name)), ""
			if _, rest, ok := strings.Cut(usual(r.URL), "://"); ok {
				host, base, _ = strings.Cut(rest, "/")
				host, _, _ = strings.Cut(host, ":")
			}
			own := strings.TrimRight(strings.TrimSuffix(cmp.Or(r.Path, "/"+name+"/**"), "**"), "/")
			if !strings.HasPrefix(own, "/") && own != "" {
				own = "/" + own
			}
			prefix := strings.TrimSuffix(z.Prefix, "/")
			l, ok := httpLink(Routes, "", prefix+own+"/")
			if !ok && l.Path != "/" {
				continue
			}
			// Both beginnings are taken away if nothing else is said.
			to := ""
			if z.Strip != nil && !*z.Strip {
				to = prefix
			}
			if r.Strip != nil && !*r.Strip {
				to += own
			}
			if base = strings.Trim(base, "/"); base != "" {
				to = "/" + base + to
			}
			l.To, l.Host, l.Line, l.Rule = to, strings.ToLower(host), n.Line, "zuul"
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b Link) int { return a.Line - b.Line })
	return out
}

var (
	location  = regexp.MustCompile(`(?m)^\s*location\s+(?:(=|~\*?|\^~)\s*)?(\S+)\s*\{`)
	proxyPass = regexp.MustCompile(`(?m)^\s*proxy_pass\s+([^;\s]+)\s*;`)
	rewrite   = regexp.MustCompile(`(?m)^\s*rewrite\s+\^?(/[^\s(]*)\(\S*\s+(/?)\$1\s`)
	upstream  = regexp.MustCompile(`(?s)upstream\s+(\S+)\s*\{[^}]*?server\s+([\w.-]+)`)
)

// nginx reads the locations that go to another server.
func nginx(text string) []Link {
	servers := map[string]string{}
	for _, m := range upstream.FindAllStringSubmatch(text, -1) {
		servers[m[1]] = m[2]
	}
	var out []Link
	for _, m := range location.FindAllStringSubmatchIndex(text, -1) {
		// The block ends with its last bracket.
		depth, end := 1, m[1]
		for ; end < len(text) && depth > 0; end++ {
			switch text[end] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		block := text[m[1]:end]
		pass := proxyPass.FindStringSubmatch(block)
		if pass == nil {
			continue
		}
		prefix, target := text[m[4]:m[5]], pass[1]
		if m[2] >= 0 && text[m[2]] == '~' { // an expression: only its fixed beginning
			prefix = strings.TrimPrefix(prefix, "^")
			if i := strings.IndexAny(prefix, "([\\.*+?$|"); i >= 0 {
				prefix = prefix[:i]
			}
			target, _, _ = strings.Cut(target, "$")
		}
		_, rest, _ := strings.Cut(target, "://")
		host, uri, hasURI := strings.Cut(rest, "/")
		host, _, _ = strings.Cut(host, ":")
		if s, ok := servers[host]; ok {
			host = s
		}
		host = strings.Trim(host, "${}") // a variable can say enough
		l, ok := httpLink(Routes, "", prefix)
		if host == "" || !ok && l.Path != "/" {
			continue
		}
		l.To = l.Path
		if hasURI {
			l.To = "/" + uri
		} else if r := rewrite.FindStringSubmatch(block); r != nil && strings.TrimSuffix(r[1], "/") == l.Path {
			l.To = ""
		}
		l.To = strings.TrimSuffix(l.To, "/")
		l.Host, l.Rule, l.Line = strings.ToLower(host), "nginx", 1+strings.Count(text[:m[4]], "\n")
		out = append(out, l)
	}
	return out
}

// Through gives a use the path that it has behind a gateway.
func Through(use, route Link) (Link, bool) {
	if use.Kind != HTTP || route.Role != Routes {
		return use, false
	}
	front := strings.TrimSuffix(route.Path, "/")
	rest, ok := strings.CutPrefix(use.Path, front)
	if route.Rule == Found && len(use.Path) >= len(front) && strings.EqualFold(use.Path[:len(front)], front) {
		rest, ok = use.Path[len(front):], true // Eureka has the names in capital letters
	}
	if !ok || rest != "" && rest[0] != '/' {
		return use, false
	}
	path, _, _, ok := Path(route.To + rest)
	if !ok || path == use.Path {
		return use, false
	}
	use.Path, use.Open, use.Host = path, false, route.Host
	use.Key = use.Method + " " + path
	return use, true
}
