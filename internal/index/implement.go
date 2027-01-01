package index

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

type typ struct {
	contract.Link
	file          int64
	path, service string
}

type endpoint struct {
	contract.Link
	id   int64
	uses bool // of a client
}

// types are the controllers, the interfaces and the clients of a repository.
type types struct {
	all       []typ
	byName    map[string][]typ         // the interfaces
	endpoints map[int64][]endpoint     // by file
	clients   map[int64]map[string]typ // by file and symbol
}

// implement gives the endpoints that are written at an interface to the
// controllers that implement it, and the requests of a client to the functions that
// make them, as these can be in other programs. Each file can change without the
// others, so this is done again each time.
func implement(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule IN ($2, $3)`, repo, contract.Implemented, contract.Called); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE link SET role = CASE rule WHEN 'spring' THEN 'provides' ELSE 'uses' END
		WHERE repo_id = $1 AND role = 'declares' AND rule IN ('spring', 'feign')`, repo); err != nil {
		return err
	}
	all, err := readTypes(ctx, tx, repo, `l.method <> 'variable'`, nil)
	if err != nil {
		return err
	}
	ts := types{all: all, byName: map[string][]typ{}, endpoints: map[int64][]endpoint{}, clients: map[int64]map[string]typ{}}
	some := false
	for _, t := range all {
		switch t.Method {
		case contract.Interface:
			ts.byName[t.Key] = append(ts.byName[t.Key], t)
			continue
		case contract.Client:
			if ts.clients[t.file] == nil {
				ts.clients[t.file] = map[string]typ{}
			}
			ts.clients[t.file][t.Symbol] = t
		}
		some = true
	}
	if !some {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT l.id, l.file_id, l.symbol, l.kind, l.role, l.key, l.method, l.path, l.host FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.rule IN ('spring', 'feign') AND NOT f.test ORDER BY l.id`, repo)
	if err != nil {
		return err
	}
	var e endpoint
	var file int64
	if _, err := pgx.ForEachRow(rows, []any{&e.id, &file, &e.Symbol, &e.Kind, &e.Role, &e.Key, &e.Method, &e.Path, &e.Host}, func() error {
		e.uses, e.Role = e.Role == contract.Uses, contract.Provides
		ts.endpoints[file] = append(ts.endpoints[file], e)
		return nil
	}); err != nil {
		return err
	}

	b := &pgx.Batch{}
	var moved []int64
	served := map[int64]bool{} // the endpoints with a controller
	for _, c := range all {
		if c.Method != contract.Controller {
			continue
		}
		for _, e := range ts.inherited(c) {
			served[e.id] = true
			if !e.uses {
				moved = append(moved, e.id)
			}
			if e.Symbol != "" {
				insert(b, repo, c, e.Link, contract.Provides, "", contract.Implemented)
			}
		}
	}
	more, err := ts.called(ctx, tx, b, repo, served)
	if err != nil {
		return err
	}
	// They stay at the interface as a specification.
	b.Queue(`UPDATE link SET role = 'declares' WHERE id = ANY($1)`, append(moved, more...))
	return tx.SendBatch(ctx, b).Close()
}

func readTypes(ctx context.Context, tx pgx.Tx, repo int64, which string, names []string) ([]typ, error) {
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.path, f.service, l.key, l.method, l.path, l.host, l.open, l.target, l.line, l.symbol
		FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'type' AND l.kind = 'type' AND NOT f.test AND `+which+` AND ($2::text[] IS NULL OR l.key = ANY($2)) ORDER BY f.path, l.line, l.id`, repo, names)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (t typ, err error) {
		return t, r.Scan(&t.file, &t.path, &t.service, &t.Key, &t.Method, &t.Path, &t.Host, &t.Open, &t.To, &t.Line, &t.Symbol)
	})
}

// insert adds a link at a method of a type. One that the type only inherits is not
// in its file.
func insert(b *pgx.Batch, repo int64, at typ, l contract.Link, role contract.Role, host, rule string) {
	b.Queue(`INSERT INTO link (file_id, repo_id, symbol_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
		SELECT $1, $2, s.id, $3, $4, $5, $6, $7, $8, $11, false, '', coalesce(s.start_line, $9), $10
		FROM (SELECT 1) one LEFT JOIN (SELECT id, start_line FROM symbol WHERE file_id = $1 AND full_name = $3 ORDER BY id LIMIT 1) s ON true`,
		at.file, repo, l.Symbol, l.Kind, string(role), l.Key, l.Method, l.Path, at.Line, rule, host)
}

// one gives the type that is meant. If there are more, it has to be the one of the
// same program.
func one(all []typ, service string) (typ, bool) {
	if len(all) > 1 {
		all = slices.DeleteFunc(slices.Clone(all), func(t typ) bool { return t.service != service })
	}
	if len(all) != 1 {
		return typ{}, false
	}
	return all[0], true
}

// at are the endpoints that are written at a type itself.
func (ts types) at(t typ) (out []endpoint) {
	for _, e := range ts.endpoints[t.file] {
		if method, ok := strings.CutPrefix(e.Symbol, t.Symbol+"."); ok && !strings.Contains(method, ".") {
			out = append(out, e)
		}
	}
	return out
}

// inherited are the endpoints of the interfaces that a type extends or implements,
// with the path and the symbol that they have there. The symbol is empty if the
// method says itself where it is.
func (ts types) inherited(t typ) (out []endpoint) {
	own := map[string]bool{}
	for _, e := range ts.at(t) {
		own[e.Symbol] = true
	}
	done := map[string]bool{}
	var visit func(x typ)
	visit = func(x typ) {
		for name := range strings.SplitSeq(x.To, ",") {
			i, ok := one(ts.byName[name], x.service)
			if !ok || done[i.path+" "+i.Symbol] {
				continue
			}
			done[i.path+" "+i.Symbol] = true
			for _, e := range ts.at(i) {
				full := t.Symbol + strings.TrimPrefix(e.Symbol, i.Symbol)
				if c, ok := ts.clients[i.file][i.Symbol]; ok {
					e.Link = contract.In(e.Link, c.Link)
				}
				e.Link = contract.Below(e.Link, i.Link, t.Link)
				if e.Symbol = full; own[full] {
					e.Symbol = ""
				}
				out = append(out, e)
			}
			visit(i)
		}
	}
	visit(t)
	return out
}

// called adds the requests that are made with the clients of Feign. In the program
// of the client, a call of its method is enough to find them. It returns the
// requests that nobody makes there, and that count for others now.
func (ts types) called(ctx context.Context, tx pgx.Tx, b *pgx.Batch, repo int64, served map[int64]bool) (moved []int64, err error) {
	byName := map[string][]typ{}
	var names []string
	for _, t := range ts.all {
		if t.Method == contract.Client {
			byName[t.Key] = append(byName[t.Key], t)
			names = append(names, t.Key)
		}
	}
	if names == nil {
		return nil, nil
	}
	fields, err := readTypes(ctx, tx, repo, `l.method = 'variable'`, names)
	if err != nil {
		return nil, err
	}
	type key struct {
		file   int64
		symbol string
	}
	usedBy := map[key][]typ{}
	var files []int64
	for _, f := range fields {
		can := strings.Split(f.Path, ",")
		fits := slices.DeleteFunc(slices.Clone(byName[f.Key]), func(t typ) bool {
			return !slices.ContainsFunc(can, func(p string) bool { return t.path == p || strings.HasSuffix(t.path, "/"+p) })
		})
		if t, ok := one(fits, f.service); ok {
			usedBy[key{t.file, t.Symbol}] = append(usedBy[key{t.file, t.Symbol}], f)
			files = append(files, f.file)
		}
	}
	type call struct {
		name, receiver, symbol string
		id                     int64
		line                   int
	}
	calls := map[int64][]call{}
	rows, err := tx.Query(ctx, `SELECT c.file_id, c.name, c.receiver, c.line, s.id, s.full_name FROM call c JOIN symbol s ON s.id = c.symbol_id
		WHERE c.file_id = ANY($1) ORDER BY c.file_id, c.line, s.id`, files)
	if err != nil {
		return nil, err
	}
	var c call
	var file int64
	if _, err := pgx.ForEachRow(rows, []any{&file, &c.name, &c.receiver, &c.line, &c.id, &c.symbol}, func() error {
		calls[file] = append(calls[file], c)
		return nil
	}); err != nil {
		return nil, err
	}
	for _, t := range ts.all {
		if t.Method != contract.Client {
			continue
		}
		own := ts.at(t)
		i, _ := one(slices.DeleteFunc(slices.Clone(ts.byName[t.Key]), func(x typ) bool { return x.file != t.file || x.Symbol != t.Symbol }), t.service)
		var above []endpoint
		for _, e := range ts.inherited(i) {
			if e.Symbol != "" {
				e.Link = contract.Out(e.Link, t.Link)
				above = append(above, e)
			}
		}
		here, elsewhere, found := false, false, false
		for _, f := range usedBy[key{t.file, t.Symbol}] {
			all := above
			if f.service == t.service {
				here = true
			} else {
				all = slices.Concat(own, above)
			}
			for _, c := range calls[f.file] {
				if strings.TrimPrefix(c.receiver, "this.") != f.To {
					continue
				}
				for _, e := range all {
					if e.Symbol != t.Symbol+"."+c.name {
						continue
					}
					found, elsewhere = true, elsewhere || f.service != t.service
					b.Queue(`INSERT INTO link (file_id, repo_id, symbol_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
						VALUES ($1, $2, $3, $4, $5, 'uses', $6, $7, $8, $9, false, '', $10, $11)`,
						f.file, repo, c.id, c.symbol, e.Kind, e.Key, e.Method, e.Path, t.Host, c.line, contract.Called)
				}
			}
		}
		answered := slices.ContainsFunc(slices.Concat(own, above), func(e endpoint) bool { return served[e.id] })
		if !here && (elsewhere || answered) {
			for _, e := range own {
				moved = append(moved, e.id)
			}
		}
		if !found && !answered {
			for _, e := range above { // it is not known who calls them
				insert(b, repo, t, e.Link, contract.Uses, t.Host, contract.Called)
			}
		}
	}
	return moved, nil
}
