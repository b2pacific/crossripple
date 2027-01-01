// Package diff says what a change in one repository can break in the others.
package diff

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/source"
	"github.com/b2pacific/crossripple/internal/store"
)

// A Report is what a change does to others.
type Report struct {
	Repo string `json:"repo"`
	Base string `json:"base"` // the commit that the folder is compared with
	// Removed are the contracts that are gone, or have another name now.
	Removed []Removed `json:"removed"`
	// Lost are calls of the change for which no endpoint was found.
	Lost []*query.Link `json:"lost"`
	// Fields are the parts of requests, answers and messages that changed.
	Fields []FieldChange `json:"fields"`
	// Affected are places in other programs that depend on a changed function.
	Affected []Affected `json:"affected"`
	Cut      bool       `json:"cut,omitempty"` // more is affected
}

// Removed is a contract that was provided before the change.
type Removed struct {
	*query.Link
	// Users are places in other repositories that need it.
	Users []User `json:"users"`
}

// A User is a place that breaks.
type User struct {
	query.Place
	Sure float64 `json:"sure"`
	// Now is what fits best after the change, if anything does.
	Now string `json:"now,omitempty"`
}

// Affected is a place that depends on a changed function.
type Affected struct {
	query.Place
	Via     string      `json:"via"`
	Sure    float64     `json:"sure"`
	Changed query.Place `json:"changed"`
}

// sureEnough is how sure a user has to be to count as broken.
const sureEnough = 0.5

// Broken says whether the change surely enough breaks something.
func (r *Report) Broken() bool {
	return len(r.Lost) > 0 || slices.ContainsFunc(r.Fields, func(x FieldChange) bool {
		return slices.ContainsFunc(x.Users, func(u FieldUser) bool { return u.Sure >= sureEnough })
	}) || slices.ContainsFunc(r.Removed, func(x Removed) bool {
		return slices.ContainsFunc(x.Users, func(u User) bool { return u.Sure >= sureEnough })
	})
}

// Run compares the files in a folder with the commit at which its work began.
// The other repositories come from the index, which stays as it is.
func Run(ctx context.Context, s *store.Store, rules contract.Rules, repo, root, base string) (*Report, error) {
	commit, err := baseOf(ctx, root, base)
	if err != nil {
		return nil, err
	}
	old, err := os.MkdirTemp("", "crossripple-diff-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(old) //nolint:errcheck // only copies
	files, err := checkout(ctx, root, commit, old)
	if err != nil {
		return nil, err
	}
	r := &Report{Repo: repo, Base: commit, Removed: []Removed{}, Lost: []*query.Link{}, Fields: []FieldChange{}, Affected: []Affected{}}
	err = s.Try(ctx, func(s *store.Store) error {
		q := query.Reader{Store: s}
		if _, err := index.Files(ctx, s, rules, repo, old, files); err != nil {
			return err
		}
		before, err := q.Graph(ctx)
		if err != nil {
			return err
		}
		was, err := readState(ctx, s, repo)
		if err != nil {
			return err
		}
		done, err := index.Run(ctx, s, rules, repo, root)
		if err != nil || done.Changed+done.Removed == 0 {
			return err
		}
		after, err := q.Graph(ctx)
		if err != nil {
			return err
		}
		r.compare(before, after)
		now, err := readState(ctx, s, repo)
		if err != nil {
			return err
		}
		// A specification that has all of its paths in other files now does not
		// declare anything by itself.
		for _, p := range was.specs {
			if !slices.Contains(now.specs, p) {
				now.specs = append(now.specs, p)
			}
		}
		was.load(old)
		now.load(root)
		r.undeclared(before, after, was, now)
		if err := r.compareFields(ctx, s, before, was, now); err != nil {
			return err
		}

		rows, err := s.Query(ctx, `SELECT f.path FROM file f JOIN repo r ON r.id = f.repo_id WHERE r.name = $1 AND NOT f.test ORDER BY f.path`, repo)
		if err != nil {
			return err
		}
		var fs []query.Function
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return err
			}
			fs = append(fs, changed(p, read(old, p), read(root, p))...)
		}
		if err := rows.Err(); err != nil || len(fs) == 0 {
			return err
		}
		im, err := q.ImpactOf(ctx, repo, fs)
		if err != nil {
			return err
		}
		r.affected(im)
		return nil
	})
	return r, err
}

func read(root, path string) []byte {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer dir.Close() //nolint:errcheck // only read
	b, err := dir.ReadFile(filepath.FromSlash(path))
	if err != nil {
		return nil // a new file
	}
	return bytes.ReplaceAll(source.Decode(b), []byte("\r\n"), []byte("\n")) // as the index reads it
}

// changed lists the functions that a file had before and that are different now.
// Only spaces and line breaks do not count.
func changed(path string, before, after []byte) []query.Function {
	if before == nil || source.Language(path) == "" || string(before) == string(after) {
		return nil
	}
	texts := func(b []byte) (map[string]string, []string) {
		f := source.Parse(path, b)
		out := map[string]string{}
		var names []string
		for _, s := range f.Symbols {
			if s.Kind == source.Class {
				continue
			}
			if _, ok := out[s.Full]; !ok {
				names = append(names, s.Full)
			}
			out[s.Full] += strings.Join(strings.Fields(string(b[s.From:s.To])), " ") + "\n"
		}
		return out, names
	}
	old, _ := texts(before)
	now, names := texts(after)
	var out []query.Function
	for _, n := range names {
		if t, ok := old[n]; ok && t != now[n] {
			out = append(out, query.Function{Path: path, Name: n})
		}
	}
	return out
}

type contractKey struct{ service, kind, key string }

type useKey struct {
	repo, path, kind, key string
	line                  int
}

func (r *Report) compare(before, after *query.Graph) {
	provided := func(g *query.Graph) (own map[contractKey]bool, any map[contractKey]bool) {
		own, any = map[contractKey]bool{}, map[contractKey]bool{}
		for _, l := range g.Links {
			if l.Repo == r.Repo && !l.Test && l.Role == string(contract.Provides) {
				own[contractKey{l.Service, l.Kind, l.Key}] = true
				any[contractKey{"", l.Kind, l.Key}] = true
			}
		}
		return own, any
	}
	use := func(l *query.Link) useKey { return useKey{l.Repo, l.Path, l.Kind, l.Key, l.Line} }
	own, inRepo := provided(after)
	fits := map[useKey][]query.Match{}
	for _, m := range after.Matches {
		fits[use(m.Use)] = append(fits[use(m.Use)], m)
	}
	done := map[contractKey]bool{}
	for _, l := range before.Links {
		k := contractKey{l.Service, l.Kind, l.Key}
		if l.Repo != r.Repo || l.Test || l.Role != string(contract.Provides) || strings.HasSuffix(l.Key, "/*") || own[k] || done[k] {
			continue
		}
		done[k] = true
		x := Removed{Link: l, Users: []User{}}
		for _, m := range before.Matches {
			p := m.Provider
			if (contractKey{p.Service, p.Kind, p.Key}) != k || p.Repo != r.Repo || m.Use.Repo == r.Repo || m.Use.Test {
				continue
			}
			u := User{Place: m.Use.Place, Sure: m.Sure}
			best, fine := 0.0, false
			for _, n := range fits[use(m.Use)] {
				// Of a gRPC server only the name is there, but not the method.
				if strings.HasSuffix(n.Provider.Key, "/*") {
					continue
				}
				fine = fine || n.Provider.Repo == r.Repo && n.Sure >= m.Sure-0.05
				if n.Sure > best {
					best, u.Now = n.Sure, n.Provider.Key+" in "+n.Provider.Service
				}
			}
			if !fine && !slices.ContainsFunc(x.Users, func(o User) bool { return o.Place == u.Place }) {
				x.Users = append(x.Users, u)
			}
		}
		// Another program of the repository can have it now.
		if len(x.Users) > 0 || !inRepo[contractKey{"", l.Kind, l.Key}] {
			r.Removed = append(r.Removed, x)
		}
	}
	r.sortRemoved()

	had := map[contractKey]bool{}
	for _, l := range before.Lost {
		if l.Repo == r.Repo {
			had[contractKey{l.Service, l.Kind, l.Key}] = true
		}
	}
	for _, l := range after.Lost {
		if l.Repo == r.Repo && !l.Test && !had[contractKey{l.Service, l.Kind, l.Key}] {
			r.Lost = append(r.Lost, l)
		}
	}
}

func (r *Report) sortRemoved() {
	slices.SortStableFunc(r.Removed, func(a, b Removed) int { return cmp.Compare(len(b.Users), len(a.Users)) })
}

// affected keeps the steps that lead from the change into another program.
func (r *Report) affected(im *query.Impact) {
	r.Cut = im.Cut
	origin := make([]int, len(im.Steps))
	for i, s := range im.Steps {
		if s.From < 0 {
			origin[i] = i
			continue
		}
		origin[i] = origin[s.From]
		start, from := im.Steps[origin[i]], im.Steps[s.From]
		same := func(a, b query.Step) bool { return a.Repo == b.Repo && a.Service == b.Service }
		if same(from, start) && !same(s, start) {
			r.Affected = append(r.Affected, Affected{Place: s.Place, Via: s.Via, Sure: s.Sure, Changed: start.Place})
		}
	}
}

func place(p query.Place) string {
	return strings.TrimSpace(fmt.Sprintf("%s  %s/%s:%d", p.Symbol, p.Repo, p.Path, p.Line))
}

func percent(sure float64) string {
	if sure >= 0.995 {
		return ""
	}
	return fmt.Sprintf(" (%.0f%% sure)", 100*sure)
}

// Write prints the report for people.
func (r *Report) Write(out io.Writer) {
	fmt.Fprintf(out, "%s, compared with %.12s\n", r.Repo, r.Base)
	title := func(s string) { fmt.Fprintf(out, "\n%s\n", s) }
	users := 0
	for _, x := range r.Removed {
		users += len(x.Users)
	}
	if users > 0 {
		title("Breaks, as it was removed or has another name:")
	}
	alone := false
	for _, x := range r.Removed {
		if len(x.Users) == 0 && !alone {
			alone = true
			title("Removed, and no use was found in other repositories:")
		}
		fmt.Fprintf(out, "  %s  was %s\n", x.Key, place(x.Place))
		for _, u := range x.Users {
			now := ""
			if u.Now != "" {
				now = ", now closest to " + u.Now
			}
			fmt.Fprintf(out, "    used by %s%s%s\n", place(u.Place), percent(u.Sure), now)
		}
	}
	r.writeFields(title, func(f string, args ...any) { fmt.Fprintf(out, f, args...) })
	if len(r.Lost) > 0 {
		title("New calls for which no endpoint was found:")
		for _, l := range r.Lost {
			fmt.Fprintf(out, "  %s  %s\n", l.Key, place(l.Place))
		}
	}
	if len(r.Affected) > 0 {
		title("Depends on a function that changed:")
		for _, a := range r.Affected {
			fmt.Fprintf(out, "  %s%s\n    uses %s, changed in %s\n", place(a.Place), percent(a.Sure), a.Via, place(a.Changed))
		}
	}
	if r.Cut {
		fmt.Fprintln(out, "\nThere is more, but the list is cut here.")
	}
	if len(r.Removed)+len(r.Fields)+len(r.Lost)+len(r.Affected) == 0 {
		fmt.Fprintln(out, "\nNothing was found that this change can break in others.")
	}
}
