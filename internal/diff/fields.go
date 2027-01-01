package diff

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/source"
	"github.com/b2pacific/crossripple/internal/store"
)

// A FieldChange is a field of an answer, a request or a message that is not
// what it was.
type FieldChange struct {
	*query.Link
	Field string `json:"field"` // with what it is in, such as item.price
	// Change is "removed", "type", or "needed" for one that requests must have now.
	// In .proto files it can also be "renamed", or "number" if that is another one.
	Change string `json:"change"`
	Was    string `json:"was,omitempty"`
	Now    string `json:"now,omitempty"`
	// File and At are where the field is, or was if it is gone.
	File string `json:"field_path"`
	At   int    `json:"field_line"`
	// Users are callers with a sign that it matters to them.
	Users []FieldUser `json:"users"`
}

// A FieldUser is a caller for which a field matters.
type FieldUser struct {
	User
	// Seen is where its code has the name of the field. For a field that is
	// needed there is no such place, which is the problem.
	Seen *query.Place `json:"seen,omitempty"`
}

// Where a field is. Often it is not known, as in a function that uses a type.
const (
	anywhere = ""
	inAnswer = "answer"
	request  = "request"
)

type typeAt struct {
	source.Type
	path string
}

type funcAt struct {
	path string
	source.Symbol
}

// A state is the code of the repository before or after the change.
type state struct {
	service  map[string]string // of a file
	texts    map[string]string
	types    map[string][]typeAt
	funcs    map[string][]funcAt
	shapes   map[string][]source.Shape
	handlers map[contractKey][]funcAt
	paths    []string
	links    []handlerLink
	specs    []string // files that declare contracts
	protos   []string
	declared map[declaration]contract.Operation
	gone     map[string]bool // specs that are not there any more
	partly   map[string]bool // specs that could not be read as a whole
}

type handlerLink struct {
	contractKey
	path, name string
	line       int
}

type field struct {
	source.Field
	path  string
	where string
}

// readState gets what the index knows now. load reads the files later.
func readState(ctx context.Context, s *store.Store, repo string) (*state, error) {
	st := &state{service: map[string]string{}, texts: map[string]string{}, types: map[string][]typeAt{}, funcs: map[string][]funcAt{}, shapes: map[string][]source.Shape{}, handlers: map[contractKey][]funcAt{}}
	rows, err := s.Query(ctx, `SELECT f.path, f.service FROM file f JOIN repo r ON r.id = f.repo_id WHERE r.name = $1 AND NOT f.test ORDER BY f.path`, repo)
	if err != nil {
		return nil, err
	}
	var p, service string
	if _, err := pgx.ForEachRow(rows, []any{&p, &service}, func() error {
		if source.Language(p) != "" {
			st.paths = append(st.paths, p)
			st.service[p] = service
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := st.readSpecs(ctx, s, repo); err != nil {
		return nil, err
	}
	rows, err = s.Query(ctx, `SELECT f.service, l.kind, l.key, h.path, s.full_name, s.start_line FROM link l
		JOIN file f ON f.id = l.file_id JOIN repo r ON r.id = l.repo_id JOIN symbol s ON s.id = l.symbol_id JOIN file h ON h.id = s.file_id
		WHERE r.name = $1 AND l.role = 'provides' AND l.kind NOT IN ('grpc', 'dubbo') AND NOT f.test ORDER BY l.id`, repo)
	if err != nil {
		return nil, err
	}
	var l handlerLink
	_, err = pgx.ForEachRow(rows, []any{&l.service, &l.kind, &l.key, &l.path, &l.name, &l.line}, func() error {
		st.links = append(st.links, l)
		return nil
	})
	return st, err
}

// load reads the types and functions of all files.
func (st *state) load(root string) {
	st.loadSpecs(root)
	paths := st.paths
	type parsed struct {
		text   string
		code   *source.File
		types  []source.Type
		shapes []source.Shape
	}
	all := make([]parsed, len(paths))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := range next {
				b := []byte(strings.ToValidUTF8(string(read(root, paths[i])), ""))
				all[i] = parsed{text: string(b), code: source.Parse(paths[i], b)}
				all[i].types, all[i].shapes = source.Shapes(paths[i], b)
			}
		})
	}
	for i := range paths {
		next <- i
	}
	close(next)
	wg.Wait()
	at := map[string]funcAt{}
	for i, x := range all {
		p := paths[i]
		st.texts[p], st.shapes[p] = x.text, x.shapes
		for _, t := range x.types {
			st.types[t.Name] = append(st.types[t.Name], typeAt{t, p})
		}
		for _, y := range x.code.Symbols {
			if y.Kind != source.Class {
				st.funcs[y.Name] = append(st.funcs[y.Name], funcAt{p, y})
				at[fmt.Sprint(p, "\x00", y.Full, "\x00", y.Start)] = funcAt{p, y}
			}
		}
	}
	for _, l := range st.links {
		if f, ok := at[fmt.Sprint(l.path, "\x00", l.name, "\x00", l.line)]; ok {
			st.handlers[l.contractKey] = append(st.handlers[l.contractKey], f)
		}
	}
}

// find is the type that a name means in a file, or nil if that is not clear.
func (st *state) find(name, from string) *typeAt {
	all := st.types[name]
	for _, near := range []func(p string) bool{
		func(p string) bool { return p == from },
		func(p string) bool { return path.Dir(p) == path.Dir(from) },
		func(p string) bool { return st.service[p] == st.service[from] },
		func(string) bool { return true },
	} {
		var found *typeAt
		n := 0
		for i := range all {
			if near(all[i].path) {
				found = &all[i]
				n++
			}
		}
		if n == 1 {
			return found
		}
		if n > 1 {
			return nil
		}
	}
	return nil
}

var (
	word     = regexp.MustCompile(`[A-Za-z_$][\w$]*`)
	called   = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)
	provided = regexp.MustCompile(`\bDepends\(|@Autowired|@PathVariable|@RequestParam|\[FromServices\]|\[FromRoute\]|@Param\(|@Req\(|@Res\(`)
	decoded  = regexp.MustCompile(`(?:Decode|Bind\w*|ShouldBind\w*|Unmarshal|BodyParser|ReadJSON)\([^)]*?&?\b(\w+)\s*\)`)
)

// parts cuts a function into the text before its parameters, the parameters,
// what stands between them and the body, and the body.
func (st *state) parts(f funcAt) (before, params, result, body string) {
	text := st.texts[f.path]
	if f.To > len(text) || f.From > f.To {
		return "", "", "", ""
	}
	text = text[f.From:f.To]
	i := -1
	if m := regexp.MustCompile(`\b` + regexp.QuoteMeta(f.Name) + `\s*(?:<[^<>()]*>|\[[^\[\]()]*\])?\s*\(`).FindStringIndex(text); m != nil && f.Of < 0 {
		i = m[1]
	}
	if i < 0 {
		return "", "", "", text // a function in a value or without a name
	}
	depth, end := 1, i
	for ; end < len(text) && depth > 0; end++ {
		switch text[end] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	rest := text[end:]
	stop := strings.IndexByte(rest, '{')
	if source.Language(f.path) == "python" {
		stop = strings.Index(rest, ":\n")
	}
	if a := strings.Index(rest, "=>"); a >= 0 && (stop < 0 || a < stop) {
		stop = a
	}
	if stop < 0 {
		stop = len(rest)
	}
	return text[:i], text[i:max(i, end-1)], rest[:stop], rest[stop:]
}

// fields are the ones that a handler sends or gets. typed says whether the
// answer has types, shaped whether all objects that it sends are written there.
func (st *state) fields(f funcAt) (out map[string]field, typed, shaped bool) {
	out = map[string]field{}
	use := func(text, from, where string) (n int) {
		seen := map[string]bool{}
		for _, w := range word.FindAllString(text, -1) {
			if seen[w] {
				continue
			}
			seen[w] = true
			if t := st.find(w, from); t != nil {
				st.flatten(out, *t, "", where, map[string]bool{})
				n++
			}
		}
		return n
	}
	before, params, result, body := st.parts(f)
	n := use(before, f.path, inAnswer) + use(result, f.path, inAnswer)
	for _, p := range splitArgs(params) {
		if !provided.MatchString(p) {
			use(p, f.path, request)
		}
	}
	if n == 0 {
		// What is read from the request is known by the name of its variable.
		got := map[string]bool{}
		for _, m := range decoded.FindAllStringSubmatch(body, -1) {
			got[m[1]] = true
		}
		for v := range got {
			q := regexp.QuoteMeta(v)
			re := regexp.MustCompile(`\bvar\s+` + q + `\s+[\w.*\[\]]+|\b` + q + `\s*:?=\s*(?:&|new\()?[\w.\[\]]+`)
			for _, m := range re.FindAllString(body, -1) {
				use(m, f.path, request)
			}
			body = re.ReplaceAllString(body, "")
		}
		n = use(body, f.path, anywhere)
	}
	open := false
	for _, x := range st.shapes[f.path] {
		if x.Line < f.Start || x.Line > f.End {
			continue
		}
		open = open || x.Open
		shaped = shaped || len(x.Fields) > 0
		st.nest(out, x.Fields, f.path, "", inAnswer, map[string]bool{})
	}
	if n == 0 && !shaped {
		// The answer comes from a function whose result has a type.
		for _, m := range called.FindAllStringSubmatch(body, -1) {
			if fs := st.funcs[m[1]]; len(fs) == 1 && fs[0].Full != f.Full {
				b, _, r, _ := st.parts(fs[0])
				n += use(r, fs[0].path, anywhere)
				if l := source.Language(fs[0].path); l == "java" || l == "csharp" {
					n += use(b, fs[0].path, anywhere)
				}
			}
		}
	}
	return out, n > 0, shaped && !open
}

func splitArgs(s string) []string {
	var out []string
	depth, from := 0, 0
	for i, c := range s {
		switch {
		case strings.ContainsRune("([{<", c):
			depth++
		case strings.ContainsRune(")]}>", c):
			depth--
		case c == ',' && depth <= 0:
			out, from = append(out, s[from:i]), i+1
		}
	}
	return append(out, s[from:])
}

const mostFields = 500

func (st *state) flatten(out map[string]field, t typeAt, in, where string, above map[string]bool) {
	id := t.path + "\x00" + t.Name
	if above[id] || strings.Count(in, ".") >= 4 {
		return
	}
	above[id] = true
	defer delete(above, id)
	for _, b := range t.Bases {
		if x := st.find(b, t.path); x != nil {
			st.flatten(out, *x, in, where, above)
		}
	}
	st.nest(out, t.Fields, t.path, in, where, above)
}

func (st *state) nest(out map[string]field, fs []source.Field, from, in, where string, above map[string]bool) {
	for _, f := range fs {
		if len(out) >= mostFields {
			return
		}
		name := in + f.Name
		if old, ok := out[where+":"+name]; !ok || old.Type == "" {
			out[where+":"+name] = field{f, from, where}
		}
		st.nest(out, f.Fields, from, name+".", where, above)
		for _, w := range word.FindAllString(f.Type, -1) {
			if t := st.find(w, from); t != nil && len(f.Fields) == 0 {
				st.flatten(out, *t, name+".", where, above)
			}
		}
	}
}

var (
	lists   = regexp.MustCompile(`(?i)^(?:\[\]|(?:\w+\.)*(?:i?list|i?enumerable|i?collection|set|array|sequence|tuple|icollection|ireadonlylist)\s*[<\[])|\[\]$`)
	wrapped = regexp.MustCompile(`^(?:Optional|Nullable)\s*[<\[](.*)[>\]]$`)
	scalars = map[string]string{}
)

func init() {
	for kind, names := range map[string]string{
		"text":   "string String str char Character Guid UUID uuid.UUID",
		"number": "int int8 int16 int32 int64 uint uint8 uint16 uint32 uint64 float32 float64 Integer Long long short Short double Double float Float number decimal BigInteger",
		"bool":   "bool boolean Boolean",
	} {
		for n := range strings.FieldsSeq(names) {
			scalars[n] = kind
		}
	}
}

// kind is what a type is in JSON, or "" if that is not sure.
func kind(t string) string {
	t = strings.TrimSpace(t)
	for _, end := range []string{"| null", "| None", "| undefined"} {
		t = strings.TrimSpace(strings.TrimSuffix(t, end))
	}
	t = strings.Trim(t, "?*")
	if m := wrapped.FindStringSubmatch(t); m != nil {
		t = m[1]
	}
	if t != "[]byte" && t != "byte[]" && lists.MatchString(t) {
		return "list"
	}
	return scalars[t]
}

// compareFields looks at the contracts that are there before and after.
func (r *Report) compareFields(ctx context.Context, s *store.Store, before *query.Graph, old, now *state) error {
	users := map[contractKey][]query.Match{}
	links := map[contractKey]*query.Link{}
	for _, m := range before.Matches {
		p := m.Provider
		if p.Repo == r.Repo && !m.Use.Test && (m.Use.Repo != p.Repo || m.Use.Service != p.Service) {
			k := contractKey{p.Service, p.Kind, p.Key}
			users[k], links[k] = append(users[k], m), p
		}
	}
	code := &callers{store: s, texts: map[[2]string][]piece{}}
	keys := slices.SortedFunc(maps.Keys(links), func(a, b contractKey) int {
		return strings.Compare(a.service+" "+a.kind+" "+a.key, b.service+" "+b.kind+" "+b.key)
	})
	for _, k := range keys {
		if len(old.handlers[k]) == 0 || len(now.handlers[k]) == 0 {
			continue
		}
		a, typedBefore, _ := old.allFields(old.handlers[k])
		b, typed, shaped := now.allFields(now.handlers[k])
		var changes []FieldChange
		add := func(f field, name, change, was, is string) {
			changes = append(changes, FieldChange{Link: links[k], Field: name, Change: change, Was: was, Now: is, File: f.path, At: f.Line, Users: []FieldUser{}})
		}
		asked := slices.ContainsFunc(slices.Collect(maps.Keys(a)), func(id string) bool { return strings.HasPrefix(id, request+":") })
		in := map[string]field{} // the fields after the change, wherever they are
		for id, f := range b {
			_, name, _ := strings.Cut(id, ":")
			in[name] = f
		}
		gone := func(name string) bool { _, ok := in[name]; return !ok }
		for _, id := range slices.Sorted(maps.Keys(a)) {
			f := a[id]
			where, name, _ := strings.Cut(id, ":")
			parent := name[:max(0, strings.LastIndexByte(name, '.'))]
			switch {
			case gone(name):
				// If the code does not show any more what it sends, nothing is known.
				if where == request || parent != "" && gone(parent) || !shaped && (f.Type == "" || !typedBefore || !typed) {
					continue
				}
				add(f, name, "removed", "", "")
			default:
				n, ok := b[id]
				if !ok {
					n = in[name]
				}
				if x, y := kind(f.Type), kind(n.Type); x != "" && y != "" && x != y {
					add(n, name, "type", f.Type, n.Type)
				}
			}
		}
		for _, id := range slices.Sorted(maps.Keys(b)) {
			where, name, _ := strings.Cut(id, ":")
			if o, ok := a[id]; where == request && asked && b[id].Needed && !strings.Contains(name, ".") && (!ok || !o.Needed) {
				add(b[id], name, "needed", "", "")
			}
		}
		// One field can be reached in more ways. The shortest says it best.
		slices.SortStableFunc(changes, func(a, b FieldChange) int { return strings.Count(a.Field, ".") - strings.Count(b.Field, ".") })
		done := map[string]bool{}
		for _, c := range changes {
			id := fmt.Sprint(c.Change, c.File, c.At, c.Field[strings.LastIndexByte(c.Field, '.')+1:])
			if done[id] {
				continue
			}
			done[id] = true
			if err := code.need(ctx, &c, users[k]); err != nil {
				return err
			}
			r.Fields = append(r.Fields, c)
		}
	}
	if err := r.compareSpecs(ctx, code, before, old, now); err != nil {
		return err
	}
	slices.SortStableFunc(r.Fields, func(a, b FieldChange) int {
		return cmp.Or(min(1, len(b.Users))-min(1, len(a.Users)), strings.Compare(a.File, b.File), a.At-b.At, strings.Compare(a.Field, b.Field), strings.Compare(a.Change, b.Change))
	})
	return nil
}

func (st *state) allFields(hs []funcAt) (out map[string]field, typed, shaped bool) {
	out, shaped = map[string]field{}, true
	for _, h := range hs {
		fs, t, s := st.fields(h)
		maps.Copy(out, fs)
		typed, shaped = typed || t, shaped && s
	}
	return out, typed, shaped
}

type piece struct {
	path, text string
	line       int
}

// callers has the code of other services, as it is in the index.
type callers struct {
	store *store.Store
	texts map[[2]string][]piece
}

// need fills in who of the callers needs a field that changed.
func (c *callers) need(ctx context.Context, x *FieldChange, uses []query.Match) error {
	for _, m := range uses {
		u := FieldUser{User: User{Place: m.Use.Place, Sure: m.Sure}}
		seen, here, err := c.find(ctx, m.Use.Place, x.Field[strings.LastIndexByte(x.Field, '.')+1:])
		if err != nil {
			return err
		}
		if x.Change == "needed" {
			if seen != nil {
				continue // it seems to send it already
			}
		} else {
			if seen == nil {
				continue
			}
			u.Seen = seen
			if !here {
				u.Sure *= 0.5
			}
		}
		if !slices.ContainsFunc(x.Users, func(o FieldUser) bool { return o.Place == u.Place }) {
			x.Users = append(x.Users, u)
		}
	}
	return nil
}

// find looks for the name of a field, first in the file of a caller and then in
// the rest of its service.
func (c *callers) find(ctx context.Context, p query.Place, name string) (at *query.Place, here bool, err error) {
	k := [2]string{p.Repo, p.Service}
	if _, ok := c.texts[k]; !ok {
		rows, err := c.store.Query(ctx, `SELECT f.path, c.text, c.start_line FROM chunk c JOIN file f ON f.id = c.file_id JOIN repo r ON r.id = f.repo_id
			WHERE r.name = $1 AND f.service = $2 AND NOT f.test AND f.lang = ANY($3) ORDER BY f.path, c.start_line, c.id`, p.Repo, p.Service, source.Languages())
		if err != nil {
			return nil, false, err
		}
		if c.texts[k], err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (x piece, err error) {
			err = r.Scan(&x.path, &x.text, &x.line)
			return x, err
		}); err != nil {
			return nil, false, err
		}
	}
	for _, same := range []bool{true, false} {
		if !same && len(name) < 4 {
			break // "id" is everywhere
		}
		for _, x := range c.texts[k] {
			if (x.path == p.Path) != same {
				continue
			}
			if m := mention(x.path, name).FindStringSubmatchIndex(x.text); m != nil {
				return &query.Place{Repo: p.Repo, Service: p.Service, Path: x.path, Line: x.line + strings.Count(x.text[:m[2]], "\n")}, same, nil
			}
		}
	}
	return nil, false, nil
}

// mention finds a field in the way that a language writes it. A part of a path,
// such as /price, does not count.
func mention(file, name string) *regexp.Regexp {
	var parts []string
	for _, w := range regexp.MustCompile(`[A-Z]?[a-z0-9]+|[A-Z]+`).FindAllString(name, -1) {
		parts = append(parts, strings.ToLower(w))
	}
	pascal := ""
	for _, w := range parts {
		pascal += strings.ToUpper(w[:1]) + w[1:]
	}
	forms := []string{regexp.QuoteMeta(name)}
	if pascal != "" {
		forms = append(forms, strings.Join(parts, "_"), strings.ToLower(pascal[:1])+pascal[1:])
		switch source.Language(file) {
		case "java":
			forms = append(forms, "(?:get|set|is|has|add)"+pascal+"(?:List)?") // the last ones for gRPC
		case "go":
			forms = append(forms, pascal, "Get"+pascal)
		case "csharp":
			forms = append(forms, pascal)
		case "javascript", "typescript":
			forms = append(forms, "(?:get|set|has|add)"+pascal+"(?:List)?")
		}
	}
	if len(name) < 4 {
		// A short name such as id is often a variable, so it has to look like a field.
		n := regexp.QuoteMeta(name)
		return regexp.MustCompile("([.'\"`]" + n + "\\b|\\b(?:get|set)" + pascal + "\\b|(?:^|[^/\\w$.])" + n + "\\??\\s*[:;])")
	}
	return regexp.MustCompile(`(?:^|[^/\w$])(` + strings.Join(forms, "|") + `)(?:$|[^\w$])`)
}

func (r *Report) writeFields(title func(string), out func(string, ...any)) {
	seen, alone := false, false
	last := ""
	for _, c := range r.Fields {
		if len(c.Users) > 0 && !seen {
			seen = true
			title("Fields that changed, and that callers seem to need:")
		}
		if len(c.Users) == 0 && !alone {
			alone, last = true, ""
			title("Fields that changed, but no caller has their name in its code:")
		}
		what := "is gone"
		switch c.Change {
		case "type":
			what = fmt.Sprintf("was %s and is %s", c.Was, c.Now)
		case "needed":
			what = "is needed in requests now"
		case "renamed":
			what = "is now " + c.Now
		case "number":
			what = fmt.Sprintf("had the number %s and has %s", c.Was, c.Now)
		}
		if head := fmt.Sprintf("  %s %s  %s/%s:%d\n", c.Field, what, r.Repo, c.File, c.At); head != last {
			out("%s", head)
			last = head
		}
		out("    of %s\n", c.Key)
		for _, u := range c.Users {
			where := ", and does not seem to send it"
			if u.Seen != nil {
				where = fmt.Sprintf(", which has the name in %s:%d", u.Seen.Path, u.Seen.Line)
			}
			verb := "used by"
			if c.Kind == contract.Topic {
				verb = "read by"
			}
			out("      %s %s%s%s\n", verb, place(u.Place), percent(u.Sure), where)
		}
	}
}
