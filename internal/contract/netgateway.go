package contract

import (
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The rules of the routes of gateways in .NET, which take paths in any case.
const (
	yarpRule   = "yarp"
	ocelotRule = "ocelot"
)

// Port is the rule of a name such as localhost:5001, which a program of .NET has
// on the computer of a developer.
const Port = "launch-settings"

var (
	// catchAll is the end of a path that stands for all that follows.
	catchAll = regexp.MustCompile(`/?\{\*{1,2}[\w-]*\}$`)
	lastPart = regexp.MustCompile(`/?\{([\w-]+)\}$`)
	jsonNote = regexp.MustCompile(`(?s)"(?:[^"\\\n]|\\.)*"|//[^\n]*|/\*.*?\*/`)
	webURL   = regexp.MustCompile(`https?://[^;"\s]+`)
	local    = regexp.MustCompile(`(?i)^(localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\]|\*|\+|host\.docker\.internal)$`)
)

// netSettings reads the routes of YARP and Ocelot, and the ports of programs.
func netSettings(path, text string) []Link {
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil
	}
	ports := strings.EqualFold(filepath.Base(path), "launchSettings.json")
	low := strings.ToLower(text)
	yarp, ocelot := strings.Contains(low, `"clusters"`) && strings.Contains(low, `"destinations"`), strings.Contains(text, "DownstreamPathTemplate")
	if !ports && !yarp && !ocelot {
		return nil
	}
	root, ok := netJSON(text)
	if !ok {
		return nil
	}
	switch {
	case ports:
		return launchPorts(root)
	case ocelot:
		return ocelotRoutes(root)
	}
	return yarpRoutes(root, 0)
}

// netJSON reads a file with settings. .NET allows comments in it. They become
// spaces, so that the lines stay as they are.
func netJSON(text string) (setting, bool) {
	text = jsonNote.ReplaceAllStringFunc(strings.TrimPrefix(text, "\ufeff"), func(s string) string {
		if s[0] == '"' {
			return s
		}
		return " " + strings.Repeat("\n", strings.Count(s, "\n"))
	})
	var doc yaml.Node
	if yaml.Unmarshal([]byte(text), &doc) != nil || len(doc.Content) == 0 {
		return setting{}, false
	}
	return setting{doc.Content[0]}, true
}

// A setting is a node of a file with settings, whose keys can be in any case.
type setting struct{ *yaml.Node }

func (s setting) get(keys ...string) setting {
	for _, k := range keys {
		var next *yaml.Node
		if s.Node != nil && s.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(s.Content); i += 2 {
				if strings.EqualFold(s.Content[i].Value, k) {
					next = s.Content[i+1]
				}
			}
		}
		s = setting{next}
	}
	return s
}

func (s setting) text() string {
	if s.Node == nil || s.Kind != yaml.ScalarNode {
		return ""
	}
	return s.Value
}

// each calls do for all entries of a list, or of a map, where each has a name.
func (s setting) each(do func(name string, v setting)) {
	if s.Node == nil {
		return
	}
	switch s.Kind {
	case yaml.SequenceNode:
		for _, c := range s.Content {
			do("", setting{c})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(s.Content); i += 2 {
			do(s.Content[i].Value, setting{s.Content[i+1]})
		}
	}
}

// netHost is the host of a program. On the own computer, only the port says which
// one it is.
func netHost(host, port string) string {
	if local.MatchString(host) {
		if port == "" || port == "0" {
			return "localhost"
		}
		return "localhost:" + port
	}
	if !name.MatchString(host) {
		return ""
	}
	return host
}

func launchPorts(root setting) (out []Link) {
	add := func(port string, line int) {
		key := netHost("localhost", port)
		if key != "localhost" && !slices.ContainsFunc(out, func(l Link) bool { return l.Key == key }) {
			out = append(out, Link{Kind: "name", Role: Named, Key: key, Host: key, Line: line, Rule: Port})
		}
	}
	urls := func(s setting) {
		for _, a := range webURL.FindAllString(s.text(), -1) {
			if u, err := url.Parse(a); err == nil {
				add(u.Port(), s.Line)
			}
		}
	}
	iis := root.get("iisSettings", "iisExpress")
	urls(iis.get("applicationUrl"))
	if p := iis.get("sslPort"); p.text() != "" {
		add(p.text(), p.Line)
	}
	root.get("profiles").each(func(_ string, p setting) {
		urls(p.get("applicationUrl"))
		urls(p.get("environmentVariables", "ASPNETCORE_URLS"))
	})
	return out
}

// netRoute is a link for the paths below one path, which are below to at the host.
func netRoute(rule, path, to, host string, line int) (Link, bool) {
	l, ok := httpLink(Routes, "", "/"+strings.TrimPrefix(path, "/"))
	if host == "" || !ok && l.Path != "/" {
		return l, false
	}
	if to = strings.Trim(to, "/"); to != "" {
		if to, _, _, ok = Path("/" + to); !ok {
			return l, false
		}
	}
	l.To, l.Host, l.Line, l.Rule = to, host, line, rule
	return l, true
}

// yarpRoutes reads the routes of YARP. They and the clusters are maps, and were
// lists in the first versions. The section with both can have any name.
func yarpRoutes(proxy setting, depth int) (out []Link) {
	if proxy.get("Clusters").Node == nil || proxy.get("Routes").Node == nil {
		if proxy.Node != nil && proxy.Kind == yaml.MappingNode && depth < 4 {
			proxy.each(func(_ string, s setting) { out = append(out, yarpRoutes(s, depth+1)...) })
		}
		return out
	}
	type target struct{ host, path string }
	clusters := map[string][]target{}
	proxy.get("Clusters").each(func(id string, c setting) {
		if id == "" {
			id = c.get("Id").text() + c.get("ClusterId").text()
		}
		c.get("Destinations").each(func(_ string, d setting) {
			_, rest, ok := strings.Cut(d.get("Address").text(), "://")
			if !ok {
				return
			}
			host, path, _ := strings.Cut(rest, "/")
			host, port, _ := strings.Cut(host, ":")
			if t := (target{netHost(host, port), path}); !slices.Contains(clusters[strings.ToLower(id)], t) {
				clusters[strings.ToLower(id)] = append(clusters[strings.ToLower(id)], t)
			}
		})
	})
	proxy.get("Routes").each(func(_ string, r setting) {
		match := r.get("Match", "Path")
		if match.text() == "" {
			return
		}
		path := "/" + strings.TrimPrefix(catchAll.ReplaceAllString(match.text(), ""), "/")
		to := path
		r.get("Transforms").each(func(_ string, t setting) {
			if p := strings.TrimSuffix(t.get("PathRemovePrefix").text(), "/"); p != "" && len(to) >= len(p) && strings.EqualFold(to[:len(p)], p) {
				to = to[len(p):]
			}
			if p := t.get("PathPrefix").text(); p != "" {
				to = strings.TrimSuffix(p, "/") + "/" + strings.TrimPrefix(to, "/")
			}
			for _, key := range []string{"PathPattern", "PathSet"} {
				if p := t.get(key).text(); p != "" {
					to = catchAll.ReplaceAllString(p, "")
				}
			}
		})
		for _, t := range clusters[strings.ToLower(r.get("ClusterId").text())] {
			if l, ok := netRoute(yarpRule, path, t.path+"/"+strings.TrimPrefix(to, "/"), t.host, match.Line); ok {
				out = append(out, l)
			}
		}
	})
	return out
}

// ocelotRoutes reads the routes of Ocelot, which were called ReRoutes before.
func ocelotRoutes(root setting) (out []Link) {
	for _, key := range []string{"Routes", "ReRoutes"} {
		root.get(key).each(func(_ string, r setting) {
			from := r.get("UpstreamPathTemplate")
			path, to := from.text(), r.get("DownstreamPathTemplate").text()
			if path == "" {
				return
			}
			// /orders/{rest} to /api/orders/{rest}
			a, b := lastPart.FindStringSubmatch(path), lastPart.FindStringSubmatch(to)
			if a != nil && b != nil && a[1] == b[1] {
				path, to = strings.TrimSuffix(path, a[0]), strings.TrimSuffix(to, b[0])
			}
			hosts := []string{netHost(r.get("ServiceName").text(), "")}
			r.get("DownstreamHostAndPorts").each(func(_ string, h setting) {
				if s := netHost(h.get("Host").text(), h.get("Port").text()); !slices.Contains(hosts, s) {
					hosts = append(hosts, s)
				}
			})
			for _, h := range hosts {
				if l, ok := netRoute(ocelotRule, path, to, h, from.Line); ok {
					out = append(out, l)
				}
			}
		})
	}
	return out
}
