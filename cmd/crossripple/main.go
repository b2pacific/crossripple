// Command crossripple indexes repositories and answers questions about them.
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

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/server"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/tools"
)

const usage = `crossripple shows how the code of many repositories hangs together.

  crossripple index PATH [NAME]   read a repository, or bring it up to date
  crossripple repos               list the repositories
  crossripple remove NAME         forget a repository

  crossripple search QUESTION     find code by words and by meaning
  crossripple impact WHAT         what can break if WHAT changes: an endpoint such as
                               "GET /orders/{id}", a topic, or a function
  crossripple map                 which service depends on which
  crossripple lost                calls for which no endpoint was found

  crossripple serve               a web page, a JSON API and MCP on ADDR
  crossripple mcp                 MCP on standard input and output, for one agent

Flags stand before the arguments: -repo NAME for one repository (for impact, the
one that changes), -json for programs, -n for the number of results.

Settings: DATABASE_URL, EMBED_URL, EMBED_MODEL, EMBED_KEY, EMBED_PAUSE,
RULES_DIR, ADDR, TOKENS_FILE
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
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
	commands := []string{"index", "repos", "remove", "search", "impact", "map", "lost", "serve", "mcp"}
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
	// How a repository hangs together with others is only known with all of them.
	if *repo != "" && !slices.Contains([]string{"impact", "map", "lost"}, args[0]) {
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
		return doIndex(ctx, s, client, rest, out, log)
	case "repos":
		rs, err := s.Repos(ctx, q.Repos)
		if err != nil {
			return err
		}
		return show(rs, func() {
			for _, r := range rs {
				fmt.Fprintf(out, "%-32s %6d files %7d symbols %5d provided %5d used\n", r.Name, r.Files, r.Symbols, r.Provides, r.Uses)
			}
		})
	case "remove":
		if err := need(1, "a name"); err != nil {
			return err
		}
		return s.Remove(ctx, rest[0])
	case "search":
		if err := need(1, "a question"); err != nil {
			return err
		}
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
		im, err := q.Impact(ctx, *repo, strings.Join(rest, " "))
		if err != nil {
			return err
		}
		return show(im, func() { im.Write(out) })
	}
	g, err := q.Graph(ctx)
	if err != nil {
		return err
	}
	if args[0] == "lost" {
		lost := slices.DeleteFunc(slices.Clone(g.Lost), func(l *query.Link) bool { return l.Test || *repo != "" && l.Repo != *repo })
		return show(lost, func() {
			for _, l := range lost {
				fmt.Fprintf(out, "%-44s %s/%s:%d  %s\n", l.Key, l.Repo, l.Path, l.Line, l.Symbol)
			}
		})
	}
	edges := slices.DeleteFunc(g.Services(), func(e query.Edge) bool { return *repo != "" && e.FromRepo != *repo && e.ToRepo != *repo })
	return show(edges, func() {
		for _, e := range edges {
			fmt.Fprintf(out, "%s -> %s  %s, %.0f%% sure\n", e.From, e.To, e.Kind, 100*e.Sure)
			for _, k := range e.Keys {
				fmt.Fprintf(out, "    %s\n", k)
			}
		}
	})
}

func doIndex(ctx context.Context, s *store.Store, client *embed.Client, args []string, out, log io.Writer) error {
	rules, err := contract.Load(os.Getenv("RULES_DIR"))
	if err != nil {
		return fmt.Errorf("rules: %w", err)
	}
	root, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	name := filepath.Base(root)
	if len(args) > 1 {
		name = args[1]
	} else {
		// Another folder with this name must not replace the first one.
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		have, err := s.Repos(ctx, []string{name})
		if err != nil {
			return err
		}
		if len(have) > 0 && have[0].Root != real {
			return fmt.Errorf("the name %q is taken by %s; say which name to use: crossripple index PATH NAME, where %[1]s replaces the old one", name, have[0].Root)
		}
	}
	res, err := index.Run(ctx, s, rules, name, root)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d files, %d read, %d removed\n", name, res.Files, res.Changed, res.Removed)
	if len(res.Broken) > 0 {
		fmt.Fprintf(log, "%d files were understood only in part, such as %s\n", len(res.Broken), res.Broken[0])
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
