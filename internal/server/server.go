// Package server offers the index over HTTP: a page for people, JSON for
// programs and MCP for agents.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/tools"
)

//go:embed web
var web embed.FS

// New makes the handler. The reader has the widest rights that anyone can get.
func New(q query.Reader, access Access, version string, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	type answer func(q query.Reader, r *http.Request) (any, error)
	api := func(path string, f answer) {
		mux.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			repos, ok := access.repos(r)
			if !ok {
				fail(w, http.StatusUnauthorized, "a valid token is needed")
				return
			}
			v, err := f(limit(q, repos), r)
			var bad badRequest
			switch {
			case errors.Is(err, store.ErrNotFound):
				fail(w, http.StatusNotFound, err.Error())
			case errors.As(err, &bad):
				fail(w, http.StatusBadRequest, err.Error())
			case err != nil:
				if r.Context().Err() == nil {
					log.Error("request failed", "path", r.URL.Path, "error", err)
				}
				fail(w, http.StatusInternalServerError, "something went wrong")
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(v)
			}
		})
	}
	api("repos", func(q query.Reader, r *http.Request) (any, error) {
		rs, err := q.Store.Repos(r.Context(), q.Repos)
		return list(rs), err
	})
	api("search", func(q query.Reader, r *http.Request) (any, error) {
		text, err := need(r, "q")
		if err != nil {
			return nil, err
		}
		n, err := number(r, "n", 10)
		if err != nil {
			return nil, err
		}
		q = q.Within(r.URL.Query()["repo"])
		if q.Only = r.URL.Query().Get("only"); q.Only != "" && q.Only != query.Code && q.Only != query.Docs {
			return nil, badRequest("only must be code or docs")
		}
		hits, semantic, err := q.Search(r.Context(), text, n)
		return map[string]any{"hits": list(hits), "semantic": semantic}, err
	})
	api("impact", func(q query.Reader, r *http.Request) (any, error) {
		text, err := need(r, "q")
		if err != nil {
			return nil, err
		}
		return q.Impact(r.Context(), r.URL.Query().Get("repo"), text)
	})
	api("about", func(q query.Reader, r *http.Request) (any, error) {
		text, err := need(r, "q")
		if err != nil {
			return nil, err
		}
		return q.About(r.Context(), text)
	})
	api("map", func(q query.Reader, r *http.Request) (any, error) {
		// All repositories are joined first. Else calls to the others look lost.
		g, err := q.Graph(r.Context())
		if err != nil {
			return nil, err
		}
		repos := r.URL.Query()["repo"]
		in := func(repo string) bool { return len(repos) == 0 || slices.Contains(repos, repo) }
		edges := slices.DeleteFunc(g.Services(), func(e query.Edge) bool { return !in(e.FromRepo) && !in(e.ToRepo) })
		real := func(ls []*query.Link) []*query.Link {
			return list(slices.DeleteFunc(slices.Clone(ls), func(l *query.Link) bool { return l.Test || !in(l.Repo) }))
		}
		return map[string]any{"edges": edges, "lost": real(g.Lost), "unused": real(g.Unused), "outside": real(g.Outside)}, nil
	})
	api("file", func(q query.Reader, r *http.Request) (any, error) {
		start, err := number(r, "start", 0)
		if err != nil {
			return nil, err
		}
		end, err := number(r, "end", 0)
		if err != nil {
			return nil, err
		}
		text, from, to, all, err := q.Read(r.Context(), r.URL.Query().Get("repo"), r.URL.Query().Get("path"), start, end)
		return map[string]any{"text": text, "start": from, "end": to, "lines": all}, err
	})
	// Without sessions, each request is checked again.
	agents := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		repos, ok := access.repos(r)
		if !ok {
			return nil
		}
		return tools.New(limit(q, repos), version)
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := access.repos(r); !ok {
			fail(w, http.StatusUnauthorized, "a valid token is needed")
			return
		}
		agents.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := q.Store.Ping(r.Context()); err != nil {
			fail(w, http.StatusServiceUnavailable, "the database does not answer")
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	page, err := fs.Sub(web, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServerFS(page))

	safe := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// Without tokens, a page on the internet must not reach this server by a
		// name that it lets point to this computer.
		if access == nil && !local(r.Host) {
			fail(w, http.StatusForbidden, "only for this computer")
			return
		}
		safe.ServeHTTP(w, r)
	})
}

// limit gives a reader the rights of a token, but never more than it has. nil
// means all that it has.
func limit(q query.Reader, repos []string) query.Reader {
	switch {
	case repos == nil:
		return q
	case len(repos) == 0: // which means no limit for Within
		q.Repos = []string{}
		return q
	}
	return q.Within(repos)
}

type badRequest string

func (b badRequest) Error() string { return string(b) }

func need(r *http.Request, name string) (string, error) {
	v := r.URL.Query().Get(name)
	if v == "" || len(v) > 2000 {
		return "", badRequest(name + " must have 1 to 2000 characters")
	}
	return v, nil
}

func number(r *http.Request, name string, other int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return other, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, badRequest(name + " must be a number")
	}
	return n, nil
}

func list[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func fail(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": text})
}
