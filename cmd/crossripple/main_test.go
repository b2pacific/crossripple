package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestCommands(t *testing.T) {
	t.Setenv("DATABASE_URL", storetest.URL(t))
	t.Setenv("EMBED_MODEL", "")
	t.Setenv("RULES_DIR", "")
	do := func(args ...string) (string, error) {
		var out strings.Builder
		err := run(t.Context(), args, strings.NewReader(""), &out, io.Discard)
		return out.String(), err
	}
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"orders/api/go.mod":         "module orders",
		"orders/api/main.go":        "package main\n\nimport \"net/http\"\n\nfunc main() { http.HandleFunc(\"GET /orders/{id}\", order) }\n\nfunc order(w http.ResponseWriter, r *http.Request) {}\n",
		"shop/requirements.txt":     "requests",
		"shop/app.py":               "import requests\n\ndef buy(id):\n    requests.get(f'http://api/orders/{id}')\n\ndef lost():\n    requests.get('http://api/nothing/here')\n",
		"users/api/users.go":        "package users\n\nfunc User() {}\n",
		"users/api/more/account.go": "package more\n\nfunc Account() {}\n",
	})
	orders, users := filepath.Join(root, "orders", "api"), filepath.Join(root, "users", "api")
	for _, args := range [][]string{{"index", orders}, {"index", filepath.Join(root, "shop")}, {"index", orders}} {
		if out, err := do(args...); err != nil {
			t.Fatal(args, out, err)
		}
	}

	// Another folder with the same name must not replace the first one.
	if _, err := do("index", users); err == nil || !strings.Contains(err.Error(), `"api" is taken`) {
		t.Errorf("a second api: %v", err)
	}
	if out, err := do("index", users, "users"); err != nil {
		t.Error(out, err)
	}
	// One that was moved is still the same.
	if err := os.Rename(filepath.Join(root, "orders"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if out, err := do("index", filepath.Join(root, "moved", "api")); err != nil {
		t.Error(out, err)
	}
	if out, _ := do("repos"); strings.Count(out, "\n") != 3 || !strings.Contains(out, "users") {
		t.Errorf("repos: %s", out)
	}

	// The repository says what changes, and not who may call it.
	for _, tc := range []struct {
		args     []string
		has, not string
	}{
		{[]string{"impact", "GET /orders/{id}"}, "can break: shop", ""},
		{[]string{"impact", "-repo", "api", "GET /orders/{id}"}, "can break: shop", ""},
		{[]string{"map", "-repo", "shop"}, "shop -> api", ""},
		{[]string{"map", "-repo", "users"}, "", "shop"},
		{[]string{"lost", "-repo", "shop"}, "/nothing/here", "/orders/"},
		{[]string{"lost", "-repo", "api"}, "", "/nothing/here"},
		{[]string{"search", "-repo", "users", "order"}, "", "main.go"},
	} {
		out, err := do(tc.args...)
		if err != nil || !strings.Contains(out, tc.has) || tc.not != "" && strings.Contains(out, tc.not) {
			t.Errorf("%v: %s %v", tc.args, out, err)
		}
	}
	if _, err := do("impact", "-repo", "shop", "GET /orders/{id}"); err == nil {
		t.Error("shop does not have this endpoint")
	}
}
