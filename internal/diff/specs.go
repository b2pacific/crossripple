package diff

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/store"
)

// A declaration is a contract in one file, as there can be copies.
type declaration struct{ path, key string }

func (st *state) readSpecs(ctx context.Context, s *store.Store, repo string) error {
	rows, err := s.Query(ctx, `SELECT f.path, f.lang = 'proto', EXISTS (SELECT 1 FROM link l WHERE l.file_id = f.id AND l.role = 'declares')
		FROM file f JOIN repo r ON r.id = f.repo_id WHERE r.name = $1 AND NOT f.test AND f.lang IN ('proto', 'yaml', 'yml', 'json') ORDER BY f.path`, repo)
	if err != nil {
		return err
	}
	var p string
	var proto, declares bool
	_, err = pgx.ForEachRow(rows, []any{&p, &proto, &declares}, func() error {
		if proto {
			st.protos = append(st.protos, p)
		}
		if declares {
			st.specs = append(st.specs, p)
		}
		return nil
	})
	return err
}

func (st *state) loadSpecs(root string) {
	st.declared, st.gone, st.partly = map[declaration]contract.Operation{}, map[string]bool{}, map[string]bool{}
	texts := map[string]string{}
	text := func(p string) string {
		if _, ok := texts[p]; !ok {
			texts[p] = strings.ToValidUTF8(string(read(root, p)), "")
		}
		return texts[p]
	}
	for _, p := range st.specs {
		all, whole := contract.Operations(p, st.protos, text)
		st.gone[p], st.partly[p] = text(p) == "", !whole
		for _, o := range all {
			st.declared[declaration{p, o.Key}] = o
		}
	}
}

// undeclared finds what is gone from a specification, but not from the code.
func (r *Report) undeclared(before, after *query.Graph, old, now *state) {
	type use struct{ repo, service, path, kind, key string }
	of := func(l *query.Link) use { return use{l.Repo, l.Service, l.Path, l.Kind, l.Key} }
	there, served := map[use]bool{}, map[use]bool{}
	for _, l := range after.Links {
		if l.Role == string(contract.Uses) {
			there[of(l)] = true
		}
	}
	for _, m := range after.Matches {
		// A server of gRPC cannot answer what is not in the file, whatever its code has.
		if m.Provider.Repo == r.Repo && m.Provider.Kind != contract.GRPC && m.Sure >= sureEnough {
			served[of(m.Use)] = true
		}
	}
	fits := map[use][]query.Match{}
	for _, m := range after.Declared(r.Repo) {
		fits[of(m.Use)] = append(fits[of(m.Use)], m)
	}
	said := map[query.Place]bool{}
	for _, x := range r.Removed {
		for _, u := range x.Users {
			said[u.Place] = true
		}
	}
	for _, l := range r.Lost {
		said[l.Place] = true
	}

	at := map[string]int{} // in r.Removed, as copies of a file say the same
	for _, m := range before.Declared(r.Repo) {
		l, u := m.Provider, of(m.Use)
		if !now.lacks(old, declaration{l.Path, l.Key}) || !there[u] || served[u] || said[m.Use.Place] {
			continue
		}
		x := User{Place: m.Use.Place, Sure: m.Sure}
		best, fine := 0.0, false
		for _, n := range fits[u] {
			if n.Provider.Key == l.Key {
				continue // a copy that was not changed
			}
			fine = fine || n.Sure >= m.Sure-0.05
			if n.Sure > best {
				best, x.Now = n.Sure, n.Provider.Key+" in "+n.Provider.Service
			}
		}
		if fine {
			continue
		}
		i, ok := at[l.Key]
		if !ok {
			i = len(r.Removed)
			at[l.Key] = i
			r.Removed = append(r.Removed, Removed{Link: l})
		}
		if !slices.ContainsFunc(r.Removed[i].Users, func(o User) bool { return o.Place == x.Place }) {
			r.Removed[i].Users = append(r.Removed[i].Users, x)
		}
	}
	r.sortRemoved()
}

// lacks says whether a contract was taken out of a file, and not only moved.
func (st *state) lacks(old *state, d declaration) bool {
	if _, ok := old.declared[d]; !ok || st.partly[d.path] {
		return false
	}
	if _, ok := st.declared[d]; ok {
		return false
	}
	for o := range st.declared {
		// If the whole file is gone, a copy that was there before is enough.
		if _, before := old.declared[o]; o.key == d.key && (!before || st.gone[d.path]) {
			return false
		}
	}
	return true
}

// compareSpecs looks at the fields in OpenAPI and .proto files.
func (r *Report) compareSpecs(ctx context.Context, code *callers, before *query.Graph, old, now *state) error {
	if len(old.declared) == 0 {
		return nil
	}
	var order []*query.Link
	users := map[*query.Link][]query.Match{}
	for _, m := range before.Declared(r.Repo) {
		if _, ok := users[m.Provider]; !ok {
			order = append(order, m.Provider)
		}
		users[m.Provider] = append(users[m.Provider], m)
	}
	for _, l := range order {
		at := declaration{l.Path, l.Key}
		a, ok := old.declared[at]
		b, still := now.declared[at]
		if !ok || !still {
			continue
		}
		for _, c := range slices.Concat(changes(l, a.Request, b.Request, true), changes(l, a.Answer, b.Answer, false)) {
			if err := code.need(ctx, &c, users[l]); err != nil {
				return err
			}
			// The code of the handler, or a copy of the file, can say the same.
			if !slices.ContainsFunc(r.Fields, func(o FieldChange) bool { return same(o, c) }) {
				r.Fields = append(r.Fields, c)
			}
		}
	}
	return nil
}

func same(a, b FieldChange) bool {
	if a.Field != b.Field || a.Change != b.Change {
		return false
	}
	return a.Key == b.Key || slices.ContainsFunc(a.Users, func(x FieldUser) bool {
		return slices.ContainsFunc(b.Users, func(y FieldUser) bool { return x.Place == y.Place })
	})
}

// changes compares what a specification says about one direction.
func changes(l *query.Link, old, now contract.Content, asked bool) (out []FieldChange) {
	add := func(f contract.Field, name, change, was, is string) {
		out = append(out, FieldChange{Link: l, Field: name, Change: change, Was: was, Now: is, File: f.File, At: f.Line, Users: []FieldUser{}})
	}
	index := func(c contract.Content) map[string]contract.Field {
		m := map[string]contract.Field{}
		for _, f := range c.Fields {
			m[f.Name] = f
		}
		return m
	}
	parent := func(name string) string { return name[:strings.LastIndexByte(name, '.')+1] }
	had, has := index(old), index(now)
	grpc := l.Kind == contract.GRPC
	for _, f := range old.Fields {
		n, ok := has[f.Name]
		if !ok {
			in := parent(f.Name)
			if _, above := has[strings.TrimSuffix(in, ".")]; in != "" && !above || !now.Knows(f.Name) {
				continue // that is said already, or nothing is known
			}
			// A JSON server can leave out what it does not know. A client of gRPC
			// is made from the file, and does not build any more.
			if asked && !grpc {
				continue
			}
			i := slices.IndexFunc(now.Fields, func(x contract.Field) bool {
				_, before := had[x.Name]
				return grpc && !before && x.Number == f.Number && parent(x.Name) == in
			})
			if i >= 0 {
				x := now.Fields[i]
				add(x, f.Name, "renamed", "", x.Name[len(in):])
			} else {
				add(f, f.Name, "removed", "", "")
			}
			continue
		}
		switch {
		case f.Kind != "" && n.Kind != "" && f.Kind != n.Kind:
			add(n, f.Name, "type", f.Type, n.Type)
		case f.Number != n.Number:
			add(n, f.Name, "number", strconv.Itoa(f.Number), strconv.Itoa(n.Number))
		}
	}
	for _, f := range now.Fields {
		// Nobody has to send a field that is in one which can be left out.
		if o, ok := had[f.Name]; asked && f.Needed && !strings.Contains(f.Name, ".") && (ok && !o.Needed || !ok && old.Knows(f.Name)) {
			add(f, f.Name, "needed", "", "")
		}
	}
	return out
}
