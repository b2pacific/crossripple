package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestServer(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	q := query.Reader{Store: s}
	log := slog.New(slog.DiscardHandler)
	open := New(q, nil, "test", log)
	closed := New(q, Access{sum("all"): {"*"}, sum("web"): {"web"}}, "test", log)

	get := func(h http.Handler, path, token, host string) (int, string) {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Body)
		return w.Code, string(b)
	}
	for _, tc := range []struct {
		h                 http.Handler
		path, token, host string
		code              int
		has, not          string
	}{
		{open, "/", "", "localhost:8080", 200, "<title>crossripple", ""},
		{open, "/api/repos", "", "127.0.0.1:8080", 200, `"orders"`, "/var/"},
		{open, "/api/repos", "", "evil.example", 403, "", "orders"},
		{open, "/api/search?q=warehouse", "", "localhost", 200, "loadItem", ""},
		{open, "/api/search", "", "localhost", 400, "q must", ""},
		{open, "/api/search?q=warehouse&only=docs", "", "localhost", 200, `"hits":[]`, "loadItem"},
		{open, "/api/search?q=warehouse&only=x", "", "localhost", 400, "only must", ""},
		{open, "/api/search?q=x&n=-1", "", "localhost", 400, "n must", ""},
		{open, "/api/impact?q=/items/1", "", "localhost", 200, `"services":["orders","web"]`, ""},
		{open, "/api/impact?q=nothing", "", "localhost", 404, "not found", ""},
		{open, "/api/map", "", "localhost", 200, `"from":"orders"`, ""},
		{open, "/api/map?repo=web", "", "localhost", 200, `"to":"orders"`, "stock"},
		{open, "/api/map?repo=web", "", "localhost", 200, `"lost":[]`, "/nothing/here"},
		{open, "/api/map?repo=stock", "", "localhost", 200, `"from":"orders"`, `"from":"web"`},
		{closed, "/api/map?repo=orders", "web", "code.example", 200, `"edges":[]`, `"repo":"orders"`},
		{open, "/api/file?repo=orders&path=app.py&start=1&end=1", "", "localhost", 200, "from fastapi", "httpx"},
		{open, "/api/file?repo=orders&path=../../etc/passwd", "", "localhost", 404, "", "root"},
		{open, "/healthz", "", "localhost", 200, "ok", ""},
		{closed, "/api/repos", "", "code.example", 401, "", "orders"},
		{closed, "/api/repos", "wrong", "code.example", 401, "", "orders"},
		{closed, "/mcp", "wrong", "code.example", 401, "", "orders"},
		{closed, "/api/repos", "all", "code.example", 200, "orders", ""},
		{closed, "/api/repos", "web", "code.example", 200, `"web"`, "orders"},
		{closed, "/api/map", "web", "code.example", 200, "", `"repo":"orders"`},
		{closed, "/api/search?q=check_stock&repo=orders", "web", "code.example", 200, `"hits":[]`, "app.py"},
		{closed, "/api/file?repo=orders&path=app.py", "web", "code.example", 404, "", "fastapi"},
	} {
		code, body := get(tc.h, tc.path, tc.token, tc.host)
		if code != tc.code || !strings.Contains(body, tc.has) || tc.not != "" && strings.Contains(body, tc.not) {
			t.Errorf("%s as %q: %d %s", tc.path, tc.token, code, body)
		}
	}

	// An agent, over HTTP.
	srv := httptest.NewServer(closed)
	defer srv.Close()
	call := func(token, tool string, args map[string]any) string {
		c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
		cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(tool, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	for _, tc := range []struct {
		token, tool string
		args        map[string]any
		has         string
	}{
		{"all", "impact", map[string]any{"what": "GET /items/{id}"}, "Other services that can break: orders, web"},
		{"web", "impact", map[string]any{"what": "GET /items/{id}"}, "not found"},
		{"all", "contract", map[string]any{"key": "order-created"}, "used by listen"},
		{"all", "search", map[string]any{"query": "warehouse"}, "loadItem"},
		{"all", "find_symbol", map[string]any{"name": "loadItem"}, "stock/main.go:14"},
		{"all", "read_file", map[string]any{"repo": "orders", "path": "app.py", "start": 1, "end": 1}, "1\tfrom fastapi"},
		{"all", "service_map", nil, "orders -> stock (http, 100% sure)"},
		{"all", "lost_calls", nil, "GET /nothing/here"},
		{"web", "list_repos", nil, "web: "},
	} {
		if tc.args == nil {
			tc.args = map[string]any{}
		}
		if got := call(tc.token, tc.tool, tc.args); !strings.Contains(got, tc.has) {
			t.Errorf("%s: %s", tc.tool, got)
		}
	}
}

func TestAccess(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.yaml")
	for text, ok := range map[string]bool{
		"- {name: a, sha256: " + sum("x") + ", repos: [web]}": true,
		"- {name: a, sha256: " + sum("x") + "}":               false,
		"- {name: a, sha256: secret, repos: [web]}":           false,
		"[]": false,
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if a, err := LoadAccess(file); (err == nil) != ok || !ok && a != nil {
			t.Errorf("%s: %v %v", text, a, err)
		}
	}
	for addr, ok := range map[string]bool{"127.0.0.1:80": true, "localhost:80": true, "[::1]:80": true, ":80": false, "0.0.0.0:80": false, "10.0.0.1:80": false} {
		if (Check(addr, nil) == nil) != ok || Check(addr, Access{}) != nil {
			t.Error(addr)
		}
	}
}

// No token opens more than the reader of the server has.
func TestWithin(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	q := query.Reader{Store: s}.Within([]string{"web"})
	for _, tc := range []struct {
		access Access
		want   string
	}{
		{nil, "web"},
		{Access{sum("x"): {"*"}}, "web"},
		{Access{sum("x"): {"web", "orders"}}, "web"},
		{Access{sum("x"): {"orders"}}, ""},
		{Access{sum("x"): {}}, ""},
	} {
		r := httptest.NewRequest("GET", "/api/repos", nil)
		r.Host = "localhost"
		r.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		New(q, tc.access, "test", slog.New(slog.DiscardHandler)).ServeHTTP(w, r)
		var repos []struct{ Name string }
		if err := json.Unmarshal(w.Body.Bytes(), &repos); err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, x := range repos {
			got += x.Name
		}
		if got != tc.want {
			t.Errorf("%v sees %q, want %q", tc.access, got, tc.want)
		}
	}
}
