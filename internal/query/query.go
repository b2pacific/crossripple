// Package query answers questions from the index.
package query

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/chunk"
	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/store"
)

// A Reader answers questions for someone who may see some repositories.
type Reader struct {
	Store *store.Store
	Embed *embed.Client // can be nil
	// Repos are the repositories that count. nil means all. What is in others is
	// never shown, not even that it is there.
	Repos []string
	// Only is Code or Docs for a search in these, or "" for all.
	Only string
}

// What a search can be limited to.
const (
	Code = "code"
	Docs = "docs"
)

// Within limits the reader further. It never gets more than it has.
func (q Reader) Within(repos []string) Reader {
	if len(repos) == 0 {
		return q
	}
	if q.Repos != nil {
		repos = slices.DeleteFunc(slices.Clone(repos), func(r string) bool { return !slices.Contains(q.Repos, r) })
	}
	q.Repos = append([]string{}, repos...) // empty, but not nil
	return q
}

// A Hit is a piece of code or of a document that fits to a question.
type Hit struct {
	Repo    string  `json:"repo"`
	Path    string  `json:"path"`
	Start   int     `json:"start"`
	End     int     `json:"end"`
	Title   string  `json:"title,omitempty"`
	Service string  `json:"service"`
	Text    string  `json:"text"`
	Doc     bool    `json:"document,omitempty"`
	Score   float64 `json:"score"`
	id      int64
	test    bool
	thread  bool
}

var stop = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("a an the is are was were be do does did how what where which who whom whose when why can could should would will in on at to of for from by with and or not no it its this that these those there here i we you they my our your me us as if then than so into out up down about does has have had get gets") {
		stop[w] = true
	}
}

// Search finds the pieces that fit best to a question or to some words. The
// answer says whether the meaning was compared too, or only the words.
func (q Reader) Search(ctx context.Context, text string, n int) (hits []Hit, semantic bool, err error) {
	if strings.TrimSpace(text) == "" {
		return nil, false, errors.New("there is nothing to search for")
	}
	if q.Only != "" && q.Only != Code && q.Only != Docs {
		return nil, false, fmt.Errorf("a search can be in %s or in %s, not in %q", Code, Docs, q.Only)
	}
	n = min(max(n, 1), 50)
	words, err := q.byWords(ctx, text, 60)
	if err != nil {
		return nil, false, err
	}
	names, err := q.byName(ctx, text, 20)
	if err != nil {
		return nil, false, err
	}
	lists := [][]int64{words, names}
	if q.Embed != nil {
		wait, cancel := context.WithTimeout(ctx, q.Embed.Wait)
		vs, err := q.Embed.Vectors(wait, q.Embed.QueryPrefix, []string{text})
		cancel()
		if err == nil { // a server that is not there must not stop the search
			near, err := q.byVector(ctx, vs[0], 60)
			if err != nil {
				return nil, false, err
			}
			lists, semantic = append(lists, near), true
		}
	}
	// Reciprocal rank fusion: a place near the top of any list counts.
	score := map[int64]float64{}
	for _, l := range lists {
		for i, id := range l {
			score[id] += 1 / float64(20+i)
		}
	}
	ids := make([]int64, 0, len(score))
	for id := range score {
		ids = append(ids, id)
	}
	rows, err := q.Store.Query(ctx, `SELECT c.id, r.name, f.path, c.start_line, c.end_line, c.title, f.service, c.text, f.test, f.doc, f.thread
		FROM chunk c JOIN file f ON f.id = c.file_id JOIN repo r ON r.id = c.repo_id WHERE c.id = ANY($1) AND ($2::text[] IS NULL OR r.name = ANY($2))`, ids, q.Repos)
	if err != nil {
		return nil, false, err
	}
	hits, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (h Hit, err error) {
		err = r.Scan(&h.id, &h.Repo, &h.Path, &h.Start, &h.End, &h.Title, &h.Service, &h.Text, &h.test, &h.Doc, &h.thread)
		h.Score = score[h.id]
		if h.test && !strings.Contains(strings.ToLower(text), "test") {
			h.Score *= 0.6
		}
		return h, err
	})
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].id < hits[j].id
	})
	hits = spread(hits)
	return hits[:min(n, len(hits))], semantic, err
}

// mostOfThread is the number of comments of one discussion that come first.
const mostOfThread = 2

// spread puts the further comments of a discussion behind all other hits. Else a
// long one fills the answer, and the first comments lead to it already.
func spread(hits []Hit) []Hit {
	type place struct{ repo, path string }
	seen := map[place]int{}
	first, rest := make([]Hit, 0, len(hits)), []Hit(nil)
	for _, h := range hits {
		p := place{h.Repo, h.Path}
		if seen[p]++; h.thread && seen[p] > mostOfThread {
			rest = append(rest, h)
		} else {
			first = append(first, h)
		}
	}
	return append(first, rest...)
}

// byWords ranks by the words, where a rare one counts more than a common one.
// Not all of them have to be there, as questions have words that code has not.
func (q Reader) byWords(ctx context.Context, text string, n int) ([]int64, error) {
	var terms []string
	for _, w := range chunk.Words(text) {
		if !stop[w] && !slices.Contains(terms, w) && len(terms) < 24 {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		return nil, nil
	}
	rows, err := q.Store.Query(ctx, `WITH mine AS MATERIALIZED (SELECT id FROM repo WHERE $2::text[] IS NULL OR name = ANY($2)),
		size AS (SELECT greatest(count(*), 1)::float8 AS n FROM chunk WHERE repo_id IN (SELECT id FROM mine)),
		term AS (SELECT DISTINCT plainto_tsquery('english', t) AS q FROM unnest($1::text[]) t),
		weight AS MATERIALIZED (SELECT q, ln(1 + size.n / (1 + (SELECT count(*) FROM chunk c WHERE c.words @@ q AND c.repo_id IN (SELECT id FROM mine)))) AS w FROM term, size WHERE numnode(q) > 0)
		SELECT c.id FROM weight JOIN chunk c ON c.words @@ q WHERE c.repo_id IN (SELECT id FROM mine) AND ($4 = '' OR c.doc = ($4 = 'docs'))
		GROUP BY c.id ORDER BY sum(w * w * ts_rank('{0.1,0.35,0.35,1}', c.words, q, 1)) DESC, c.id LIMIT $3`, terms, q.Repos, n, q.Only)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// byName finds the symbols that are named in the question.
func (q Reader) byName(ctx context.Context, text string, n int) ([]int64, error) {
	if q.Only == Docs {
		return nil, nil
	}
	var names []string
	short := len(strings.Fields(text)) <= 2
	for w := range strings.FieldsFuncSeq(text, func(r rune) bool { return strings.ContainsRune(" \t\n,;:!?()[]{}\"'`#", r) }) {
		if w = strings.Trim(w, "."); len(w) > 2 && !stop[strings.ToLower(w)] {
			// In a sentence, "order" is a word. "createOrder" is a name.
			if !short && len(chunk.Words(w)) == 1 {
				continue
			}
			names = append(names, strings.ToLower(w))
			if i := strings.LastIndexByte(w, '.'); i > 0 {
				names = append(names, strings.ToLower(w[i+1:]))
			}
		}
	}
	rows, err := q.Store.Query(ctx, `SELECT c.id FROM symbol s JOIN chunk c ON c.symbol_id = s.id JOIN repo r ON r.id = s.repo_id
		WHERE lower(s.name) = ANY($1) AND ($2::text[] IS NULL OR r.name = ANY($2))
		ORDER BY lower(s.full_name) = ANY($1) DESC, length(s.name) DESC, c.id LIMIT $3`, names, q.Repos, n)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (q Reader) byVector(ctx context.Context, v []float32, n int) ([]int64, error) {
	// All vectors are compared. That is exact, and fast enough for some hundred
	// thousand pieces.
	rows, err := q.Store.Query(ctx, `SELECT c.id FROM chunk c JOIN vector v ON v.hash = c.hash AND v.model = $1
		WHERE c.repo_id IN (SELECT id FROM repo WHERE $2::text[] IS NULL OR name = ANY($2)) AND ($5 = '' OR c.doc = ($5 = 'docs'))
		ORDER BY v.vector <#> $3::text::halfvec, c.id LIMIT $4`, q.Embed.Model, q.Repos, embed.Text(v), n, q.Only)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// Read returns lines of a file as it is on the disk now. Only files of the
// index can be read. Of a document that is not plain text, it is the text that
// the index has.
func (q Reader) Read(ctx context.Context, repo, path string, start, end int) (text string, from, to, all int, err error) {
	var root string
	var doc bool
	err = q.Store.QueryRow(ctx, `SELECT r.root, f.doc FROM repo r JOIN file f ON f.repo_id = r.id WHERE r.name = $1 AND f.path = $2 AND ($3::text[] IS NULL OR r.name = ANY($3))`, repo, path, q.Repos).Scan(&root, &doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, 0, 0, fmt.Errorf("file %s in %s: %w", path, repo, store.ErrNotFound)
	}
	if err != nil {
		return "", 0, 0, 0, err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("the folder of %s cannot be read", repo)
	}
	defer dir.Close() //nolint:errcheck // only read
	b, err := dir.ReadFile(path)
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("file %s in %s was removed: %w", path, repo, store.ErrNotFound)
	}
	if document.Is(path) || doc && document.IsPage(path) {
		s, err := document.Text(path, b)
		if err != nil && !errors.Is(err, document.ErrCut) {
			return "", 0, 0, 0, fmt.Errorf("%s cannot be read: %w", path, err)
		}
		b = []byte(s)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if end <= 0 {
		end = math.MaxInt
	}
	start, end = max(start, 1), min(end, len(lines))
	if start > end {
		return "", 0, 0, 0, fmt.Errorf("%s has only %d lines", path, len(lines))
	}
	end = min(end, start+1999)
	return strings.Join(lines[start-1:end], "\n"), start, end, len(lines), nil
}
