package index

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

// registry adds the routes of gateways that find the other programs in a registry,
// as no file has these. They go to all programs of the repository that say their
// name and have an endpoint. A gateway with written routes gets none, as these say
// what is meant.
func registry(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule = $2`, repo, contract.Found); err != nil {
		return err
	}
	type row struct {
		file                             int64
		service, method, key, to, symbol string
		line                             int
		id                               *int64
	}
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.service, l.method, l.key, l.target, l.symbol, l.line, l.symbol_id FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'type' AND l.kind = $2 AND NOT f.test
		AND NOT EXISTS (SELECT FROM link r JOIN file o ON o.id = r.file_id WHERE r.repo_id = $1 AND o.service = f.service AND r.role = 'routes' AND NOT o.test)
		ORDER BY f.path, l.line, l.id`, repo, contract.Registry)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x row, err error) {
		return x, r.Scan(&x.file, &x.service, &x.method, &x.key, &x.to, &x.symbol, &x.line, &x.id)
	})
	if err != nil {
		return err
	}
	gateways := map[string]row{}
	ignored := map[string][]string{}
	prefix := map[string]row{}
	for _, x := range all {
		switch x.method {
		case contract.Finds:
			if _, ok := gateways[x.service]; !ok {
				gateways[x.service] = x
			}
		case contract.Ignores:
			ignored[x.service] = append(ignored[x.service], x.key)
		case contract.Prefix:
			prefix[x.service] = x
		}
	}
	if len(gateways) == 0 {
		return nil
	}
	rows, err = tx.Query(ctx, `SELECT DISTINCT f.service, l.key FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'named' AND NOT f.test AND l.rule NOT IN ($2, $3)
		AND EXISTS (SELECT FROM link p JOIN file o ON o.id = p.file_id WHERE p.repo_id = $1 AND o.service = f.service AND p.role = 'provides' AND p.kind = 'http' AND NOT o.test)
		ORDER BY 1, 2`, repo, contract.Referred, contract.Port)
	if err != nil {
		return err
	}
	type program struct{ Service, Name string }
	programs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[program])
	if err != nil {
		return err
	}
	behind := map[string]bool{}
	for _, p := range programs {
		if _, ok := gateways[p.Service]; !ok {
			behind[p.Service] = true
		}
	}
	// Some projects have the annotation at each program, where it means nothing.
	if len(gateways) > len(behind) {
		return nil
	}
	b := &pgx.Batch{}
	for _, g := range gateways {
		for _, p := range programs {
			if !behind[p.Service] || slices.ContainsFunc(ignored[g.service], func(s string) bool {
				fits, err := path.Match(s, strings.ToLower(p.Name))
				return fits && err == nil
			}) {
				continue
			}
			l, ok := contract.FoundRoute(p.Name, prefix[g.service].key, prefix[g.service].to)
			if !ok {
				continue
			}
			b.Queue(`INSERT INTO link (file_id, repo_id, symbol_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, false, $11, $12, $13)`,
				g.file, repo, g.id, g.symbol, l.Kind, string(l.Role), l.Key, l.Method, l.Path, l.Host, l.To, g.line, l.Rule)
		}
	}
	return tx.SendBatch(ctx, b).Close()
}
