package index_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestRun(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.go")
	storetest.Write(t, filepath.Dir(secret), map[string]string{"secret.go": "package secret"})
	storetest.Write(t, root, map[string]string{
		"a.go":                    "package a\n\nfunc One() { Two() }\n",
		"b.go":                    "package a\n\nfunc Two() {}\n",
		"node_modules/x/index.js": "x()",
		"image.txt":               "a\x00b",
		"bad.md":                  "caf\xe9 text for a search",
		"huge.json":               strings.Repeat("x", 2<<20),
		"private/key.txt":         "do not read this",
		".ragignore":              "private/\n",
		".env":                    "PASSWORD=x",
	})
	if err := os.Symlink(secret, filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	paths := func() string {
		var out string
		if err := s.QueryRow(t.Context(), `SELECT string_agg(path, ' ' ORDER BY path COLLATE "C") FROM file`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	res := storetest.Index(t, s, "one", root)
	if got := paths(); got != ".ragignore a.go b.go bad.md" || res.Changed != 4 {
		t.Fatalf("%q %+v", got, res)
	}
	if res = storetest.Index(t, s, "one", root); res.Changed != 0 || res.Removed != 0 || res.Files != 4 {
		t.Errorf("nothing changed: %+v", res)
	}
	storetest.Write(t, root, map[string]string{"a.go": "package a\n\nfunc Three() {}\n"})
	if err := os.Remove(filepath.Join(root, "b.go")); err != nil {
		t.Fatal(err)
	}
	if res = storetest.Index(t, s, "one", root); res.Changed != 1 || res.Removed != 1 {
		t.Errorf("one changed and one removed: %+v", res)
	}
	// Nothing of the old files is left.
	var symbols, calls, orphans int
	if err := s.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM symbol), (SELECT count(*) FROM call), (SELECT count(*) FROM chunk WHERE file_id NOT IN (SELECT id FROM file))`).Scan(&symbols, &calls, &orphans); err != nil {
		t.Fatal(err)
	}
	if symbols != 1 || calls != 0 || orphans != 0 {
		t.Errorf("%d symbols, %d calls, %d orphans", symbols, calls, orphans)
	}
	if err := s.Remove(t.Context(), "one"); err != nil {
		t.Error(err)
	}
	if err := s.Remove(t.Context(), "one"); err == nil {
		t.Error("it is gone already")
	}
}

// A constant in one file changes what another file means.
func TestConstants(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"Topics.java": "class Topics { static final String PAID = \"paid\"; }",
		"A.java":      "import org.springframework.kafka.annotation.KafkaListener;\nclass A { @KafkaListener(topics = Topics.PAID) void a() {} }",
		"other.md":    "text",
	})
	key := func() (out string) {
		if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(key, ' '), '') FROM link`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	storetest.Index(t, s, "one", root)
	if key() != "paid" {
		t.Error(key())
	}
	storetest.Write(t, root, map[string]string{"Topics.java": "class Topics { static final String PAID = \"order-paid\"; }"})
	storetest.Index(t, s, "one", root)
	if key() != "order-paid" {
		t.Error(key())
	}
	if res := storetest.Index(t, s, "one", root); res.Changed != 0 {
		t.Errorf("%+v", res)
	}
}

// What git ignores must stay out, also if git does not answer as expected.
func TestIgnored(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{".gitignore": "secret.yaml\n", "svc/main.go": "package main\n", "svc/secret.yaml": "password: x\n"})
	if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// The clone belongs to someone else, as in a container.
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	storetest.Index(t, s, "svc", filepath.Join(root, "svc"))
	var paths string
	if err := s.QueryRow(t.Context(), `SELECT string_agg(path, ' ') FROM file`).Scan(&paths); err != nil || paths != "main.go" {
		t.Error(paths, err)
	}
	t.Setenv("PATH", "")
	if _, err := index.Run(t.Context(), s, nil, "svc", filepath.Join(root, "svc")); err == nil {
		t.Error("a clone was read without git")
	}
	plain := t.TempDir()
	storetest.Write(t, plain, map[string]string{"a.md": "# A\n"})
	if _, err := index.Run(t.Context(), s, nil, "docs", plain); err != nil {
		t.Error("a folder needs no git:", err)
	}
}

// A handler that was the only one with its name can get a second one later.
func TestSecondHandler(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	show := func() (path string) {
		t.Helper()
		storetest.Index(t, s, "one", root)
		if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(f.path, ' '), '') FROM link l JOIN symbol y ON y.id = l.symbol_id JOIN file f ON f.id = y.file_id`).Scan(&path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	storetest.Write(t, root, map[string]string{
		"routes.js": "const app = require('express')();\napp.get('/x', h.showItem);\n",
		"b.js":      "function showItem(req, res) { res.send('b'); }\n",
	})
	if got := show(); got != "b.js" {
		t.Error(got)
	}
	storetest.Write(t, root, map[string]string{"c.js": "function showItem(req, res) { res.send('c'); }\n"})
	if got := show(); got != "" {
		t.Error("it is not clear which one is meant, but the index says", got)
	}
	if err := os.Remove(filepath.Join(root, "b.js")); err != nil {
		t.Fatal(err)
	}
	if got := show(); got != "c.js" {
		t.Error(got)
	}
}

// Folders such as out are left out only where a build puts something in them.
func TestOutputs(t *testing.T) {
	for _, git := range []bool{false, true} {
		s := storetest.Open(t)
		root := t.TempDir()
		storetest.Write(t, root, map[string]string{
			"src/shop/adapter/out/A.java": "class A {}",
			"internal/build/b.go":         "package build",
			"out/no.js":                   "x()",
			"api/package.json":            "{}",
			"api/build/no.js":             "x()",
			"net/App.csproj":              "<Project/>",
			"net/bin/Debug/no.json":       "{}",
			"src/obj/no.cs":               "class No {}",
		})
		if git {
			if out, err := exec.CommandContext(t.Context(), "git", "init", root).CombinedOutput(); err != nil {
				t.Skip(string(out), err)
			}
		}
		storetest.Index(t, s, "one", root)
		var got string
		if err := s.QueryRow(t.Context(), `SELECT string_agg(path, ' ' ORDER BY path COLLATE "C") FROM file`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != "api/package.json internal/build/b.go net/App.csproj src/shop/adapter/out/A.java" {
			t.Errorf("git %v: %s", git, got)
		}
	}
}

// Where a router is mounted changes the endpoints of a file that is the same.
func TestMountChanges(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	app := "const express = require('express');\nconst app = express();\napp.use('/%s', require('./orders'));\n"
	storetest.Write(t, root, map[string]string{
		"app.js":    strings.Replace(app, "%s", "old", 1),
		"orders.js": "const router = require('express').Router();\nrouter.get('/:id', show);\nmodule.exports = router;\n",
	})
	for _, path := range []string{"old", "new"} {
		storetest.Write(t, root, map[string]string{"app.js": strings.Replace(app, "%s", path, 1)})
		storetest.Index(t, s, "one", root)
		var key string
		if err := s.QueryRow(t.Context(), `SELECT string_agg(key, ' ') FROM link`).Scan(&key); err != nil || key != "GET /"+path+"/{}" {
			t.Errorf("%s: %s %v", path, key, err)
		}
	}
	if res := storetest.Index(t, s, "one", root); res.Changed != 0 {
		t.Errorf("%+v", res)
	}
}

// Runs for different repositories can happen at the same time.
func TestTogether(t *testing.T) {
	s := storetest.Open(t)
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("f%d.go", i)] = fmt.Sprintf("package p\n\nfunc A%d() {}\n\nfunc B%d() { A%d() }\n", i, i, i)
	}
	errs := make(chan error, 8)
	for i := range cap(errs) {
		root := t.TempDir()
		storetest.Write(t, root, files)
		go func() {
			var err error
			for j := range 5 {
				if err == nil {
					_, err = index.Run(t.Context(), s, nil, fmt.Sprintf("r%d-%d", i, j), root)
				}
			}
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// Git on Windows changes the ends of lines. That must not change what is found.
func TestLineEndings(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	files := map[string]string{
		"app/orders.py": "from fastapi import APIRouter\nrouter = APIRouter()\n@router.get('/orders')\ndef all():\n    return 1\n",
		"main.py":       "from fastapi import FastAPI\nimport app.orders as orders\napi = FastAPI()\napi.include_router(orders.router, prefix='/v1')\n",
	}
	for p, text := range files {
		files[p] = strings.ReplaceAll(text, "\n", "\r\n")
	}
	storetest.Write(t, root, files)
	storetest.Index(t, s, "one", root)
	var key string
	if err := s.QueryRow(t.Context(), `SELECT string_agg(key, ' ') FROM link`).Scan(&key); err != nil || key != "GET /v1/orders" {
		t.Error(key, err)
	}
}
