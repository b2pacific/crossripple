// Command eval measures crossripple on public projects and prints a report.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/store"
)

//go:embed projects.yaml
var projectsYAML []byte

//go:embed questions.yaml
var questionsYAML []byte

type project struct {
	URL, Commit, Source string
	First               *int
	Last                bool
	Links, Unread       map[string][]string
}

type question struct {
	Q    string
	Want []string
}

func main() {
	dir := flag.String("dir", filepath.Join(os.TempDir(), "crossripple-eval"), "where the projects are cloned to")
	models := flag.String("models", "", "embedding models to compare, with commas between")
	flag.Parse()
	if err := run(context.Background(), *dir, *models); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dir, models string) error {
	var projects []project
	var questions []question
	if err := yaml.Unmarshal(projectsYAML, &projects); err != nil {
		return err
	}
	if err := yaml.Unmarshal(questionsYAML, &questions); err != nil {
		return err
	}
	s, err := store.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer s.Close()
	rules, err := contract.Load("")
	if err != nil {
		return err
	}

	fmt.Println("| Project | Links between services | Found | On the first run | With languages that are not read | Not in the list |")
	fmt.Println("|---|---|---|---|---|---|")
	var notes []string
	var sums [2][5]int // led to changes or came last: links, found, all links, found of these, extra
	var names []string
	for _, p := range projects {
		name := path.Base(p.URL)
		names = append(names, name)
		root := filepath.Join(dir, name)
		if err := fetch(ctx, root, p); err != nil {
			return err
		}
		start := time.Now()
		res, err := index.Run(ctx, s, rules, name, root)
		if err != nil {
			return err
		}
		log.Printf("%s: %d of %d files read in %v", name, res.Changed, res.Files, time.Since(start).Round(10*time.Millisecond))
		g, err := query.Reader{Store: s, Repos: []string{name}}.Graph(ctx)
		if err != nil {
			return err
		}
		has := map[string]bool{}
		for _, e := range g.Services() {
			has[e.From+" → "+e.To] = true // one project at a time, so names are enough
		}
		var n [5]int
		var missed []string
		for i, links := range []map[string][]string{p.Links, p.Unread} {
			for from, tos := range links {
				for _, to := range tos {
					k := from + " → " + to
					n[2]++
					if i == 0 {
						n[0]++
					}
					if !has[k] {
						if i == 0 {
							missed = append(missed, k)
						}
						continue
					}
					delete(has, k)
					n[3]++
					if i == 0 {
						n[1]++
					}
				}
			}
		}
		n[4] = len(has)
		slices.Sort(missed)
		if len(missed) > 0 {
			notes = append(notes, fmt.Sprintf("- %s, missed: %s", name, strings.Join(missed, ", ")))
		}
		if len(has) > 0 {
			var extra []string
			for k := range has {
				extra = append(extra, k)
			}
			slices.Sort(extra)
			notes = append(notes, fmt.Sprintf("- %s, not in the list: %s", name, strings.Join(extra, ", ")))
		}
		group, first := 0, "was used while writing"
		switch {
		case p.Last:
			group, first = 1, "this is it"
		case p.First != nil:
			first = fmt.Sprint(*p.First)
		}
		for i := range n {
			sums[group][i] += n[i]
		}
		row(name, n, first)
	}
	row("**All that led to changes**", sums[0], "")
	row("**All that came last**", sums[1], "")
	fmt.Println()
	fmt.Println(strings.Join(notes, "\n"))

	fmt.Printf("\n%d questions, all projects in one index:\n\n", len(questions))
	fmt.Println("| Search | First result is right | In the first 5 | In the first 10 | Mean time |")
	fmt.Println("|---|---|---|---|---|")
	for _, model := range append([]string{""}, strings.FieldsFunc(models, func(r rune) bool { return r == ',' })...) {
		var c *embed.Client
		title := "words only"
		if model != "" {
			title = "words and " + model
			url := os.Getenv("EMBED_URL")
			if url == "" {
				url = "http://127.0.0.1:11434/v1"
			}
			c = embed.New(url, model, os.Getenv("EMBED_KEY"))
			start := time.Now()
			n, err := embed.Fill(ctx, s, c, nil)
			if err != nil {
				return err
			}
			log.Printf("%s: %d pieces embedded in %v", model, n, time.Since(start).Round(time.Second))
		}
		q := query.Reader{Store: s, Embed: c, Repos: names}
		var at1, at5, at10 int
		var spent time.Duration
		for _, x := range questions {
			start := time.Now()
			hits, semantic, err := q.Search(ctx, x.Q, 10)
			spent += time.Since(start)
			if err != nil {
				return err
			}
			if semantic != (c != nil) {
				return fmt.Errorf("%s did not answer", model)
			}
			i := slices.IndexFunc(hits, func(h query.Hit) bool {
				return slices.ContainsFunc(x.Want, func(w string) bool { return strings.HasSuffix(h.Path, w) })
			})
			if i < 0 || i >= 5 {
				log.Printf("  %s, place %d: %s", title, i+1, x.Q)
			}
			if i == 0 {
				at1++
			}
			if i >= 0 && i < 5 {
				at5++
			}
			if i >= 0 {
				at10++
			}
		}
		n := len(questions)
		fmt.Printf("| %s | %d of %d | %d of %d | %d of %d | %v |\n", title, at1, n, at5, n, at10, n, (spent / time.Duration(max(n, 1))).Round(time.Millisecond))
	}
	return nil
}

func row(name string, n [5]int, first string) {
	fmt.Printf("| %s | %d | %d | %s | %d of %d | %d |\n", name, n[0], n[1], first, n[3], n[2], n[4])
}

// fetch gets exactly the commit that was looked at.
func fetch(ctx context.Context, root string, p project) error {
	git := func(args ...string) error {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...) // #nosec G204 -- from our own list
		c.Stderr = os.Stderr
		return c.Run()
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "HEAD").Output(); err == nil && strings.TrimSpace(string(out)) == p.Commit {
		return nil
	}
	for _, args := range [][]string{{"init", "-q"}, {"fetch", "-q", "--depth", "1", p.URL, p.Commit}, {"checkout", "-q", p.Commit}} {
		if err := git(args...); err != nil {
			return fmt.Errorf("%s: %w", p.URL, err)
		}
	}
	return nil
}
