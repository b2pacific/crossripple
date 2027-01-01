package index

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

// netSettings joins the addresses in appsettings.json with the code in .NET that
// gets them by their key.
func netSettings(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule = $2`, repo, contract.Configured); err != nil {
		return err
	}
	type row struct {
		File                             int64
		Service, Method, Key, To, Symbol string
		Line                             int
		ID                               *int64
	}
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.service, l.method, l.key, l.target, l.symbol, l.line, l.symbol_id FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'type' AND l.kind = $2 AND NOT f.test ORDER BY f.path, l.line, l.id`, repo, contract.NetSetting)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return err
	}
	settings := map[string][]row{} // by program
	for _, r := range all {
		if r.Method == contract.Setting {
			settings[r.Service] = append(settings[r.Service], r)
		}
	}
	// find gives the settings of a program that a use can mean.
	find := func(use row, service string) (found []row) {
		keys := map[string]bool{}
		for _, s := range settings[service] {
			if s.Key == use.Key || use.Method == contract.ByProperty && strings.HasSuffix(s.Key, ":"+use.Key) {
				found = append(found, s)
				keys[s.Key] = true
			}
		}
		if len(keys) > 1 { // a property with this name is in more sections
			return nil
		}
		return found
	}
	b := &pgx.Batch{}
	type place struct {
		file         int64
		line         int
		host, target string
	}
	done := map[place]bool{}
	add := func(at row, address string) {
		l, ok := contract.AddressOf(address)
		if p := (place{at.File, at.Line, l.Host, l.Path}); !ok || done[p] {
			return
		} else {
			done[p] = true
		}
		b.Queue(`INSERT INTO link (file_id, repo_id, symbol, symbol_id, kind, role, key, method, path, host, open, target, line, rule)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, '', $12, $13)`,
			at.File, repo, at.Symbol, at.ID, l.Kind, string(l.Role), l.Key, l.Method, l.Path, l.Host, l.Open, at.Line, l.Rule)
	}
	for _, use := range all {
		if use.Method == contract.Setting {
			continue
		}
		if settings[use.Service] != nil {
			for _, s := range find(use, use.Service) {
				add(use, s.To)
			}
			continue
		}
		// A library has no settings. The programs that use it have them.
		for service := range settings {
			for _, s := range find(use, service) {
				add(s, s.To)
			}
		}
	}
	return tx.SendBatch(ctx, b).Close()
}
