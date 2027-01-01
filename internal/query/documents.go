package query

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/chunk"
	"github.com/b2pacific/crossripple/internal/contract"
)

// A Document is a place in a document that speaks of a part of the code.
type Document struct {
	Repo  string  `json:"repo"`
	Path  string  `json:"path"`
	Line  int     `json:"line"`
	Title string  `json:"title,omitempty"` // the headings above it
	About string  `json:"about"`
	Sure  float64 `json:"sure"`
}

const mostDocuments = 30

// documents finds what speaks of a change: of the functions that change, and of
// the contracts by which others see them. What is behind these has its own
// documents, and they stay right.
func (q Reader) documents(ctx context.Context, im *Impact, roots []*Link) ([]Document, error) {
	var links []contract.Link
	for _, l := range roots {
		links = append(links, l.c)
	}
	var names, owners, abouts []string // of functions, with their repository
	crossed := make([]bool, len(im.Steps))
	for i, s := range im.Steps {
		if s.From < 0 && s.Depth > 0 {
			// It only uses a contract that nothing here provides. That one changes,
			// and not the function.
			crossed[i] = true
			links = append(links, linkOf(s.Via))
			continue
		}
		if s.From >= 0 {
			crossed[i] = crossed[s.From] || s.Via != ""
		}
		switch {
		case s.From < 0 && len(roots) == 0 && s.Symbol != "":
			names, owners, abouts = append(names, strings.ToLower(s.Symbol)), append(owners, s.Repo), append(abouts, s.Symbol)
		case s.From >= 0 && s.Via != "" && !crossed[s.From]:
			links = append(links, linkOf(s.Via))
		}
	}
	out := []Document{}
	add := func(d Document) {
		// One line for each document is enough. The surest one stays.
		for i, o := range out {
			if o.Repo == d.Repo && o.Path == d.Path {
				if d.Sure > o.Sure {
					out[i] = d
				}
				return
			}
		}
		out = append(out, d)
	}

	// Topics and the methods of gRPC and Dubbo are compared by name, as they are.
	var keys, keyAbouts []string
	http := false
	for _, l := range links {
		if l.Kind == contract.HTTP {
			http = true
			continue
		}
		low := strings.ToLower(l.Key)
		keys, keyAbouts = append(keys, low), append(keyAbouts, l.Key)
		if contract.RPC(l.Kind) {
			keys, keyAbouts = append(keys, strings.ReplaceAll(low, "/", ".")), append(keyAbouts, l.Key)
			if _, m, ok := strings.Cut(l.Key, "/"); ok && len(chunk.Words(m)) > 1 {
				keys, keyAbouts = append(keys, strings.ToLower(m)), append(keyAbouts, l.Key)
			}
		}
	}
	if len(keys) > 0 {
		rows, err := q.Store.Query(ctx, `SELECT r.name, f.path, m.line, m.title, x.about, 1::float8
			FROM unnest($1::text[], $2::text[]) AS x(key, about) JOIN mention m ON m.kind = 'name' AND m.key = x.key
			JOIN file f ON f.id = m.file_id JOIN repo r ON r.id = m.repo_id
			WHERE $3::text[] IS NULL OR r.name = ANY($3) ORDER BY r.name, f.path, m.line`, keys, keyAbouts, q.Repos)
		if err := collect(rows, err, add); err != nil {
			return nil, err
		}
	}
	if len(names) > 0 {
		// "OrderService.cancel" names a method, also with a package in front. The
		// last part alone counts only if it is more than one word, as `search` can
		// mean anything, and if the repository of the document has no function of its own with it.
		last := make([]string, len(names))
		for i, about := range abouts {
			_, n, method := cutLast(about)
			low := strings.ToLower(n)
			if !common[low] && len(n) > 3 && (!method || len(chunk.Words(n)) > 1 || strings.Contains(n, "_")) {
				last[i] = low
			}
		}
		rows, err := q.Store.Query(ctx, `SELECT r.name, f.path, m.line, m.title, x.about, CASE WHEN m.key = x.last AND x.last <> x.name THEN 0.7 ELSE 0.9 END::float8
			FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]) AS x(name, last, owner, about)
			JOIN mention m ON m.kind = 'name' AND (m.key = x.last OR position('.' in x.name) > 0 AND (m.key = x.name OR right(m.key, length(x.name) + 1) = '.' || x.name OR position('.' in m.key) > 0 AND right(x.name, length(m.key) + 1) = '.' || m.key))
			JOIN file f ON f.id = m.file_id JOIN repo r ON r.id = m.repo_id
			WHERE ($5::text[] IS NULL OR r.name = ANY($5))
			AND (r.name = x.owner OR NOT EXISTS (SELECT 1 FROM symbol s WHERE s.repo_id = r.id AND lower(s.name) = x.last))
			ORDER BY r.name, f.path, m.line`, names, last, owners, abouts, q.Repos)
		if err := collect(rows, err, add); err != nil {
			return nil, err
		}
	}
	if http {
		rows, err := q.Store.Query(ctx, `SELECT r.name, f.path, m.line, m.title, m.key, m.method, m.path FROM mention m JOIN file f ON f.id = m.file_id JOIN repo r ON r.id = m.repo_id
			WHERE m.kind = 'http' AND ($1::text[] IS NULL OR r.name = ANY($1)) ORDER BY r.name, f.path, m.line`, q.Repos)
		if err != nil {
			return nil, err
		}
		var d Document
		m := contract.Link{Kind: contract.HTTP}
		if _, err := pgx.ForEachRow(rows, []any{&d.Repo, &d.Path, &d.Line, &d.Title, &m.Key, &m.Method, &m.Path}, func() error {
			for _, l := range links {
				// 0.63 is a path without a method that has a prefix in the document.
				if sure, _ := contract.Match(m, l); l.Kind == contract.HTTP && sure > 0.6 {
					d.About, d.Sure = l.Key, sure
					add(d)
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b Document) int {
		return cmp.Or(cmp.Compare(b.Sure, a.Sure), strings.Compare(a.Repo, b.Repo), strings.Compare(a.Path, b.Path))
	})
	return out[:min(len(out), mostDocuments)], nil
}

func collect(rows pgx.Rows, err error, add func(Document)) error {
	if err != nil {
		return err
	}
	var d Document
	_, err = pgx.ForEachRow(rows, []any{&d.Repo, &d.Path, &d.Line, &d.Title, &d.About, &d.Sure}, func() error {
		add(d)
		return nil
	})
	return err
}

// linkOf reads the key of a contract.
func linkOf(key string) contract.Link {
	if method, path, ok := strings.Cut(key, " "); ok {
		return contract.Link{Kind: contract.HTTP, Key: key, Method: method, Path: path}
	}
	if strings.Contains(key, "/") {
		return contract.Link{Kind: contract.GRPC, Key: key}
	}
	return contract.Link{Kind: contract.Topic, Key: key}
}
