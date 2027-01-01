package index

import (
	"context"
	"path"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
)

var notName = regexp.MustCompile(`[^a-z0-9]+`)

// aspire gives the programs the names that the host of .NET Aspire has for them,
// and adds which of them get the address of another one. These links are in the
// file of the host, so target has the program that they are about.
func aspire(ctx context.Context, tx pgx.Tx, repo int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM link WHERE repo_id = $1 AND rule = $2`, repo, contract.Referred); err != nil {
		return err
	}
	type row struct {
		File                  int64
		Path, Method, Key, To string
		Line                  int
	}
	rows, err := tx.Query(ctx, `SELECT l.file_id, f.path, l.method, l.key, l.target, l.line FROM link l JOIN file f ON f.id = l.file_id
		WHERE l.repo_id = $1 AND l.role = 'type' AND l.kind = $2 AND NOT f.test ORDER BY f.path, l.line, l.id`, repo, contract.Aspire)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil || len(all) == 0 {
		return err
	}
	// The programs by their folder and by the name of their project, in which the
	// host has _ for all other signs.
	folders, projects := map[string]string{}, map[string]string{}
	rows, err = tx.Query(ctx, `SELECT path, service FROM file WHERE repo_id = $1 AND path ~ '(\.csproj|(^|/)package\.json|(^|/)(requirements\.txt|pyproject\.toml|go\.mod|pom\.xml))$' ORDER BY path`, repo)
	if err != nil {
		return err
	}
	var file, service string
	if _, err := pgx.ForEachRow(rows, []any{&file, &service}, func() error {
		folders[path.Dir(file)] = service
		if name, ok := strings.CutSuffix(path.Base(file), ".csproj"); ok {
			projects[notName.ReplaceAllString(strings.ToLower(name), "_")] = service
		}
		return nil
	}); err != nil {
		return err
	}
	b := &pgx.Batch{}
	type name struct{ host, name string } // a repository can have more hosts
	services := map[name]string{}
	add := func(r row, role contract.Role, kind, key, host, at, service string) {
		b.Queue(`INSERT INTO link (file_id, repo_id, symbol, kind, role, key, method, path, host, open, target, line, rule)
			VALUES ($1, $2, '', $3, $4, $5, '', $6, $7, false, $8, $9, $10)`, r.File, repo, kind, string(role), key, at, host, service, r.Line, contract.Referred)
	}
	for _, r := range all {
		if r.Method != contract.Resource {
			continue
		}
		s := projects[notName.ReplaceAllString(strings.ToLower(r.To), "_")]
		if strings.Contains(r.To, "/") {
			at := path.Join(path.Dir(r.Path), r.To)
			if s = folders[at]; s == "" {
				s = folders[path.Dir(at)] // it can be the file of the project
			}
		}
		if s != "" {
			services[name{r.Path, r.Key}] = s
			add(r, contract.Named, "name", r.Key, r.Key, "", s)
		}
	}
	for _, r := range all {
		user, used := services[name{r.Path, r.Key}], services[name{r.Path, r.To}]
		if r.Method == contract.Reference && user != "" && used != "" && user != used {
			add(r, contract.Uses, contract.HTTP, "ANY /", r.To, "/", user)
		}
	}
	return tx.SendBatch(ctx, b).Close()
}
