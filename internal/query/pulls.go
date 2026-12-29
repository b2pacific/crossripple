package query

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// A Pull is a pull request that touches the same files as a change.
type Pull struct {
	Repo   string   `json:"repo"`
	Path   string   `json:"path"` // of its text
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Status string   `json:"status"`
	Files  []string `json:"files"` // that both have
	// Reasons are the issues and pages that it names.
	Reasons []Subject `json:"reasons"`
}

const mostPulls = 5

// pulls finds who worked on the files of a change before, or does now.
func (q Reader) pulls(ctx context.Context, im *Impact) ([]Pull, error) {
	var repos, paths []string
	for _, s := range im.Steps {
		if s.From < 0 {
			repos, paths = append(repos, s.Repo), append(paths, s.Path)
		}
	}
	rows, err := q.Store.Query(ctx, `WITH changed AS (SELECT DISTINCT r.remotes, r.prefix || x.path AS path FROM unnest($1::text[], $2::text[]) AS x(repo, path) JOIN repo r ON r.name = x.repo)
		SELECT r.name, f.path, p.number, p.title, p.status, array_agg(DISTINCT c.path ORDER BY c.path)
		FROM changed c JOIN pull p ON p.paths @> ARRAY[c.path] JOIN repo r ON r.id = p.repo_id AND r.remotes && c.remotes JOIN file f ON f.id = p.file_id
		WHERE $3::text[] IS NULL OR r.name = ANY($3)
		GROUP BY r.name, f.path, p.number, p.title, p.status ORDER BY p.number DESC, r.name LIMIT $4`, repos, paths, q.Repos, mostPulls)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Pull, error) {
		p := Pull{Reasons: []Subject{}}
		err := row.Scan(&p.Repo, &p.Path, &p.Number, &p.Title, &p.Status, &p.Files)
		return p, err
	})
	if err != nil || len(out) == 0 {
		return []Pull{}, err
	}
	return out, q.reasons(ctx, out)
}
