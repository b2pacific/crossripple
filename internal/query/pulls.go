package query

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// A Pull is a pull request, or a commit, that touches the same files as a change.
type Pull struct {
	Repo   string   `json:"repo"`
	Path   string   `json:"path"`             // of its text
	Number int      `json:"number,omitempty"` // not of a commit
	Title  string   `json:"title"`
	Status string   `json:"status"`
	Files  []string `json:"files"` // that both have
	// Reasons are the issues and pages that it names.
	Reasons []Subject `json:"reasons"`
}

const mostPulls = 5

// pulls finds who worked on the files of a change before, or does now. Commits
// that name a pull request in the index are left out, as that one says more.
func (q Reader) pulls(ctx context.Context, im *Impact, commits bool) ([]Pull, error) {
	var repos, paths []string
	for _, s := range im.Steps {
		if s.From < 0 && s.Depth == 0 {
			repos, paths = append(repos, s.Repo), append(paths, s.Path)
		}
	}
	rows, err := q.Store.Query(ctx, `WITH changed AS (SELECT DISTINCT r.remotes, r.prefix || x.path AS path FROM unnest($1::text[], $2::text[]) AS x(repo, path) JOIN repo r ON r.name = x.repo)
		SELECT r.name, f.path, p.number, p.title, p.status, array_agg(DISTINCT c.path ORDER BY c.path)
		FROM changed c JOIN pull p ON p.paths @> ARRAY[c.path] JOIN repo r ON r.id = p.repo_id AND r.remotes && c.remotes JOIN file f ON f.id = p.file_id
		WHERE p.commit = $5 AND ($3::text[] IS NULL OR r.name = ANY($3))
		AND NOT (p.commit AND EXISTS (SELECT 1 FROM mention m JOIN subject s ON lower(s.key) = m.key JOIN pull o ON o.file_id = s.file_id AND NOT o.commit JOIN repo t ON t.id = o.repo_id
			WHERE m.file_id = p.file_id AND m.kind = 'ref' AND ($3::text[] IS NULL OR t.name = ANY($3))))
		GROUP BY r.name, f.path, p.number, p.title, p.status ORDER BY p.number DESC, r.name LIMIT $4`, repos, paths, q.Repos, mostPulls, commits)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Pull, error) {
		p := Pull{Reasons: []Subject{}}
		err := row.Scan(&p.Repo, &p.Path, &p.Number, &p.Title, &p.Status, &p.Files)
		if commits {
			p.Number = 0
		}
		return p, err
	})
	if err != nil || len(out) == 0 {
		return []Pull{}, err
	}
	return out, q.reasons(ctx, out)
}
