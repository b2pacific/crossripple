// Command crossripple indexes repositories and documents, and answers questions
// about them.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/b2pacific/crossripple/internal/atlassian"
	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/diff"
	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/github"
	"github.com/b2pacific/crossripple/internal/history"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/notion"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/remote"
	"github.com/b2pacific/crossripple/internal/server"
	"github.com/b2pacific/crossripple/internal/slack"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/tools"
)

const usage = `crossripple shows how the code of many repositories hangs together,
and what the documents say about it.

  crossripple index PATH [NAME]   read a repository or a folder with documents, or
                               bring it up to date
  crossripple index github:OWNER/REPO [NAME]
                               read the issues and pull requests on GitHub, or
                               what is new in them. With -full, all of them again
  crossripple index jira:PROJECT [NAME]
  crossripple index confluence:SPACE [NAME]
  crossripple index notion:NAME   the same for issues in Jira, for pages in Confluence,
                               and for the pages in Notion that are shared with
                               the token. NAME is yours to choose
  crossripple index slack:CHANNEL [NAME]
                               the same for a channel in Slack that the app of the
                               token is in
  crossripple index commits:PATH [NAME]
                               the messages of the commits in a clone, on its main
                               branch. Index the clone itself as well
  crossripple repos               list the repositories
  crossripple remove NAME         forget a repository or a folder

  crossripple search QUESTION     find code and documents by words and by meaning.
                               With -only code or -only docs, just one of them
  crossripple impact WHAT         what can break if WHAT changes: an endpoint such as
                               "GET /orders/{id}", a topic, or a function
  crossripple about WHAT          what belongs to an issue, a pull request or a page:
                               PAY-12, OWNER/REPO#12, an address, or NAME/PATH
  crossripple map                 which service depends on which
  crossripple lost                calls for which no endpoint was found

  crossripple diff PATH [BASE]    what a change in the folder PATH can break in others.
                               BASE is a branch or commit, else the main branch.
                               With -exit-code it ends with 2 if something breaks

  crossripple serve               a web page, a JSON API and MCP on ADDR
  crossripple mcp                 MCP on standard input and output, for one agent

Flags stand before the arguments: -repo NAME for one repository, -json for
programs, -n for the number of results.

Settings: DATABASE_URL, EMBED_URL, EMBED_MODEL, EMBED_KEY, EMBED_PAUSE,
GITHUB_TOKEN, GITHUB_API_URL, ATLASSIAN_URL, ATLASSIAN_EMAIL, ATLASSIAN_TOKEN,
NOTION_TOKEN, SLACK_TOKEN, RULES_DIR, ADDR, TOKENS_FILE
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errBroken) {
			stop()
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "crossripple:", err)
		os.Exit(1)
	}
}

func env(name, other string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return other
}

func run(ctx context.Context, args []string, in io.Reader, out, log io.Writer) error {
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		_, err := io.WriteString(out, usage)
		return err
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(log)
	repo := fs.String("repo", "", "only this `repository`")
	asJSON := fs.Bool("json", false, "print JSON")
	only := fs.String("only", "", "for search: `code or docs`")
	exitCode := fs.Bool("exit-code", false, "for diff: end with 2 if something breaks")
	full := fs.Bool("full", false, "for index of github, jira, confluence, notion and slack: get everything again")
	n := fs.Int("n", 8, "number of results")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := fs.Args()
	need := func(k int, what string) error {
		if len(rest) < k {
			return fmt.Errorf("%s needs %s; see crossripple help", args[0], what)
		}
		return nil
	}
	commands := []string{"index", "repos", "remove", "search", "impact", "about", "map", "lost", "diff", "serve", "mcp"}
	if !slices.Contains(commands, args[0]) {
		return fmt.Errorf("there is no command %q; see crossripple help", args[0])
	}

	s, err := store.Open(ctx, env("DATABASE_URL", "postgres://crossripple:crossripple@127.0.0.1:5432/crossripple"))
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer s.Close()
	client := embed.New(env("EMBED_URL", "http://127.0.0.1:11434/v1"), os.Getenv("EMBED_MODEL"), os.Getenv("EMBED_KEY"))
	q := query.Reader{Store: s, Embed: client}
	if *repo != "" {
		q = q.Within([]string{*repo})
	}
	show := func(v any, text func()) error {
		if !*asJSON {
			text()
			return nil
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(v)
	}

	switch args[0] {
	case "serve":
		return serve(ctx, q, log)
	case "mcp":
		err := tools.New(q, version()).Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriter{out}})
		if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	case "index":
		if err := need(1, "a folder"); err != nil {
			return err
		}
		return doIndex(ctx, s, client, rest, *full, out, log)
	case "diff":
		if err := need(1, "a folder"); err != nil {
			return err
		}
		r, err := doDiff(ctx, s, *repo, rest, log)
		if err != nil {
			return err
		}
		if err := show(r, func() { r.Write(out) }); err != nil {
			return err
		}
		if *exitCode && r.Broken() {
			return errBroken
		}
		return nil
	case "repos":
		rs, err := s.Repos(ctx, q.Repos)
		if err != nil {
			return err
		}
		return show(rs, func() {
			for _, r := range rs {
				fmt.Fprintf(out, "%-32s %6d files %6d documents %7d symbols %5d provided %5d used\n", r.Name, r.Files, r.Docs, r.Symbols, r.Provides, r.Uses)
			}
		})
	case "remove":
		if err := need(1, "a name"); err != nil {
			return err
		}
		all, err := s.Repos(ctx, []string{rest[0]})
		if err != nil {
			return err
		}
		if err := s.Remove(ctx, rest[0]); err != nil {
			return err
		}
		for _, r := range all {
			if err := remote.Forget(r.Root); err != nil {
				return err
			}
		}
		return nil
	case "search":
		if err := need(1, "a question"); err != nil {
			return err
		}
		q.Only = *only
		hits, semantic, err := q.Search(ctx, strings.Join(rest, " "), *n)
		if err != nil {
			return err
		}
		if client != nil && !semantic {
			fmt.Fprintln(log, "the embedding server did not answer, so only words were compared")
		}
		return show(hits, func() {
			for _, h := range hits {
				fmt.Fprintf(out, "%s/%s:%d-%d  %s\n", h.Repo, h.Path, h.Start, h.End, h.Title)
			}
		})
	case "impact":
		if err := need(1, "an endpoint, a topic or a function"); err != nil {
			return err
		}
		im, err := q.Impact(ctx, "", strings.Join(rest, " "))
		if err != nil {
			return err
		}
		return show(im, func() { im.Write(out) })
	case "about":
		if err := need(1, "an issue, a pull request or a page"); err != nil {
			return err
		}
		a, err := q.About(ctx, strings.Join(rest, " "))
		if err != nil {
			return err
		}
		return show(a, func() { a.Write(out) })
	}
	g, err := q.Graph(ctx)
	if err != nil {
		return err
	}
	if args[0] == "lost" {
		lost := slices.DeleteFunc(slices.Clone(g.Lost), func(l *query.Link) bool { return l.Test })
		return show(lost, func() {
			for _, l := range lost {
				fmt.Fprintf(out, "%-44s %s/%s:%d  %s\n", l.Key, l.Repo, l.Path, l.Line, l.Symbol)
			}
		})
	}
	edges := g.Services()
	return show(edges, func() {
		for _, e := range edges {
			fmt.Fprintf(out, "%s -> %s  %s, %.0f%% sure\n", e.From, e.To, e.Kind, 100*e.Sure)
			for _, k := range e.Keys {
				fmt.Fprintf(out, "    %s\n", k)
			}
		}
	})
}

// sources get what is not on this computer, and write it into a folder.
var sources = map[string]func(ctx context.Context, what string, full bool, log io.Writer) (root string, threads []index.Thread, err error){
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
	"slack": func(ctx context.Context, what string, full bool, log io.Writer) (string, []index.Thread, error) {
		c, err := slack.New(log)
		if err != nil {
			return "", nil, err
		}
		return c.Sync(ctx, what, full)
	},
}

func doIndex(ctx context.Context, s *store.Store, client *embed.Client, args []string, full bool, out, log io.Writer) error {
	rules, err := contract.Load(os.Getenv("RULES_DIR"))
	if err != nil {
		return fmt.Errorf("rules: %w", err)
	}
	var name string
	var read func() (*index.Result, error)
	if kind, what, ok := strings.Cut(args[0], ":"); ok && sources[kind] != nil {
		if kind == "jira" {
			what = strings.ToUpper(what)
		}
		if kind == "slack" {
			what = strings.TrimPrefix(what, "#")
		}
		if kind == "commits" {
			if in, ok := strings.CutPrefix(what, "~/"); ok { // the shell leaves it after a colon
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				what = filepath.Join(home, in)
			}
			var err error
			if what, err = filepath.Abs(what); err != nil {
				return err
			}
		}
		if name = what; kind != "github" { // which has an owner before the name
			name = kind + "/" + filepath.Base(what)
		}
		read = func() (*index.Result, error) {
			root, threads, err := sources[kind](ctx, what, full, log)
			if err != nil {
				return nil, err
			}
			if kind == "commits" {
				return index.Commits(ctx, s, rules, name, root, what, threads)
			}
			about := ""
			if kind == "github" {
				about = what
			}
			return index.Threads(ctx, s, rules, name, root, about, threads)
		}
	} else {
		root, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		name = filepath.Base(root)
		read = func() (*index.Result, error) { return index.Run(ctx, s, rules, name, root) }
	}
	if len(args) > 1 {
		name = args[1]
	}
	res, err := read()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d files, %d read, %d removed\n", name, res.Files, res.Changed, res.Removed)
	if len(res.Broken) > 0 {
		fmt.Fprintf(log, "%d files were understood only in part, such as %s\n", len(res.Broken), res.Broken[0])
	}
	for _, u := range res.Unread {
		fmt.Fprintf(log, "not read: %s\n", u)
	}
	if client == nil {
		return nil
	}
	n, err := embed.Fill(ctx, s, client, func(done, all int) { fmt.Fprintf(log, "\rembedding %d of %d", done, all) })
	if n > 0 {
		fmt.Fprintln(log)
	}
	if err != nil {
		// Search by words works without vectors, so the index is not lost.
		fmt.Fprintf(log, "embedding stopped: %v\nSearch uses words only for the rest. Run index again to go on.\n", err)
	}
	return nil
}

// errBroken says that a change breaks something. The report is printed already.
var errBroken = errors.New("the change breaks others")

func doDiff(ctx context.Context, s *store.Store, repo string, args []string, log io.Writer) (*diff.Report, error) {
	rules, err := contract.Load(os.Getenv("RULES_DIR"))
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	root, err := filepath.Abs(args[0])
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	all, err := s.Repos(ctx, nil)
	if err != nil {
		return nil, err
	}
	if repo == "" {
		repo = filepath.Base(root)
		for _, r := range all {
			if r.Root == root {
				repo = r.Name
			}
		}
	}
	if !slices.ContainsFunc(all, func(r store.Repo) bool { return r.Name == repo }) {
		fmt.Fprintf(log, "%q is not in the index. If it is there under another name, say so with -repo NAME\n", repo)
	}
	base := ""
	if len(args) > 1 {
		base = args[1]
	}
	return diff.Run(ctx, s, rules, repo, root, base)
}

type nopWriter struct{ io.Writer }

func (nopWriter) Close() error { return nil }

func version() string {
	if b, ok := debug.ReadBuildInfo(); ok && b.Main.Version != "" {
		return b.Main.Version
	}
	return "dev"
}

func serve(ctx context.Context, q query.Reader, out io.Writer) error {
	log := slog.New(slog.NewTextHandler(out, nil))
	access, err := server.LoadAccess(os.Getenv("TOKENS_FILE"))
	if err != nil {
		return err
	}
	addr := env("ADDR", "127.0.0.1:8080")
	if err := server.Check(addr, access); err != nil {
		return err
	}
	srv := &http.Server{
		Addr: addr, Handler: server.New(q, access, version(), log),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	log.Info("listening", "address", "http://"+addr, "tokens", len(access))
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return srv.Shutdown(stop)
}
