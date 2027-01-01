// Package contract finds the places where programs depend on each other: HTTP
// endpoints, topics of messages, and methods of gRPC and Dubbo.
package contract

import (
	"net/url"
	"regexp"
	"strings"
)

// Kinds of contracts.
const (
	HTTP  = "http"
	Topic = "topic"
	GRPC  = "grpc"
	Dubbo = "dubbo"
)

// A Role says which side a place is on. If a provider changes, its users can
// break: the callers of an endpoint, but also the readers of a topic.
type Role string

// The roles.
const (
	Provides Role = "provides"
	Uses     Role = "uses"
	// Declares is for a specification, such as OpenAPI.
	Declares Role = "declares"
	// Routes is for a gateway in front of a service.
	Routes Role = "routes"
	// Named is for the name that a program has in a registry. It is no contract.
	Named Role = "named"
	// IsType is for a part of a contract that is in two files, such as a class whose
	// endpoints are at an interface. It is no contract either.
	IsType Role = "type"
)

// A Link is a place in a file that has a role in a contract.
type Link struct {
	Kind string
	Role Role
	// Key names the contract, such as "GET /orders/{}". All parameters of a
	// path look the same, as callers and handlers name them differently.
	Key    string
	Method string // of HTTP; ANY if every method is meant or it is not known
	Path   string
	// Host is the host in the address of a caller, if the code has it. In many
	// systems it is the name of a service.
	Host string
	// Open says that the path of a caller begins with a part that is not known.
	Open bool
	// To is the path that a gateway puts in place of Path.
	To     string
	Line   int
	Symbol string // the full name of the function
	Rule   string
}

var (
	scheme    = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://([^/?#]*)`)
	parameter = regexp.MustCompile(`^(:[A-Za-z_]\w*(\(.*\))?[?*+]?|\*\w*|\$\w+|\d+|[0-9a-fA-F]{8}-[0-9a-fA-F-]{27})$`)
	angle     = regexp.MustCompile(`<[^<>]*>`)
	name      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]*$`)
)

// Path brings a path or an address into one form. It returns ok=false if
// nothing but unknown parts is left.
func Path(raw string) (path, host string, open, ok bool) {
	p := strings.TrimSpace(raw)
	if m := scheme.FindStringSubmatch(p); m != nil {
		host, p = m[1], p[len(m[0]):]
		if i := strings.LastIndexByte(host, '@'); i >= 0 {
			host = host[i+1:]
		}
		if i := strings.IndexByte(host, ':'); i >= 0 {
			host = host[:i]
		}
	}
	p = withoutQuery(p)
	if strings.HasPrefix(p, "{}") { // BASE + "/orders"
		p, open = strings.TrimPrefix(p, "{}"), host == ""
		if p == "" {
			return "", host, open, false
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + strings.TrimPrefix(p, "{}")
		}
	}
	if !name.MatchString(host) {
		open = open || host != ""
		host = ""
	}
	if u, err := url.PathUnescape(p); err == nil {
		p = u
	}
	p = angle.ReplaceAllString(braces(p), "{}")
	var parts []string
	known := false
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "":
			continue
		case parameter.MatchString(s) || strings.Contains(s, "{}") && strings.Trim(s, "{}.-_") == "":
			s = "{}"
		case s != "{}":
			known = true
		}
		parts = append(parts, s)
	}
	path = "/" + strings.Join(parts, "/")
	return path, host, open, known || path == "/"
}

// closing is the place of the bracket that ends the one at the beginning of s, or
// -1. A parameter can have some in its pattern, as in {id:[0-9]{8}}.
func closing(s string) int {
	depth := 0
	for i := range len(s) {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// withoutQuery cuts a path at its query. A question mark can also be a part of a
// parameter: {id?}, {id:[0-9]+?}, or :id? before a further part.
func withoutQuery(p string) string {
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '{':
			if strings.HasPrefix(p[i:], "{?") { // the query in a template
				return p[:i]
			}
			i += max(closing(p[i:]), 0)
		case '#':
			return p[:i]
		case '?':
			part := p[strings.LastIndexByte(p[:i], '/')+1 : i]
			if !strings.HasPrefix(part, ":") || !strings.HasPrefix(p[i+1:], "/") {
				return p[:i]
			}
		}
	}
	return p
}

// braces puts {} in place of each parameter in brackets.
func braces(p string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(p, '{')
		if i < 0 {
			break
		}
		n := closing(p[i:])
		if n < 0 { // it has no end, but one behind it can have
			n = 0
			b.WriteString(p[:i+1])
		} else if b.WriteString(p[:i]); p[i:i+n+1] != "{$}" { // the end of a path in Go
			b.WriteString("{}")
		}
		p = p[i+n+1:]
	}
	return b.String() + p
}

var methods = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true}

// Method brings an HTTP method into one form.
func Method(m string) string {
	if i := strings.LastIndexByte(m, '.'); i >= 0 {
		m = m[i+1:]
	}
	m = strings.ToUpper(strings.TrimPrefix(m, "Method"))
	if methods[m] {
		return m
	}
	return "ANY"
}

func httpLink(role Role, method, raw string) (Link, bool) {
	l := Link{Kind: HTTP, Role: role, Method: Method(method)}
	var ok bool
	l.Path, l.Host, l.Open, ok = Path(raw)
	l.Key = l.Method + " " + l.Path
	if role == Provides && strings.HasPrefix(raw, "/") && l.Path != "" { // "/{name}" below a base path
		ok = true
	}
	return l, ok
}

var topicName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._{}-]*$`)

func topicLink(role Role, name string) (Link, bool) {
	name = regexp.MustCompile(`\$?\{[^{}]*\}`).ReplaceAllString(name, "{}")
	ok := topicName.MatchString(name) && strings.Trim(name, "{}._-") != ""
	return Link{Kind: Topic, Role: role, Key: name}, ok
}

// Match says how sure it is that a use of a contract means a provider of it.
// 1 is the same key; 0 is no match.
func Match(use, provider Link) (sure float64, why string) {
	if use.Kind != provider.Kind {
		return 0, ""
	}
	if RPC(use.Kind) {
		if use.Kind == Dubbo && !sameFile(use.Path, provider.Path) {
			return 0, "" // another interface with the same name
		}
		// A provider can be known as a whole only.
		service, _, _ := strings.Cut(use.Key, "/")
		if use.Key == provider.Key || provider.Key == service+"/*" || use.Key == service+"/*" && strings.HasPrefix(provider.Key, service+"/") {
			return 1, "same method"
		}
		return 0, ""
	}
	if use.Kind != HTTP {
		if use.Key == provider.Key {
			return 1, "same name"
		}
		return 0, ""
	}
	if use.Method != provider.Method && use.Method != "ANY" && provider.Method != "ANY" {
		return 0, ""
	}
	if provider.AnyCase() {
		use.Path, provider.Path = strings.ToLower(use.Path), strings.ToLower(provider.Path)
	}
	method := 1.0
	if use.Method != provider.Method {
		method = 0.9 // one of them does not say which method
	}
	a, b := split(use.Path), split(provider.Path)
	if same(a, b) {
		if len(a) == 0 { // "/" is everywhere
			return 0.3 * method, "same path"
		}
		return method, "same path"
	}
	// The caller goes through a gateway that adds a prefix, or the base address
	// that is not known has a part of the path.
	if len(a) > len(b) && known(b) >= 1 && same(a[len(a)-len(b):], b) {
		return 0.7 * method, "the provider has the end of the path"
	}
	if use.Open && len(b) > len(a) && known(a) >= 1 && same(b[len(b)-len(a):], a) {
		return 0.6 * method, "the caller has the end of the path"
	}
	return 0, ""
}

// AnyCase says whether /Orders and /orders are the same for a server.
func (l Link) AnyCase() bool { return strings.HasPrefix(l.Rule, "aspnet") }

func split(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// same compares paths. A parameter of the provider takes any text of the user.
func same(use, provider []string) bool {
	if len(use) != len(provider) {
		return false
	}
	for i := range use {
		if use[i] != provider[i] && provider[i] != "{}" {
			return false
		}
	}
	// "/orders/{}" and "/orders/new" fit, but "/{}" fits to everything.
	return len(use) == 0 || known(provider) > 0
}

func known(parts []string) (n int) {
	for _, p := range parts {
		if p != "{}" {
			n++
		}
	}
	return n
}

// MatchBelow is for a provider that is known to be the right program. Its
// framework can put all endpoints below a path that only the configuration
// says, so up to two parts at the beginning can be more.
func MatchBelow(use, provider Link) (sure float64, why string) {
	if use.Kind != HTTP || provider.Kind != HTTP || use.Method != provider.Method && use.Method != "ANY" && provider.Method != "ANY" {
		return 0, ""
	}
	if provider.AnyCase() {
		use.Path, provider.Path = strings.ToLower(use.Path), strings.ToLower(provider.Path)
	}
	a, b := split(use.Path), split(provider.Path)
	n := len(a) - len(b)
	if n < 1 || n > 2 {
		return 0, ""
	}
	for i := range b {
		if a[n+i] != b[i] && b[i] != "{}" {
			return 0, ""
		}
	}
	return 0.5, "the same path, if the server has a base path"
}
