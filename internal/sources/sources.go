// Package sources knows all places from which the index can be filled, and reads
// them one by one.
package sources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/atlassian"
	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/drive"
	"github.com/b2pacific/crossripple/internal/github"
	"github.com/b2pacific/crossripple/internal/history"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/notion"
	"github.com/b2pacific/crossripple/internal/slack"
	"github.com/b2pacific/crossripple/internal/store"
)

// remotes get what is not in a file yet, and write it into a folder.
var remotes = map[string]func(ctx context.Context, what string, full bool, log io.Writer) (root string, threads []index.Thread, err error){
	"github": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		c, err := github.New(ctx)
		if err != nil {
			return "", nil, err
		}
		root, threads, err := c.Sync(ctx, what, full)
		if err == nil && c.Token == "" {
			fmt.Fprintln(log, "without a token, GitHub does not say which files a pull request changes")
		}
		return root, threads, err
	},
	"jira": func(ctx context.Context, what string, full bool, _ io.Writer) (string, []index.Thread, error) {
		c, err := atlassian.New()
		if err != nil {
			return "", nil, err
		}
		return c.Jira(ctx, what, full)
	},
	"confluence": func(ctx context.Context, what string, full bool, _ io.Writer) (string, []index.Thread, error) {
		c, err := atlassian.New()
		if err != nil {
			return "", nil, err
		}
		return c.Confluence(ctx, what, full)
	},
	"notion": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		c, err := notion.New(log)
		if err != nil {
			return "", nil, err
		}
		return c.Sync(ctx, what, full)
	},
	"commits": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		return history.Sync(ctx, what, full, log)
	},
	"drive": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		c, err := drive.New(ctx, log)
		if err != nil {
			return "", nil, err
		}
		return c.Sync(ctx, what, full)
	},
	"slack": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		c, err := slack.New(log)
		if err != nil {
			return "", nil, err
		}
		return c.Sync(ctx, what, full)
	},
}

// A Source is a folder, or something like jira:PAY.
type Source struct {
	Name string // in the index
	kind string // "" for a folder
	what string
	// chosen says that a person gave the name, and not the folder.
	chosen bool
}

// Parse reads what a person writes for a source. If name is "", the source has
// one of its own. A path begins at the folder dir.
func Parse(from, name, dir string) (Source, error) {
	s := Source{what: from, chosen: name != ""}
	if kind, what, ok := strings.Cut(from, ":"); ok && remotes[kind] != nil {
		s.kind, s.what = kind, what
	}
	if s.what == "" {
		return s, fmt.Errorf("%q names no source", from)
	}
	switch s.kind {
	case "jira":
		s.what = strings.ToUpper(s.what)
	case "drive":
		s.what = drive.ID(s.what)
	case "slack":
		s.what = strings.TrimPrefix(s.what, "#")
	case "", "commits":
		if in, ok := strings.CutPrefix(s.what, "~/"); ok { // the shell leaves it after a colon
			home, err := os.UserHomeDir()
			if err != nil {
				return s, err
			}
			s.what = filepath.Join(home, in)
		}
		if !filepath.IsAbs(s.what) {
			s.what = filepath.Join(dir, s.what)
		}
		var err error
		if s.what, err = filepath.Abs(s.what); err != nil {
			return s, err
		}
	}
	switch s.Name = name; {
	case name != "":
	case s.kind == "":
		s.Name = filepath.Base(s.what)
	case s.kind == "github": // which has an owner before the name
		s.Name = s.what
	default:
		s.Name = s.kind + "/" + filepath.Base(s.what)
	}
	return s, nil
}

// Index brings a source up to date, and says what was done.
func (s Source) Index(ctx context.Context, to *store.Store, rules contract.Rules, full bool, out, log io.Writer) error {
	res, err := s.read(ctx, to, rules, full, log)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s: %d files, %d read, %d removed\n", s.Name, res.Files, res.Changed, res.Removed)
	if len(res.Broken) > 0 {
		_, _ = fmt.Fprintf(log, "%d files were understood only in part, such as %s\n", len(res.Broken), res.Broken[0])
	}
	for _, u := range res.Unread {
		_, _ = fmt.Fprintf(log, "not read: %s\n", u)
	}
	return nil
}

func (s Source) read(ctx context.Context, to *store.Store, rules contract.Rules, full bool, log io.Writer) (*index.Result, error) {
	if s.kind == "" {
		if err := s.free(ctx, to, s.what); err != nil {
			return nil, err
		}
		return index.Run(ctx, to, rules, s.Name, s.what)
	}
	root, threads, err := remotes[s.kind](ctx, s.what, full, log)
	if err != nil {
		return nil, err
	}
	switch s.kind {
	case "commits":
		if err := s.free(ctx, to, root); err != nil {
			return nil, err
		}
		return index.Commits(ctx, to, rules, s.Name, root, s.what, threads)
	case "github":
		return index.Threads(ctx, to, rules, s.Name, root, s.what, threads)
	}
	return index.Threads(ctx, to, rules, s.Name, root, "", threads)
}

// free says whether the name of a folder can be used. Another folder with the
// same name must not replace the first one, unless a person wants that. If the
// first one is not there any more, it was moved.
func (s Source) free(ctx context.Context, in *store.Store, root string) error {
	if s.chosen {
		return nil
	}
	root, err := filepath.EvalSymlinks(root) // as it is in the index
	if err != nil {
		return err
	}
	have, err := in.Repos(ctx, []string{s.Name})
	if err != nil || len(have) == 0 || have[0].Root == root {
		return err
	}
	if _, err := os.Stat(have[0].Root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("the name %q is taken by %s; give this one another name, or the same one to replace it", s.Name, have[0].Root)
}

// line is a source in a file: only the source, or also a name for it.
type line struct {
	From string `yaml:"from"`
	Name string `yaml:"name"`
}

func (l *line) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&l.From)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; k != "from" && k != "name" {
			return fmt.Errorf("line %d: %q is not known; a source has from and name", n.Content[i].Line, k)
		}
	}
	type same line // without this method
	return n.Decode((*same)(l))
}

// Load reads a file such as
//
//   - ~/code/orders
//   - commits:~/code/orders
//   - jira:PAY
//   - from: ~/wiki
//     name: handbook
//
// Paths in it begin at the folder of the file.
func Load(file string) ([]Source, error) {
	b, err := os.ReadFile(file) // #nosec G304 -- the user names the file
	if err != nil {
		return nil, err
	}
	var lines []line
	if err := yaml.Unmarshal(b, &lines); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%s names no sources", file)
	}
	var all []Source
	seen := map[string]bool{}
	for _, l := range lines {
		s, err := Parse(l.From, l.Name, filepath.Dir(file))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if seen[s.Name] { // else each run would replace one with the other
			return nil, fmt.Errorf("%s: two sources would have the name %q; give one of them another with from and name", file, s.Name)
		}
		seen[s.Name] = true
		all = append(all, s)
	}
	return all, nil
}

// ErrBusy says that another Sync has not ended yet.
var ErrBusy = errors.New("another sync is still running")

// Sync brings all sources up to date, one after the other. If one fails, its old
// state stays in the index, and the others go on.
func Sync(ctx context.Context, to *store.Store, rules contract.Rules, all []Source, full bool, out, log io.Writer) error {
	// The first run can take longer than the time until the next one begins.
	c, err := to.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	const lock = `hashtext('crossripple sync ' || current_database())`
	var mine bool
	if err := c.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+lock+`)`).Scan(&mine); err != nil {
		return err
	}
	if !mine {
		return ErrBusy
	}
	defer c.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(`+lock+`)`) //nolint:errcheck // it ends with the connection too

	failed := 0
	names := map[string]bool{}
	for _, s := range all {
		names[s.Name] = true
		err := s.there()
		if err == nil {
			err = s.Index(ctx, to, rules, full, out, log)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			failed++
			_, _ = fmt.Fprintf(log, "%s: not updated: %v\n", s.Name, err)
		}
	}
	repos, err := to.Repos(ctx, nil)
	if err != nil {
		return err
	}
	for _, r := range repos {
		if !names[r.Name] {
			_, _ = fmt.Fprintf(log, "%s is in the index, but not in the file; crossripple remove %s forgets it\n", r.Name, r.Name)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d sources were not updated", failed, len(all))
	}
	return nil
}

// there says whether a folder has something in it. An empty one is mostly a drive
// that is not connected, and must not empty the index when nobody looks.
func (s Source) there() error {
	if s.kind != "" {
		return nil
	}
	es, err := os.ReadDir(s.what)
	if err == nil && len(es) == 0 {
		err = fmt.Errorf("%s is empty", s.what)
	}
	return err
}
