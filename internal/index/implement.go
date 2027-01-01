package index

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

// implement gives the endpoints that are written at an interface to the
// controllers that implement it, as these can be in other programs. Both can
// change without the other file, so this is done again each time.
func implement(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule = $2`, repo, contract.Implemented); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE link SET role = 'provides' WHERE repo_id = $1 AND role = 'declares' AND rule = 'spring'`, repo); err != nil {
		return err
	}
	type typ struct {
		contract.Link
		file    int64
		service string
	}
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.service, l.key, l.method, l.path, l.open, l.target, l.line, l.symbol
		FROM link l JOIN file f ON f.id = l.file_id WHERE l.repo_id = $1 AND l.role = 'type' AND NOT f.test ORDER BY f.path, l.line`, repo)
	if err != nil {
		return err
	}
	types, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (t typ, err error) {
		return t, r.Scan(&t.file, &t.service, &t.Key, &t.Method, &t.Path, &t.Open, &t.To, &t.Line, &t.Symbol)
	})
	if err != nil {
		return err
	}
	byName := map[string][]typ{}
	some := false
	for _, t := range types {
		if t.Method == contract.Interface {
			byName[t.Key] = append(byName[t.Key], t)
		}
		some = some || t.Method == contract.Controller
	}
	if !some {
		return nil
	}
	// find gives the interface with a name. If there are more, it has to be the one
	// of the same program.
	find := func(name, service string) (typ, bool) {
		all := byName[name]
		if len(all) > 1 {
			all = slices.DeleteFunc(slices.Clone(all), func(t typ) bool { return t.service != service })
		}
		if len(all) != 1 {
			return typ{}, false
		}
		return all[0], true
	}

	type endpoint struct {
		contract.Link
		id int64
	}
	rows, err = tx.Query(ctx, `SELECT l.id, l.file_id, l.symbol, l.kind, l.role, l.key, l.method, l.path FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'provides' AND l.rule = 'spring' AND NOT f.test ORDER BY l.id`, repo)
	if err != nil {
		return err
	}
	at := map[int64][]endpoint{}
	var e endpoint
	var file int64
	if _, err := pgx.ForEachRow(rows, []any{&e.id, &file, &e.Symbol, &e.Kind, &e.Role, &e.Key, &e.Method, &e.Path}, func() error {
		at[file] = append(at[file], e)
		return nil
	}); err != nil {
		return err
	}

	b := &pgx.Batch{}
	var moved []int64
	for _, c := range types {
		if c.Method != contract.Controller {
			continue
		}
		own := map[string]bool{} // methods that say themselves where they are
		for _, e := range at[c.file] {
			own[e.Symbol] = true
		}
		done := map[string]bool{}
		var visit func(t typ)
		visit = func(t typ) {
			for name := range strings.SplitSeq(t.To, ",") {
				i, ok := find(name, t.service)
				if !ok || done[i.Symbol] {
					continue
				}
				done[i.Symbol] = true
				for _, e := range at[i.file] {
					method, ok := strings.CutPrefix(e.Symbol, i.Symbol+".")
					if !ok || strings.Contains(method, ".") {
						continue
					}
					moved = append(moved, e.id)
					full := c.Symbol + "." + method
					if own[full] {
						continue
					}
					l := contract.Below(e.Link, i.Link, c.Link)
					// A method that the interface has itself is not in the class.
					b.Queue(`INSERT INTO link (file_id, repo_id, symbol_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
						SELECT $1, $2, s.id, $3, $4, $5, $6, $7, $8, '', false, '', coalesce(s.start_line, $9), $10
						FROM (SELECT 1) one LEFT JOIN (SELECT id, start_line FROM symbol WHERE file_id = $1 AND full_name = $3 ORDER BY id LIMIT 1) s ON true`,
						c.file, repo, full, l.Kind, string(l.Role), l.Key, l.Method, l.Path, c.Line, contract.Implemented)
				}
				visit(i)
			}
		}
		visit(c)
	}
	// They stay at the interface as a specification.
	b.Queue(`UPDATE link SET role = 'declares' WHERE id = ANY($1)`, moved)
	return tx.SendBatch(ctx, b).Close()
}
