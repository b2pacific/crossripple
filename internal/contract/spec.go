package contract

import (
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Spec reads files that are not code: .proto, OpenAPI and the configuration of
// the Kong gateway. It returns nothing for all others.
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
	use.Path, use.Open = path, false
	use.Key = use.Method + " " + path
	return use, true
}
