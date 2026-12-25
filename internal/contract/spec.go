package contract

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Spec reads files that are not code: .proto, OpenAPI and the configuration of
// the gateways Kong and Spring Cloud Gateway. It returns nothing for all others.
func Spec(path, text string) []Link {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".proto":
		return Proto(text)
	case ".yaml", ".yml", ".json":
	default:
		return nil
	}
	head := text[:min(len(text), 4000)]
	switch {
	case strings.Contains(text, "paths") && (strings.Contains(head, "openapi") || strings.Contains(head, "swagger")):
		return openAPI(text)
	case strings.Contains(text, "services:") && strings.Contains(text, "routes:") && strings.Contains(text, "_format_version"):
		return kong(text)
	case strings.Contains(text, "gateway:") && strings.Contains(text, "predicates:"):
		return springGateway(text)
	}
	return nil
}

func openAPI(text string) []Link {
	var doc struct {
		BasePath string `yaml:"basePath"`
		Servers  []struct {
			URL string `yaml:"url"`
		} `yaml:"servers"`
		Paths map[string]yaml.Node `yaml:"paths"`
	}
	if yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	base := doc.BasePath
	if base == "" && len(doc.Servers) > 0 {
		if p, _, _, ok := Path(doc.Servers[0].URL); ok && !strings.Contains(p, "{}") {
			base = p
		}
	}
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

// springGateway reads the routes of Spring Cloud Gateway.
func springGateway(text string) []Link {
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
	// One file can have more documents, one for each profile.
	for d := yaml.NewDecoder(strings.NewReader(text)); ; {
		var doc struct {
			Spring struct {
				Cloud struct {
					Gateway gateway `yaml:"gateway"`
				} `yaml:"cloud"`
			} `yaml:"spring"`
		}
		if d.Decode(&doc) != nil {
			return out
		}
		g := doc.Spring.Cloud.Gateway
		for _, r := range slices.Concat(g.Routes, g.Server.Flux.Routes, g.Server.MVC.Routes) {
			_, host, _ := strings.Cut(r.URI, "://")
			host, _, _ = strings.Cut(host, "/")
			host, _, _ = strings.Cut(host, ":")
			strip := 0
			for _, f := range r.Filters {
				if n, ok := strings.CutPrefix(f.Value, "StripPrefix="); ok {
					strip, _ = strconv.Atoi(n)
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
					l.Host, l.Line, l.Rule = host, p.Line, "spring-gateway"
					out = append(out, l)
				}
			}
		}
	}
}

// Through gives a use the path that it has behind a gateway.
func Through(use, route Link) (Link, bool) {
	if use.Kind != HTTP || route.Role != Routes {
		return use, false
	}
	rest, ok := strings.CutPrefix(use.Path, strings.TrimSuffix(route.Path, "/"))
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
