package sources

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestParse(t *testing.T) {
	t.Setenv("HOME", "/home/ann")
	for from, want := range map[string]Source{
		"jira:pay": {"jira/PAY", "jira", "PAY", false},
		"drive:https://drive.google.com/drive/folders/1Ab_c?usp=sharing": {"drive/1Ab_c", "drive", "1Ab_c", false},
		"slack:#payments":       {"slack/payments", "slack", "payments", false},
		"github:acme/orders":    {"acme/orders", "github", "acme/orders", false},
		"commits:~/code/orders": {"commits/orders", "commits", "/home/ann/code/orders", false},
		"~/wiki":                {"wiki", "", "/home/ann/wiki", false},
		"../x:y":                {"x:y", "", "/x:y", false},
		"/srv/docs/":            {"docs", "", "/srv/docs", false},
	} {
		if got, err := Parse(from, "", "/etc"); err != nil || got != want {
			t.Errorf("%s: %+v %v", from, got, err)
		}
	}
	if got, err := Parse("notion:all", "handbook", "/"); err != nil || got.Name != "handbook" {
		t.Error(got, err)
	}
	for _, from := range []string{"", "jira:"} {
		if _, err := Parse(from, "", "/"); err == nil {
			t.Error(from)
		}
	}
}

func TestSync(t *testing.T) {
	t.Setenv("ATLASSIAN_URL", "")
	s := storetest.Open(t)
	dir := t.TempDir()
	storetest.Write(t, dir, map[string]string{"wiki/a.md": "# A\n", "drive/b.md": "# B\n", "old/c.md": "# C\n"})
	file := filepath.Join(dir, "crossripple.yaml")
	load := func(text string) ([]Source, error) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(file)
	}
	for text, want := range map[string]string{
		"":                         "names no sources",
		"- wiki\n- from: x/wiki\n": `the name "wiki"`,
		"- from: wiki\n  nam: x\n": `line 2: "nam" is not known`,
		"- name: x\n":              "names no source",
		"sources: [wiki]\n":        "cannot unmarshal",
	} {
		if _, err := load(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	storetest.Index(t, s, "old", filepath.Join(dir, "old"))
	all, err := load("- from: drive\n  name: handbook\n- jira:PAY # there are no settings for it\n- wiki\n")
	if err != nil {
		t.Fatal(err)
	}
	run := func(want, wantLog string) {
		t.Helper()
		var out, log bytes.Buffer
		err := Sync(t.Context(), s, nil, all, false, &out, &log)
		if err == nil || !strings.HasSuffix(err.Error(), "of 3 sources were not updated") || out.String() != want || !strings.Contains(log.String(), wantLog) {
			t.Errorf("%v\n%s\n%s", err, out.String(), log.String())
		}
	}
	run("handbook: 1 files, 1 read, 0 removed\nwiki: 1 files, 1 read, 0 removed\n", "jira/PAY: not updated: set ATLASSIAN_URL")
	run("handbook: 1 files, 0 read, 0 removed\nwiki: 1 files, 0 read, 0 removed\n", "crossripple remove old")
	if err := os.Remove(filepath.Join(dir, "drive/b.md")); err != nil {
		t.Fatal(err)
	}
	run("wiki: 1 files, 0 read, 0 removed\n", "drive is empty")
	if rs, err := s.Repos(t.Context(), []string{"handbook"}); err != nil || len(rs) != 1 || rs[0].Files != 1 {
		t.Error("the index was emptied", rs, err)
	}

	c, err := s.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Release()
	if _, err := c.Exec(t.Context(), `SELECT pg_advisory_lock(hashtext('crossripple sync ' || current_database()))`); err != nil {
		t.Fatal(err)
	}
	if err := Sync(t.Context(), s, nil, all, false, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, ErrBusy) {
		t.Error(err)
	}
}
