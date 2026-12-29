package query

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/store"
)

// A Subject is something that others can name: an issue, a pull request or a
// page. Files that are none of these have no key.
type Subject struct {
	Repo   string   `json:"repo"`
	Path   string   `json:"path"`
	Line   int      `json:"line"` // where the name is
	Key    string   `json:"key,omitempty"`
	Title  string   `json:"title"`
	Status string   `json:"status,omitempty"`
	Files  []string `json:"files,omitempty"` // that a pull request changes
}

// An About is what the index knows about a subject from all sources.
type About struct {
	// Subject has only a key if nothing but its name is in the index.
	Subject
	// Names are the subjects that it names, and NamedBy the files that name it.
	Names   []Subject `json:"names"`
	NamedBy []Subject `json:"named_by"`
	Cut     bool      `json:"cut,omitempty"` // there is more
}

const mostSubjects = 50

var commit = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// About joins what the sources say about an issue, a pull request or a page. It
// can be given by its key, such as PAY-12, acme/orders#12 or the beginning of the
// number of a commit, by its address, or by its place in the index.
func (q Reader) About(ctx context.Context, what string) (*About, error) {
	what = strings.TrimSpace(what)
	keys := []string{strings.ToLower(what)}
	if refs := document.Refs(what, ""); len(refs) > 0 {
		// The address of a pull request can have the key of an issue in it, but
		// what stands for itself was found as it is.
		keys = append(keys, refs[len(refs)-1].Key)
	}
	short := "" // of a commit
	if commit.MatchString(what) {
		short = "commit:" + what + "%"
	}
	a := &About{Names: []Subject{}, NamedBy: []Subject{}}
	var id int64
	err := q.Store.QueryRow(ctx, `SELECT f.id, r.name, f.path, coalesce(s.key, ''), coalesce(s.title, ''), coalesce(s.status, ''), p.paths
		FROM file f JOIN repo r ON r.id = f.repo_id LEFT JOIN subject s ON s.file_id = f.id LEFT JOIN pull p ON p.file_id = f.id
		WHERE (lower(s.key) = ANY($1) OR $4 <> '' AND s.key LIKE $4 OR r.name || '/' || f.path = $2) AND ($3::text[] IS NULL OR r.name = ANY($3))
		ORDER BY r.name || '/' || f.path = $2 DESC, r.name LIMIT 1`, keys, what, q.Repos, short).Scan(&id, &a.Repo, &a.Path, &a.Key, &a.Title, &a.Status, &a.Files)
	switch {
	case err == nil:
		a.Line = 1
		if keys = []string{}; a.Key != "" { // nobody can name another file
			keys = append(keys, strings.ToLower(a.Key))
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}

	rows, err := q.Store.Query(ctx, `SELECT DISTINCT ON (m.line, s.key) r.name, f.path, m.line, s.key, s.title, s.status, p.paths
		FROM mention m JOIN subject s ON lower(s.key) = m.key JOIN file f ON f.id = s.file_id JOIN repo r ON r.id = f.repo_id LEFT JOIN pull p ON p.file_id = f.id
		WHERE m.kind = 'ref' AND m.file_id = $1 AND f.id <> $1 AND ($2::text[] IS NULL OR r.name = ANY($2))
		ORDER BY m.line, s.key, r.name LIMIT $3`, id, q.Repos, mostSubjects+1)
	if err != nil {
		return nil, err
	}
	if a.Names, err = a.subjects(rows); err != nil {
		return nil, err
	}
	// First what changes the code, then what people say, then the code itself.
	rows, err = q.Store.Query(ctx, `SELECT r.name, f.path, m.line, coalesce(s.key, ''), coalesce(s.title, m.title), coalesce(s.status, ''), p.paths
		FROM mention m JOIN file f ON f.id = m.file_id JOIN repo r ON r.id = f.repo_id LEFT JOIN subject s ON s.file_id = f.id LEFT JOIN pull p ON p.file_id = f.id
		WHERE m.kind = 'ref' AND m.key = ANY($1) AND f.id <> $2 AND ($3::text[] IS NULL OR r.name = ANY($3))
		ORDER BY p.number IS NULL, p.commit, p.number DESC, s.key IS NULL, NOT f.doc, r.name, f.path LIMIT $4`, keys, id, q.Repos, mostSubjects+1)
	if err != nil {
		return nil, err
	}
	if a.NamedBy, err = a.subjects(rows); err != nil {
		return nil, err
	}
	if id == 0 {
		if len(a.NamedBy) == 0 {
			return nil, fmt.Errorf("%q: %w", what, store.ErrNotFound)
		}
		a.Key = what
	}
	return a, nil
}

func (a *About) subjects(rows pgx.Rows) ([]Subject, error) {
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Subject])
	if err != nil {
		return nil, err
	}
	if len(out) > mostSubjects {
		a.Cut = true
		out = out[:mostSubjects]
	}
	return slices.Concat([]Subject{}, out), nil
}

func (s Subject) write(out io.Writer) {
	fmt.Fprintln(out, strings.TrimRight(fmt.Sprintf("  %s/%s:%d  %s", s.Repo, s.Path, s.Line, s.name()), " "))
	if len(s.Files) > 0 {
		const most = 8
		more := ""
		if n := len(s.Files) - most; n > 0 {
			more = fmt.Sprintf(" and %d more", n)
		}
		fmt.Fprintf(out, "    changes %s%s\n", strings.Join(s.Files[:min(len(s.Files), most)], ", "), more)
	}
}

// name is the title with a key that people know, and the state.
func (s Subject) name() string {
	out := s.Title
	if s.Key != "" && !strings.Contains(s.Key, ":") { // else it is a number that nobody knows
		out = strings.TrimSpace(s.Key + " " + out)
	}
	if s.Status != "" {
		out += " (" + s.Status + ")"
	}
	return out
}

// Write prints it for people.
func (a *About) Write(out io.Writer) {
	if a.Path == "" {
		fmt.Fprintf(out, "%s is not in the index itself, but it is named there.\n", a.Key)
	} else {
		s := a.Subject
		if s.Title == "" {
			s.Title = s.Path
		}
		fmt.Fprintln(out, s.name())
		s.Title, s.Key, s.Status = "", "", ""
		s.write(out)
	}
	if len(a.Names) > 0 {
		fmt.Fprintln(out, "\nIt names:")
	}
	for _, s := range a.Names {
		s.write(out)
	}
	if len(a.NamedBy) > 0 {
		fmt.Fprintln(out, "\nIt is named by:")
	}
	for _, s := range a.NamedBy {
		s.write(out)
	}
	if len(a.Names)+len(a.NamedBy) == 0 {
		fmt.Fprintln(out, "\nNothing else in the index names it.")
	}
	if a.Cut {
		fmt.Fprintln(out, "There is more, but the list is cut here.")
	}
}

// reasons finds the issues and pages that pull requests name. What only a
// comment names is mostly beside the point.
func (q Reader) reasons(ctx context.Context, pulls []Pull) error {
	repos, paths := make([]string, len(pulls)), make([]string, len(pulls))
	for i, p := range pulls {
		repos[i], paths[i] = p.Repo, p.Path
	}
	rows, err := q.Store.Query(ctx, `SELECT x.n, r.name, f.path, s.key, s.title, s.status
		FROM unnest($1::text[], $2::text[]) WITH ORDINALITY AS x(repo, path, n) JOIN repo o ON o.name = x.repo JOIN file g ON g.repo_id = o.id AND g.path = x.path
		JOIN mention m ON m.file_id = g.id AND m.kind = 'ref' AND m.title !~ ' > [^>]*, \d{4}-\d\d-\d\d'
		JOIN subject s ON lower(s.key) = m.key JOIN file f ON f.id = s.file_id JOIN repo r ON r.id = f.repo_id
		WHERE NOT EXISTS (SELECT 1 FROM pull p WHERE p.file_id = f.id) AND f.id <> g.id AND f.path NOT LIKE 'pulls/%' AND ($3::text[] IS NULL OR r.name = ANY($3))
		ORDER BY x.n, m.line, s.key, r.name`, repos, paths, q.Repos)
	if err != nil {
		return err
	}
	var n int
	s := Subject{Line: 1}
	_, err = pgx.ForEachRow(rows, []any{&n, &s.Repo, &s.Path, &s.Key, &s.Title, &s.Status}, func() error {
		if p := &pulls[n-1]; len(p.Reasons) < mostReasons && !slices.ContainsFunc(p.Reasons, func(o Subject) bool { return o.Key == s.Key }) {
			p.Reasons = append(p.Reasons, s)
		}
		return nil
	})
	return err
}

const mostReasons = 5
