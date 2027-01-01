package contract

import (
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/source"
)

// A gateway can send requests to all programs that it finds in a registry while it
// runs. These are the methods of what its files say about that, in links whose kind
// is Registry and whose role is IsType.
const (
	Registry = "registry"
	Finds    = "finds"   // it does so
	Ignores  = "ignores" // Key has a name or a pattern
	Prefix   = "prefix"  // of all paths; To has it again if it stays
)

// Found is the rule of the routes that are made of them.
const Found = "registry"

var (
	locator    = regexp.MustCompile(`^spring\.cloud\.gateway\.(?:server\.web(?:flux|mvc)\.)?discovery\.locator\.enabled$`)
	zuulIgnore = regexp.MustCompile(`^zuul\.ignored-?[sS]ervices(?:\[\d+\])?$`)
	zuulStrip  = regexp.MustCompile(`^zuul\.strip-?[pP]refix$`)
)

// registrySettings reads what the settings of a gateway say about a registry.
func registrySettings(path, text string) []Link {
	if !strings.Contains(text, "locator") && !strings.Contains(text, "zuul") {
		return nil
	}
	var docs []*yaml.Node
	switch strings.ToLower(filepath.Ext(path)) {
	case ".properties":
		docs = properties(text)
	case ".yml", ".yaml":
		docs = documents(text)
	}
	var out []Link
	for _, d := range docs {
		var prefix *yaml.Node
		strip := true
		add := func(method, key, to string, line int) {
			out = append(out, Link{Kind: Registry, Role: IsType, Key: key, Method: method, To: to, Line: line, Rule: "gateway-settings"})
		}
		flat(d, "", 0, func(key string, v *yaml.Node) {
			value := usual(strings.TrimSpace(v.Value))
			switch {
			case locator.MatchString(key) && strings.EqualFold(value, "true"):
				add(Finds, "", "", v.Line)
			case zuulIgnore.MatchString(key):
				for s := range strings.SplitSeq(value, ",") {
					if s = strings.TrimSpace(s); s != "" {
						add(Ignores, strings.ToLower(s), "", v.Line)
					}
				}
			case key == "zuul.prefix":
				prefix = v
			case zuulStrip.MatchString(key):
				strip = !strings.EqualFold(value, "false")
			}
		})
		if prefix == nil {
			continue
		}
		if p := strings.Trim(usual(prefix.Value), "/"); p != "" {
			to := ""
			if !strip {
				to = "/" + p
			}
			add(Prefix, "/"+p, to, prefix.Line)
		}
	}
	return out
}

// zuulProxies finds the programs that are a gateway with Zuul. It uses a registry
// if nothing else is said.
func zuulProxies(f *source.File) (out []Link) {
	if f.Lang != "java" || !strings.Contains(f.Text, "EnableZuulProxy") {
		return nil
	}
	for _, s := range f.Symbols {
		for _, a := range s.Annotations {
			if _, name := cut(a.Name); name == "EnableZuulProxy" {
				out = append(out, Link{Kind: Registry, Role: IsType, Method: Finds, Symbol: s.Full, Line: s.Start, Rule: "zuul-proxy"})
			}
		}
	}
	return out
}

// FoundRoute is the route to a program that a gateway finds under a name.
func FoundRoute(name, prefix, to string) (Link, bool) {
	l, ok := httpLink(Routes, "", prefix+"/"+name)
	l.To, l.Host, l.Rule = to, strings.ToLower(name), Found
	return l, ok
}
