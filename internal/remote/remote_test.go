package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestForget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := Folder()
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	mine := filepath.Join(dir, "github", "a", "b", "text")
	for _, d := range []string{mine, filepath.Join(other, "github", "a", "b", "text")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if mine, err = filepath.EvalSymlinks(mine); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(other, "github", "a", "b", "text"), filepath.Dir(mine), "", mine} {
		if err := Forget(d); err != nil {
			t.Error(err)
		}
		_, err := os.Stat(filepath.Dir(mine))
		if (err == nil) != (d != mine) {
			t.Errorf("%s: %v", d, err)
		}
	}
	if _, err := os.Stat(filepath.Join(other, "github", "a", "b", "text")); err != nil {
		t.Error("this folder is not ours")
	}
}

func TestWrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "text")
	if err := Write(root, map[string]string{"a/1.md": "one", "a/2.md": ""}); err != nil {
		t.Fatal(err)
	}
	if err := Write(root, map[string]string{"a/2.md": "", "b/3.md": "three"}); err != nil {
		t.Fatal(err)
	}
	got, _ := filepath.Glob(filepath.Join(root, "*", "*"))
	if len(got) != 2 || filepath.Base(got[0]) != "2.md" || filepath.Base(got[1]) != "3.md" {
		t.Error(got)
	}
}

func TestClient(t *testing.T) {
	var answers []func(http.ResponseWriter)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "secret" {
			t.Error("no token")
		}
		asked++
		answers[0](w)
		answers = answers[1:]
	}))
	defer srv.Close()
	code := func(n int, wait, text string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			if wait != "" {
				w.Header().Set("Retry-After", wait)
			}
			w.WriteHeader(n)
			fmt.Fprint(w, text)
		}
	}
	c := &Client{Name: "Wiki", URL: srv.URL, Header: http.Header{"Authorization": {"secret"}}}
	var got json.RawMessage
	answers = append(answers, code(429, "1", ""), code(200, "", "[1]"))
	begin := time.Now()
	if _, err := c.Get(t.Context(), "/x", &got); err != nil || string(got) != "[1]" || time.Since(begin) < time.Second {
		t.Error(err, string(got), time.Since(begin))
	}
	for want, a := range map[string]func(http.ResponseWriter){
		"Wiki answered 404 Not Found: no page":   code(404, "", `{"message":"no page"}`),
		"Wiki answered 400 Bad Request: bad ids": code(400, "", `{"errorMessages":["bad","ids"],"errors":{"a":"b"}}`),
		"Wiki answered 403 Forbidden: closed":    code(403, "", `{"errors":[{"title":"closed"}]}`),
		"Wiki answered 401 Unauthorized":         code(401, "", `<html>`),
		"it asks to wait 1h0m0s":                 code(429, "3600", ""),
	} {
		asked, answers = 0, append(answers, a)
		if _, err := c.Get(t.Context(), "/x", &got); err == nil || !strings.Contains(err.Error(), want) || asked != 1 {
			t.Errorf("%s: %v, %d", want, err, asked)
		}
	}
	asked = 0
	if _, err := c.Get(t.Context(), "https://evil.example/x", &got); err == nil || asked != 0 {
		t.Error("another server was asked")
	}
}

func TestServer(t *testing.T) {
	for in, want := range map[string]string{
		"https://Acme.atlassian.net/wiki/": "https://acme.atlassian.net", "http://127.0.0.1:1": "http://127.0.0.1:1",
		"http://acme.atlassian.net": "", "acme": "", "https://a:b@acme.net": "",
	} {
		u, err := Server(in)
		if got := fmt.Sprint(u); (err == nil) != (want != "") || want != "" && got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
}
