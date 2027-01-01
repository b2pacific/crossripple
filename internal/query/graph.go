package query

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/store"
)

// A Place is a line of code.
type Place struct {
	Repo    string `json:"repo"`
	Service string `json:"service"`
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Symbol  string `json:"symbol,omitempty"`
	Test    bool   `json:"test,omitempty"`
	symbol  int64
}

var dashes = strings.NewReplacer("-", "", "_", "", "/", "")

// A Link is a place with its role in a contract.
type Link struct {
	Place
	Kind string `json:"kind"`
	Role string `json:"role"`
	Key  string `json:"key"`
	Host string `json:"host,omitempty"`
	Rule string `json:"rule"`
	c    contract.Link
}

// A Match joins a use of a contract with a provider of it.
type Match struct {
	Use      *Link   `json:"use"`
	Provider *Link   `json:"provider"`
	Sure     float64 `json:"sure"` // from 0 to 1
	Why      string  `json:"why"`
	via      *Link   // the route of a gateway
}

// A Graph is how the programs depend on each other.
type Graph struct {
	Links   []*Link
	Matches []Match
	// Outside are the uses that go to an address outside of the index.
	Outside []*Link
	// Lost are the uses for which no provider was found.
	Lost []*Link
	// Unused are the providers without a use.
	Unused []*Link

	uses      map[*Link][]Match // of a provider
	providers map[*Link][]Match // of a use
	bySymbol  map[int64][]*Link
	names     []*Link // what programs are called in a registry
}

// Graph joins all links that the reader may see.
func (q Reader) Graph(ctx context.Context) (*Graph, error) {
	rows, err := q.Store.Query(ctx, `SELECT r.name, f.service, f.path, l.line, coalesce(s.full_name, l.symbol), f.test, coalesce(l.symbol_id, 0),
		l.kind, l.role, l.key, l.method, l.path, l.host, l.open, l.target, l.rule
		FROM link l JOIN file f ON f.id = l.file_id JOIN repo r ON r.id = l.repo_id LEFT JOIN symbol s ON s.id = l.symbol_id
		WHERE l.role <> 'type' AND ($1::text[] IS NULL OR r.name = ANY($1)) ORDER BY r.name, f.path, l.line, l.id`, q.Repos)
	if err != nil {
		return nil, err
	}
	g := &Graph{uses: map[*Link][]Match{}, providers: map[*Link][]Match{}, bySymbol: map[int64][]*Link{}}
	g.Links, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Link, error) {
		l := &Link{}
		err := r.Scan(&l.Repo, &l.Service, &l.Path, &l.Line, &l.Symbol, &l.Test, &l.symbol, &l.Kind, &l.Role, &l.Key, &l.c.Method, &l.c.Path, &l.Host, &l.c.Open, &l.c.To, &l.Rule)
		l.c.Kind, l.c.Role, l.c.Key, l.c.Host, l.c.Rule = l.Kind, contract.Role(l.Role), l.Key, l.Host, l.Rule
		if l.Rule == contract.Referred { // the host has it, and it is about another program
			l.Service, l.c.To = l.c.To, ""
		}
		return l, err
	})
	if err != nil {
		return nil, err
	}
	g.Links = slices.DeleteFunc(g.Links, func(l *Link) bool {
		if l.Role == string(contract.Named) && !l.Test {
			g.names = append(g.names, l)
		}
		return l.Role == string(contract.Named)
	})
	if err := q.methods(ctx, g); err != nil {
		return nil, err
	}
	g.join()
	return g, nil
}

// methods finds the functions behind the gRPC servers that are only known as a
// whole.
func (q Reader) methods(ctx context.Context, g *Graph) error {
	wanted := map[string][]string{}
	for _, l := range g.Links {
		if service, m, ok := strings.Cut(l.Key, "/"); ok && l.Kind == contract.GRPC && m != "*" && !slices.Contains(wanted[service], m) {
			wanted[service] = append(wanted[service], m)
		}
	}
	for _, l := range slices.Clone(g.Links) {
		service, ok := strings.CutSuffix(l.Key, "/*")
		if l.Kind != contract.GRPC || !ok || len(wanted[service]) == 0 {
			continue
		}
		var low []string
		for _, m := range wanted[service] {
			low = append(low, strings.ToLower(m))
		}
		rows, err := q.Store.Query(ctx, `SELECT s.id, s.name, s.full_name, f.path, s.start_line FROM symbol s JOIN file f ON f.id = s.file_id JOIN repo r ON r.id = f.repo_id
			WHERE r.name = $1 AND f.service = $2 AND NOT f.test AND s.kind <> 'class' AND lower(s.name) = ANY($3) ORDER BY s.id`, l.Repo, l.Service, low)
		if err != nil {
			return err
		}
		var id int64
		var name, full, path string
		var line int
		_, err = pgx.ForEachRow(rows, []any{&id, &name, &full, &path, &line}, func() error {
			x := *l
			x.symbol, x.Symbol, x.Path, x.Line = id, full, path, line
			x.Key = service + "/" + strings.ToUpper(name[:1]) + name[1:]
			x.c.Key = x.Key
			if !slices.ContainsFunc(g.Links, func(o *Link) bool { return o.Role == l.Role && o.symbol == id }) {
				g.Links = append(g.Links, &x)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func plain(s string) string {
	s = strings.ToLower(s)
	if s == "localhost" {
		return s
	}
	s, _, _ = strings.Cut(s, ".")
	s = dashes.Replace(s)
	for _, end := range []string{"host", "addr", "url", "upstream", "service", "svc", "api", "server", "backend"} {
		if t := strings.TrimSuffix(s, end); t != "" {
			s = t
		}
	}
	return s
}

// named says whether a host is the one of a service. The folder of a service
// often has the name of the project in front.
func named(service, host string) bool {
	s := plain(service)
	return s == host || len(host) > 3 && strings.HasSuffix(s, host)
}

// named says whether a host is the one of the program that a link is in, by its
// folder, its repository or the name that it says it has.
func (g *Graph) named(l *Link, host string) bool {
	return named(l.Service, host) || named(l.Repo, host) || slices.ContainsFunc(g.names, func(n *Link) bool {
		return n.Repo == l.Repo && n.Service == l.Service && plain(n.Key) == host
	})
}

var (
	general  = regexp.MustCompile(`^(api|app|www)\.[^.]+\.`)
	internal = regexp.MustCompile(`\.(svc|local|internal|lan|corp)\b`)
)

// vague says whether a host, such as api.stripe.com, can be a public one that
// only looks like a service with the name "api".
func vague(host string) bool { return general.MatchString(host) && !internal.MatchString(host) }

// anyEnd has all providers whose path ends with a parameter.
const anyEnd = contract.HTTP + "{}"

// end is the last part of the path of a provider that is known, with the
// parameters after it: "orders/{}" for "/v1/orders/{}". A use can only fit if it
// has the same part at the same place.
func end(l contract.Link) string {
	if l.Kind != contract.HTTP {
		s, _, _ := strings.Cut(l.Key, "/")
		return l.Kind + s
	}
	if l.AnyCase() {
		l.Path = strings.ToLower(l.Path)
	}
	p := l.Path
	for strings.HasSuffix(p, "/{}") {
		p = strings.TrimSuffix(p, "/{}")
	}
	if p == "" {
		return l.Kind
	}
	return l.Kind + l.Path[strings.LastIndexByte(p, '/')+1:]
}

// ends are the ends of all providers that a use can fit to.
func ends(l contract.Link) []string {
	if l.Kind != contract.HTTP {
		return []string{end(l)}
	}
	// Below a base that is not known, a parameter of the use can be any part.
	if l.Open && strings.HasSuffix(l.Path, "/{}/{}") {
		return []string{l.Kind, anyEnd}
	}
	all := []string{l.Kind}
	parts := strings.Split(strings.Trim(l.Path, "/"), "/")
	for i, p := range parts {
		if p == "" || p == "{}" {
			continue
		}
		rest := strings.Repeat("/{}", len(parts)-1-i)
		all = append(all, l.Kind+p+rest)
		if low := strings.ToLower(p); low != p { // for servers to which that is the same
			all = append(all, l.Kind+low+rest)
		}
	}
	return all
}

func (g *Graph) join() {
	services := map[string]bool{}
	byEnd := map[string][]*Link{}
	var routes []*Link
	for _, n := range g.names {
		services[plain(n.Key)] = true
	}
	for _, l := range g.Links {
		services[plain(l.Service)] = true
		services[plain(l.Repo)] = true
		if l.symbol != 0 {
			g.bySymbol[l.symbol] = append(g.bySymbol[l.symbol], l)
		}
		switch contract.Role(l.Role) {
		case contract.Provides:
			e := end(l.c)
			byEnd[e] = append(byEnd[e], l)
			if strings.HasSuffix(e, "/{}") {
				byEnd[anyEnd] = append(byEnd[anyEnd], l)
			}
		case contract.Routes:
			routes = append(routes, l)
		}
	}
	known := func(host string) bool {
		for s := range services {
			if s == host || len(host) > 3 && strings.HasSuffix(s, host) {
				return true
			}
		}
		return false
	}
	// A port says something only in its own repository.
	port := func(repo, host string) bool {
		return slices.ContainsFunc(g.names, func(n *Link) bool { return n.Repo == repo && n.Key == host })
	}
	for _, u := range g.Links {
		if u.Role != string(contract.Uses) || u.Rule == contract.Referred {
			continue
		}
		h := plain(u.Host)
		if contract.IsAddress(u.Rule) && h != "" && !known(h) {
			continue
		}
		if h != "" && h != "localhost" && !known(h) && strings.Contains(u.Host, ".") {
			g.Outside = append(g.Outside, u)
			continue
		}
		var found []Match
		var loose []contract.Link
		try := func(c contract.Link, most float64, how string, via *Link) {
			host := plain(c.Host)
			if host == "localhost" || c.Host == "127" || strings.HasPrefix(host, "localhost:") && !port(cmp.Or(via, u).Repo, host) {
				host = ""
			}
			for _, k := range ends(c) {
				for _, p := range byEnd[k] {
					right := host != "" && g.named(p, host)
					sure, why := contract.Match(c, p.c)
					if sure == 0 && right {
						sure, why = contract.MatchBelow(c, p.c)
					}
					if sure == 0 || p.Test && !u.Test {
						continue
					}
					m := Match{Use: u, Provider: p, Sure: min(sure, most), Why: why + how, via: via}
					switch {
					case right && vague(c.Host):
						m.Sure, m.Why = m.Sure*0.6, m.Why+", but the address can be a public one"
					case right && via != nil && via.Rule == contract.Found: // the address is a guess too
					case right:
						m.Sure, m.Why = min(1, m.Sure+0.25), m.Why+", and the address names the service"
					case host != "" && known(host):
						continue // it goes to another one
					case host != "":
						m.Sure *= 0.6
					case p.Repo == u.Repo && p.Service == u.Service && u.Kind == contract.HTTP && !u.c.Open:
						m.Sure *= 0.9 // possible, as a page can come with its server
					}
					found = append(found, m)
				}
			}
		}
		try(u.c, 1, "", nil)
		// "/pets" + rest: the rest can be nothing, a query or one more part.
		if short, ok := strings.CutSuffix(u.c.Path, "{}"); ok && !strings.HasSuffix(short, "/") {
			for _, p := range []string{short, short + "/{}"} {
				c := u.c
				c.Path, c.Key = p, c.Method+" "+p
				loose = append(loose, c)
			}
		}
		for _, c := range loose {
			try(c, 0.8, ", if the unknown end of the path is left out", nil)
		}
		for _, r := range routes {
			if h != "" && h != "localhost" && known(h) && !g.named(r, h) {
				continue // it goes to another one, and not through this gateway
			}
			for _, c := range append([]contract.Link{u.c}, loose...) {
				if c, ok := contract.Through(c, r.c); ok {
					if r.Rule == contract.Found {
						try(c, 0.8, " behind the gateway, if it finds the service in a registry", r)
					} else {
						try(c, 0.95, " behind the gateway", r)
					}
				}
			}
		}
		found = slices.DeleteFunc(found, func(m Match) bool {
			return strings.HasSuffix(m.Provider.Key, "/*") && slices.ContainsFunc(found, func(o Match) bool {
				return !strings.HasSuffix(o.Provider.Key, "/*") && o.Provider.Repo == m.Provider.Repo && o.Provider.Service == m.Provider.Service
			})
		})
		best := 0.0
		for _, m := range found {
			best = max(best, m.Sure)
		}
		found = slices.DeleteFunc(found, func(m Match) bool { return m.Sure < 0.4 || m.Sure < best-0.05 })
		// Copies of a project can be in the index, such as an old one. The provider
		// in the same repository is the one that is meant.
		if home := slices.ContainsFunc(found, func(m Match) bool { return m.Provider.Repo == u.Repo && m.Provider.Service != u.Service }); home {
			found = slices.DeleteFunc(found, func(m Match) bool { return m.Provider.Repo != u.Repo })
		}
		// More programs with the same endpoint: it can be any of them.
		who := map[string]bool{}
		for _, m := range found {
			who[m.Provider.Repo+"/"+m.Provider.Service] = true
		}
		if len(who) > 1 && u.Kind != contract.Topic {
			for i := range found {
				found[i].Sure /= float64(len(who))
				found[i].Why += fmt.Sprintf(", but %d services have it", len(who))
			}
		}
		if len(found) == 0 && !contract.IsAddress(u.Rule) {
			g.Lost = append(g.Lost, u) // also with a public address, as it can be our own
		}
		for _, m := range found {
			g.Matches = append(g.Matches, m)
			g.uses[m.Provider] = append(g.uses[m.Provider], m)
			g.providers[u] = append(g.providers[u], m)
		}
	}
	for _, l := range g.Links {
		if l.Role == string(contract.Provides) && !l.Test && len(g.uses[l]) == 0 && !strings.HasSuffix(l.Key, "/*") {
			g.Unused = append(g.Unused, l)
		}
	}
}

// Uses are the uses of a provider.
func (g *Graph) Uses(l *Link) []Match { return g.uses[l] }

// Declared finds who uses what the specifications of a repository declare, such as
// OpenAPI and .proto files. If the repository has the server, these are its users.
// If it has neither the server nor a client, others share its specifications, and
// all users count. Else it has a copy of what belongs to others.
func (g *Graph) Declared(repo string) []Match {
	var out []Match
	for _, d := range g.Links {
		if d.Repo != repo || d.Test || !d.specified() {
			continue
		}
		d := *d
		// A server can have a method for all of a service, or a path in front.
		fits := func(p *Link) float64 {
			a, _ := contract.Match(d.c, p.c)
			b, _ := contract.Match(p.c, d.c)
			return max(a, b)
		}
		var own, others []Match
		copied := false
		for _, l := range g.Links {
			if l.Repo == repo && !l.Test && l.Role == string(contract.Uses) && !contract.IsAddress(l.Rule) {
				sure, _ := contract.Match(l.c, d.c)
				copied = copied || sure >= 0.9
			}
		}
		served := false
		for _, l := range g.Links {
			if l.Role != string(contract.Provides) || l.Test || l.Kind != d.Kind {
				continue
			}
			sure := fits(l)
			if l.Repo == repo && sure >= 0.6 {
				served = true
			}
			for _, m := range g.uses[l] {
				if m.Use.Test || m.Use.Repo == l.Repo && m.Use.Service == l.Service {
					continue
				}
				if use, _ := contract.Match(m.Use.c, d.c); d.Kind == contract.GRPC && use == 0 {
					continue
				}
				m.Provider = &d
				switch {
				case l.Repo == repo && sure >= 0.6:
					own = append(own, m)
				case l.Repo != repo && m.Use.Repo != repo && sure >= 0.9:
					if g.declares(l.Repo, d.Key) { // which can be the one that counts
						m.Sure *= 0.6
					}
					others = append(others, m)
				}
			}
		}
		if served {
			out = append(out, own...)
			continue
		}
		if copied {
			continue
		}
		for _, u := range g.Lost {
			sure, why := contract.Match(u.c, d.c)
			if sure == 0 || u.Test || u.Repo == repo {
				continue
			}
			switch h := plain(u.Host); {
			case h == "" || h == "localhost":
			case g.named(&d, h):
				sure = min(1, sure+0.25)
			default:
				sure *= 0.6 // it can be another service with the same path
			}
			others = append(others, Match{Use: u, Provider: &d, Sure: sure, Why: why})
		}
		out = append(out, others...)
	}
	return out
}

// specified says whether a link is in a file such as OpenAPI, and not at an
// interface in the code.
func (l *Link) specified() bool {
	return l.Role == string(contract.Declares) && l.Rule != "spring" && l.Rule != "feign"
}

func (g *Graph) declares(repo, key string) bool {
	return slices.ContainsFunc(g.Links, func(l *Link) bool {
		return l.Repo == repo && l.specified() && l.Key == key
	})
}

// An Edge says that one program depends on another.
type Edge struct {
	From     string   `json:"from"`
	FromRepo string   `json:"from_repo"`
	To       string   `json:"to"`
	ToRepo   string   `json:"to_repo"`
	Kind     string   `json:"kind"`
	Keys     []string `json:"keys"`
	Sure     float64  `json:"sure"`
}

// Services joins the matches of each two programs.
func (g *Graph) Services() []Edge {
	at := map[[5]string]*Edge{}
	add := func(from, to *Link, service, key string, sure float64) {
		if from.Test || from.Service == service && from.Repo == to.Repo {
			return
		}
		k := [5]string{from.Service, from.Repo, service, to.Repo, from.Kind}
		e := at[k]
		if e == nil {
			e = &Edge{From: k[0], FromRepo: k[1], To: k[2], ToRepo: k[3], Kind: k[4]}
			at[k] = e
		}
		if !slices.Contains(e.Keys, key) {
			e.Keys = append(e.Keys, key)
		}
		e.Sure = max(e.Sure, sure)
	}
	for _, m := range g.Matches {
		add(m.Use, m.Provider, m.Provider.Service, m.Provider.Key, m.Sure)
		if m.via != nil {
			add(m.Use, m.via, m.via.Service, "route "+m.via.c.Path, m.Sure)
		}
	}
	// An address can name a service without an endpoint that is known: a gateway
	// that sends requests there, or a call that no endpoint was found for.
	for _, l := range g.Links {
		route := l.Role == string(contract.Routes)
		if l.Kind != contract.HTTP || l.Host == "" || !route && (l.Role != string(contract.Uses) || len(g.providers[l]) > 0 || vague(l.Host)) {
			continue
		}
		only := func(all []*Link, fits func(*Link) bool) (to *Link) {
			for _, o := range all {
				if o.Repo != l.Repo || !fits(o) {
					continue
				}
				if to != nil && to.Service != o.Service {
					return nil
				}
				to = o
			}
			return to
		}
		// What a program says about itself counts more than the name of a folder.
		to := only(g.names, func(o *Link) bool { return strings.EqualFold(o.Key, l.Host) })
		if to == nil {
			to = only(g.names, func(o *Link) bool { return plain(o.Key) == plain(l.Host) })
		}
		if to == nil {
			to = only(g.Links, func(o *Link) bool { return named(o.Service, plain(l.Host)) })
		}
		switch {
		case to == nil:
		case l.Rule == contract.Found:
			add(l, to, to.Service, "route "+l.c.Path, 0.5)
		case l.Rule == contract.Referred:
			add(l, to, to.Service, "reference to "+l.Host, 0.5)
		case route:
			add(l, to, to.Service, "route "+l.c.Path, 1)
		default:
			add(l, to, to.Service, "address "+l.Host, 0.5)
		}
	}
	out := make([]Edge, 0, len(at))
	for _, e := range at {
		slices.Sort(e.Keys)
		out = append(out, *e)
	}
	slices.SortFunc(out, func(a, b Edge) int {
		return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To), strings.Compare(a.Kind, b.Kind), strings.Compare(a.FromRepo, b.FromRepo), strings.Compare(a.ToRepo, b.ToRepo))
	})
	return out
}

// Find returns the links whose key fits to what someone typed, such as
// "/orders/42", "GET /orders/{id}", "GetCart" or "order-paid".
func (g *Graph) Find(text string) []*Link {
	text = strings.TrimSpace(text)
	method, rest, ok := strings.Cut(text, " ")
	if !ok || contract.Method(method) == "ANY" && !strings.EqualFold(method, "ANY") {
		method, rest = "ANY", text
	}
	want := contract.Link{Kind: contract.HTTP, Method: contract.Method(method)}
	path, _, _, good := contract.Path(rest)
	want.Path = path
	var out []*Link
	for _, l := range g.Links {
		if l.Kind == contract.HTTP {
			if !good || !strings.Contains(rest, "/") {
				continue
			}
			a, _ := contract.Match(want, l.c)
			b, _ := contract.Match(l.c, want)
			if max(a, b) >= 0.9 || path == "/" && l.c.Path == "/" {
				out = append(out, l)
			}
			continue
		}
		_, last, _ := strings.Cut(l.Key, "/")
		if strings.EqualFold(l.Key, text) || last != "" && strings.EqualFold(last, text) {
			out = append(out, l)
		}
	}
	return out
}

// A Step is a place that can break, and why.
type Step struct {
	Place
	// From is the number of the step that this one depends on, or -1.
	From int `json:"from"`
	// Via is the contract, or "" for a call in the same program.
	Via  string  `json:"via,omitempty"`
	Why  string  `json:"why"`
	Sure float64 `json:"sure"`
	// Depth is the number of steps from the change.
	Depth int `json:"depth"`
}

// An Impact is what a change can break. The first steps are the change.
type Impact struct {
	Steps []Step `json:"steps"`
	// Services are the other programs that can break.
	Services []string `json:"services"`
	// Documents speak of the change, so they can be wrong after it.
	Documents []Document `json:"documents"`
	// Pulls changed the files of the change, or will. The newest come first.
	Pulls []Pull `json:"pulls"`
	// Commits are like Pulls, where there is no pull request in the index.
	Commits []Pull `json:"commits"`
	Cut     bool   `json:"cut,omitempty"` // there is more
}

const most = 300

// Impact follows everything that depends on a function or on a contract.
func (q Reader) Impact(ctx context.Context, repo, what string) (*Impact, error) {
	return q.impact(ctx, repo, what, nil)
}

// A Function is a function or a method in a file.
type Function struct{ Path, Name string }

// ImpactOf follows everything that depends on some functions of a repository.
func (q Reader) ImpactOf(ctx context.Context, repo string, fs []Function) (*Impact, error) {
	paths, names := make([]string, len(fs)), make([]string, len(fs))
	for i, f := range fs {
		paths[i], names[i] = f.Path, f.Name
	}
	rows, err := q.Store.Query(ctx, `SELECT s.id, r.name, f.service, f.path, s.start_line, s.full_name, f.test, s.kind, s.signature, s.end_line
		FROM symbol s JOIN file f ON f.id = s.file_id JOIN repo r ON r.id = s.repo_id JOIN unnest($2::text[], $3::text[]) AS x(path, name) ON x.path = f.path AND x.name = s.full_name
		WHERE r.name = $1 AND NOT f.test AND ($4::text[] IS NULL OR r.name = ANY($4)) ORDER BY f.path, s.start_line`, repo, paths, names, q.Repos)
	if err != nil {
		return nil, err
	}
	start, err := pgx.CollectRows(rows, scanSymbol)
	if err != nil || len(start) == 0 {
		return &Impact{Steps: []Step{}, Services: []string{}, Documents: []Document{}, Pulls: []Pull{}, Commits: []Pull{}}, err
	}
	return q.impact(ctx, repo, "", start)
}

// impact begins at the symbols in start, or else at what.
func (q Reader) impact(ctx context.Context, repo, what string, start []Symbol) (*Impact, error) {
	g, err := q.Graph(ctx)
	if err != nil {
		return nil, err
	}
	im := &Impact{Steps: []Step{}, Services: []string{}, Documents: []Document{}, Pulls: []Pull{}, Commits: []Pull{}}
	seen := map[string]bool{}
	add := func(s Step) {
		key := fmt.Sprint(s.Repo, s.Path, s.symbol)
		line := key + fmt.Sprint(":", s.Line)
		// A change can begin at more lines of one function, as it can answer more
		// endpoints.
		if seen[line] || seen[key] && s.symbol != 0 && s.Depth > 0 {
			return
		}
		if len(im.Steps) >= most || s.From >= 0 && (s.Depth > 8 || im.Steps[s.From].Sure < 0.2) {
			im.Cut = true
			return
		}
		seen[key], seen[line] = true, true
		im.Steps = append(im.Steps, s)
	}
	var roots []*Link
	links := g.Find(what)
	for _, l := range links {
		if l.Role == string(contract.Provides) && !l.Test && (repo == "" || l.Repo == repo) && !strings.HasSuffix(l.Key, "/*") {
			roots = append(roots, l)
		}
	}
	for _, l := range roots {
		add(Step{Place: l.Place, From: -1, Via: l.Key, Why: "provides " + l.Key, Sure: 1})
	}
	contractOnly := len(roots) > 0
	if len(roots) == 0 {
		found, err := start, error(nil)
		if start == nil {
			found, err = q.Symbols(ctx, repo, what)
		}
		if err != nil {
			return nil, err
		}
		im.Cut = len(found) == mostSymbols
		for _, s := range found {
			add(Step{Place: s.Place, From: -1, Why: "the change", Sure: 1})
		}
		// What provides it may not be in the index, such as the writer of a topic.
		for _, l := range links {
			if repo == "" && l.Role == string(contract.Uses) && !l.Test {
				add(Step{Place: l.Place, From: -1, Via: l.Key, Why: "uses " + l.Key + ", but no provider was found", Sure: 1, Depth: 1})
			}
		}
	}
	if len(im.Steps) == 0 {
		return nil, fmt.Errorf("%q: %w", what, store.ErrNotFound)
	}
	for i := 0; i < len(im.Steps); i++ {
		s := im.Steps[i]
		links := g.bySymbol[s.symbol]
		if s.symbol == 0 || s.Depth == 0 && contractOnly {
			links = slices.DeleteFunc(slices.Clone(roots), func(l *Link) bool { return l.Place != s.Place })
		}
		for _, l := range links {
			for _, m := range g.uses[l] {
				if !m.Use.Test {
					add(Step{Place: m.Use.Place, From: i, Via: l.Key, Why: m.Why, Sure: s.Sure * m.Sure, Depth: s.Depth + 1})
				}
			}
		}
		if s.symbol == 0 || s.Depth == 0 && contractOnly {
			continue // the endpoint changes, not the function
		}
		callers, err := q.callers(ctx, s.Place)
		if err != nil {
			return nil, err
		}
		for _, c := range callers {
			add(Step{Place: c.Place, From: i, Why: c.why, Sure: s.Sure * c.sure, Depth: s.Depth + 1})
		}
	}
	im.Services = im.others()
	if im.Documents, err = q.documents(ctx, im, roots); err != nil {
		return nil, err
	}
	if im.Pulls, err = q.pulls(ctx, im, false); err != nil {
		return nil, err
	}
	im.Commits, err = q.pulls(ctx, im, true)
	return im, err
}

// others are the programs that do not have the change. If two repositories have
// one with the same name, the name of the repository stands in front.
func (im *Impact) others() []string {
	type program struct{ repo, service string }
	start := map[program]bool{}
	repos := map[string][]string{}
	for _, s := range im.Steps {
		if s.Depth == 0 {
			start[program{s.Repo, s.Service}] = true
		}
		if !slices.Contains(repos[s.Service], s.Repo) {
			repos[s.Service] = append(repos[s.Service], s.Repo)
		}
	}
	out := []string{}
	for _, s := range im.Steps {
		if start[program{s.Repo, s.Service}] {
			continue
		}
		name := s.Service
		if len(repos[name]) > 1 {
			name = s.Repo + "/" + name
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// Write prints the steps as a tree for people.
func (im *Impact) Write(out io.Writer) {
	children := map[int][]int{}
	for i, s := range im.Steps {
		children[s.From] = append(children[s.From], i)
	}
	var walk func(i, depth int)
	walk = func(i, depth int) {
		s := im.Steps[i]
		sure := ""
		if s.Sure < 0.995 {
			sure = fmt.Sprintf(" (%.0f%% sure)", 100*s.Sure)
		}
		why := s.Why
		if s.Via != "" && s.From >= 0 {
			why = "uses " + s.Via
		}
		fmt.Fprintf(out, "%s%s  %s/%s:%d  %s%s\n", strings.Repeat("  ", depth), s.Symbol, s.Repo, s.Path, s.Line, why, sure)
		for _, c := range children[i] {
			walk(c, depth+1)
		}
	}
	for _, i := range children[-1] {
		walk(i, 0)
	}
	if im.Cut {
		fmt.Fprintln(out, "There is more, but the list is cut here.")
	}
	if len(im.Services) == 0 {
		fmt.Fprintln(out, "\nNo other service was found that depends on it.")
	} else {
		fmt.Fprintf(out, "\nOther services that can break: %s\n", strings.Join(im.Services, ", "))
	}
	if len(im.Documents) > 0 {
		fmt.Fprintln(out, "\nDocuments that speak of it:")
	}
	for _, d := range im.Documents {
		fmt.Fprintf(out, "  %s/%s:%d  %s (names %s)\n", d.Repo, d.Path, d.Line, d.Title, d.About)
	}
	writePulls(out, "\nThe last pull requests that touch the same files:", im.Pulls)
	writePulls(out, "\nThe last commits that touch the same files:", im.Commits)
}

func writePulls(out io.Writer, title string, pulls []Pull) {
	if len(pulls) > 0 {
		fmt.Fprintln(out, title)
	}
	for _, p := range pulls {
		fmt.Fprintf(out, "  %s/%s  %s (%s, %s)\n", p.Repo, p.Path, p.Title, p.Status, strings.Join(p.Files, ", "))
		for _, s := range p.Reasons {
			fmt.Fprintf(out, "    for %s  %s/%s\n", s.name(), s.Repo, s.Path)
		}
	}
}

// A Symbol is a function or a class.
type Symbol struct {
	Place
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	End       int    `json:"end"`
}

const mostSymbols = 50

// Symbols finds functions and classes by their name, with or without the class.
func (q Reader) Symbols(ctx context.Context, repo, name string) ([]Symbol, error) {
	rows, err := q.Store.Query(ctx, `SELECT s.id, r.name, f.service, f.path, s.start_line, s.full_name, f.test, s.kind, s.signature, s.end_line
		FROM symbol s JOIN file f ON f.id = s.file_id JOIN repo r ON r.id = s.repo_id
		WHERE lower(s.name) = lower($1) AND ($2 = '' OR s.full_name = $2 OR s.full_name LIKE '%.' || $2) AND ($3 = '' OR r.name = $3) AND ($4::text[] IS NULL OR r.name = ANY($4))
		ORDER BY s.name = $1 DESC, f.test, r.name, f.path, s.start_line LIMIT $5`, name[strings.LastIndexByte(name, '.')+1:], dotted(name), repo, q.Repos, mostSymbols)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSymbol)
}

func scanSymbol(r pgx.CollectableRow) (s Symbol, err error) {
	err = r.Scan(&s.symbol, &s.Repo, &s.Service, &s.Path, &s.Line, &s.Symbol, &s.Test, &s.Kind, &s.Signature, &s.End)
	return s, err
}

func dotted(name string) string {
	if strings.Contains(name, ".") {
		return name
	}
	return ""
}

var parent = regexp.MustCompile(`^super(\(.*\))?$`)

type caller struct {
	Place
	sure float64
	why  string
}

// callers finds the functions of the same repository that call a function.
// Only names are known, not types, so it says how sure each one is.
func (q Reader) callers(ctx context.Context, p Place) ([]caller, error) {
	rows, err := q.Store.Query(ctx, `WITH target AS (SELECT s.id, s.name, s.full_name, s.file_id, s.repo_id, s.kind FROM symbol s WHERE s.id = $1),
		others AS (SELECT count(*) AS n FROM symbol s, target t WHERE s.repo_id = t.repo_id AND s.name = t.name AND s.id <> t.id AND s.kind = t.kind)
		SELECT r.name, f.service, f.path, c.line, s.full_name, f.test, s.id, c.receiver, f.id = t.file_id, others.n, t.full_name, t.kind,
			regexp_replace(f.path, '[^/]*$', '') = (SELECT regexp_replace(path, '[^/]*$', '') FROM file WHERE id = t.file_id)
		FROM target t, others, call c JOIN symbol s ON s.id = c.symbol_id JOIN file f ON f.id = c.file_id JOIN repo r ON r.id = f.repo_id
		WHERE c.name = t.name AND f.repo_id = t.repo_id AND s.id <> t.id AND NOT f.test ORDER BY f.path, c.line`, p.symbol)
	if err != nil {
		return nil, err
	}
	var out []caller
	var c caller
	var receiver, full, kind string
	var sameFile, sameFolder bool
	var others int
	_, err = pgx.ForEachRow(rows, []any{&c.Repo, &c.Service, &c.Path, &c.Line, &c.Symbol, &c.Test, &c.symbol, &receiver, &sameFile, &others, &full, &kind, &sameFolder}, func() error {
		owner := ""
		if i := strings.LastIndexByte(full, '.'); i >= 0 {
			owner = full[:i]
			owner = owner[strings.LastIndexByte(owner, '.')+1:]
		}
		last := strings.ToLower(strings.Trim(receiver[strings.LastIndexByte(receiver, '.')+1:], "_()"))
		self := receiver == "" || last == "this" || last == "self" || last == "s" && sameFile
		if caller, _, ok := cutLast(c.Symbol); ok && owner != "" && sameFolder && strings.Contains("."+caller+".", "."+owner+".") && len(last) <= 3 {
			self, sameFile = true, true // a method in Go calls another one of its type
		}
		last, low := dashes.Replace(last), strings.ToLower(dashes.Replace(owner)) // order_cache is an OrderCache
		if parent.MatchString(receiver) {
			last = "" // super(BigHead, self) is the parent of BigHead, and not a Head
		}
		switch {
		case self && sameFile:
			c.sure, c.why = 1, "calls it"
		case self && owner == "" && (sameFolder || others == 0):
			c.sure, c.why = 0.95, "calls it"
		case owner != "" && last != "" && (last == low || len(last) > 3 && (strings.Contains(low, last) || strings.Contains(last, low))):
			c.sure, c.why = 0.9, "calls it on "+receiver
		case others == 0 && !common[strings.ToLower(p.Symbol[strings.LastIndexByte(p.Symbol, '.')+1:])]:
			c.sure, c.why = 0.7, "calls the only function with this name"
		default:
			return nil
		}
		if kind == "class" {
			c.why = "makes one"
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

func cutLast(name string) (before, last string, ok bool) {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return "", name, false
	}
	return name[:i], name[i+1:], true
}

// common are names that also many libraries have.
var common = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("get set add put post delete remove update create find save load open close read write run start stop init new main string len size clear apply call send parse format map filter foreach push pop next then catch log info error debug warn equals hashcode tostring handle execute process test") {
		common[w] = true
	}
}
