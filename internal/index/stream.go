package index

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

// stream joins the settings of Spring Cloud Stream with the code of the same
// program. Each of them can change without the other, so this is done again each
// time.
func stream(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule = $2`, repo, contract.Streamed); err != nil {
		return err
	}
	type place struct {
		file    int64
		service string
		name    string
		method  string
		topics  string
		line    int
		symbol  string
		id      *int64
	}
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.service, l.key, l.method, l.target, l.line, l.symbol, l.symbol_id FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'type' AND l.kind = 'stream' AND NOT f.test ORDER BY f.path, l.line, l.id`, repo)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p place, err error) {
		return p, r.Scan(&p.file, &p.service, &p.name, &p.method, &p.topics, &p.line, &p.symbol, &p.id)
	})
	if err != nil || len(all) == 0 {
		return err
	}
	type key struct{ service, name string }
	topics := map[key][]string{}
	for _, p := range all {
		if p.method != contract.Binding {
			continue
		}
		k := key{p.service, p.name}
		topics[k] = append(topics[k], strings.FieldsFunc(p.topics, func(r rune) bool { return r == ',' })...)
	}
	b := &pgx.Batch{}
	type done struct {
		file  int64
		line  int
		role  contract.Role
		topic string
	}
	seen := map[done]bool{}
	type side struct {
		key
		role contract.Role
	}
	inCode := map[side]bool{}
	add := func(p place, role contract.Role) {
		k := key{p.service, p.name}
		ts, ok := topics[k]
		if !ok {
			ts = []string{p.name} // Spring takes the name if the settings say nothing
		}
		for _, t := range ts {
			d := done{p.file, p.line, role, t}
			if seen[d] {
				continue
			}
			seen[d] = true
			b.Queue(`INSERT INTO link (file_id, repo_id, symbol_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
				VALUES ($1, $2, $3, $4, 'topic', $5, $6, '', '', '', false, '', $7, $8)`, p.file, repo, p.id, p.symbol, string(role), t, p.line, contract.Streamed)
		}
	}
	// behind gives the place of a function. An interface can have it too, but
	// only the class has its code.
	behind := func(p place, function string) (place, bool, error) {
		rows, err := tx.Query(ctx, `SELECT s.file_id, s.start_line, s.id, s.full_name, c.id IS NOT NULL FROM symbol s JOIN file f ON f.id = s.file_id
			LEFT JOIN symbol c ON c.file_id = s.file_id AND c.kind = 'class' AND c.full_name || '.' || s.name = s.full_name AND c.signature ~ '\minterface\M'
			WHERE s.repo_id = $1 AND f.service = $2 AND s.kind <> 'class' AND s.name = $3 AND NOT f.test ORDER BY c.id IS NOT NULL, s.id`, repo, p.service, function)
		if err != nil {
			return p, false, err
		}
		type found struct {
			file, id int64
			line     int
			symbol   string
			abstract bool
		}
		fs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x found, err error) {
			return x, r.Scan(&x.file, &x.line, &x.id, &x.symbol, &x.abstract)
		})
		if err != nil || len(fs) == 0 || len(fs) > 1 && fs[0].abstract == fs[1].abstract {
			return p, false, err
		}
		p.file, p.line, p.id, p.symbol = fs[0].file, fs[0].line, &fs[0].id, fs[0].symbol
		return p, true, nil
	}
	for _, p := range all {
		function, role := contract.OfFunction(p.name)
		if p.method != contract.Alias || role == "" {
			continue
		}
		p, ok, err := behind(p, function)
		if err != nil {
			return err
		}
		if !ok {
			p.symbol = function
		}
		p.name = p.topics
		inCode[side{key{p.service, p.name}, role}] = true
		add(p, role)
	}
	for _, p := range all {
		role := contract.Uses
		switch p.method {
		case contract.Writes:
			role = contract.Provides
		case contract.Reads:
		default:
			continue
		}
		inCode[side{key{p.service, p.name}, role}] = true
		add(p, role)
	}
	type line struct {
		file int64
		line int
	}
	known := map[line]bool{}
	sameName := map[key]int{}
	for _, p := range all {
		switch p.method {
		case contract.Writes:
			known[line{p.file, p.line}] = true
		case contract.ToRead, contract.ToWrite:
			_, method := ofType(p.symbol)
			sameName[key{p.service, method}]++
		}
	}
	// callersOf gives the places that ask for a channel. More interfaces can have a
	// method with the same name, so the type of the variable has to be right.
	callersOf := func(p place) ([]place, error) {
		owner, method := ofType(p.symbol)
		rows, err := tx.Query(ctx, `SELECT c.file_id, c.line, s.id, s.full_name, c.receiver, s.signature,
				ARRAY(SELECT v.key FROM link v WHERE v.file_id = c.file_id AND v.method = 'variable' AND v.target = regexp_replace(c.receiver, '^this\.', ''))
			FROM call c JOIN symbol s ON s.id = c.symbol_id JOIN file f ON f.id = c.file_id
			WHERE f.repo_id = $1 AND f.service = $2 AND c.name = $3 AND NOT f.test ORDER BY f.path, c.line`, repo, p.service, method)
		if err != nil {
			return nil, err
		}
		var out []place
		var receiver, signature string
		var types []string
		c := place{service: p.service, name: p.name}
		var id int64
		_, err = pgx.ForEachRow(rows, []any{&c.file, &c.line, &id, &c.symbol, &receiver, &signature, &types}, func() error {
			if known[line{c.file, c.line}] {
				return nil
			}
			if t := contract.Parameter(signature, strings.TrimPrefix(receiver, "this.")); t != "" {
				types = []string{t}
			}
			fits := len(types) == 0 && sameName[key{p.service, method}] == 1
			for _, t := range types {
				_, t = ofType(t)
				fits = fits || t == owner
			}
			if fits {
				at := id
				x := c
				x.id = &at
				out = append(out, x)
			}
			return nil
		})
		return out, err
	}
	// Who asks for a channel reads or writes there, if nothing else is known.
	for _, p := range all {
		role := contract.Uses
		switch p.method {
		case contract.ToWrite:
			role = contract.Provides
		case contract.ToRead:
		default:
			continue
		}
		k := side{key{p.service, p.name}, role}
		if role == contract.Uses && inCode[k] {
			continue
		}
		inCode[k] = true
		callers, err := callersOf(p)
		if err != nil {
			return err
		}
		if len(callers) == 0 {
			callers = []place{p}
		}
		for _, c := range callers {
			add(c, role)
		}
	}
	// A function such as orders is behind orders-in-0, and no code says so.
	for _, p := range all {
		function, role := contract.OfFunction(p.name)
		if p.method != contract.Binding || role == "" || inCode[side{key{p.service, p.name}, role}] {
			continue
		}
		p, ok, err := behind(p, function)
		if err != nil {
			return err
		}
		if !ok && function != p.name {
			p.symbol = function
		}
		add(p, role)
	}
	return tx.SendBatch(ctx, b).Close()
}

// ofType cuts Outer.Type.method into the name of the type and the one of the method.
func ofType(full string) (owner, name string) {
	i := strings.LastIndexByte(full, '.')
	if i < 0 {
		return "", full
	}
	return full[strings.LastIndexByte(full[:i], '.')+1 : i], full[i+1:]
}
