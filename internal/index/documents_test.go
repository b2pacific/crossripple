package index_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

const mail = "Subject: Refund limits\nContent-Type: text/plain\n\nGold customers can get 500 back.\n"

func TestDocuments(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"spec/limits.eml": mail,
		"page.html":       "<title>Runbook</title><p>Restart the warehouse.</p>",
		"tiers.csv":       "tier,limit\ngold,500\n",
		"policy.md":       "# Policy\nDo not modify an invoice.\n",
		"broken.pdf":      "%PDF-1.4",
		"~$open.docx":     "x\x00",
	})
	q := query.Reader{Store: s, Only: query.Docs}
	first := func(text string) string {
		t.Helper()
		hits, _, err := q.Search(t.Context(), text, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			return ""
		}
		return hits[0].Path + " " + hits[0].Title
	}
	res := storetest.Index(t, s, "wiki", root)
	if res.Files != 5 || len(res.Unread) != 1 || !strings.HasPrefix(res.Unread[0], "broken.pdf: ") {
		t.Fatalf("%+v", res)
	}
	for text, want := range map[string]string{
		"what can gold customers get back": "spec/limits.eml Refund limits",
		"restart warehouse":                "page.html Runbook",
		"tier":                             "tiers.csv ",
		"modify an invoice":                "policy.md Policy",
	} {
		if got := first(text); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	// The lines are the ones of the text that was found.
	if text, _, _, _, err := q.Read(t.Context(), "wiki", "spec/limits.eml", 1, 1); err != nil || text != "# Refund limits" {
		t.Error(text, err)
	}
	if text, _, _, _, err := q.Read(t.Context(), "wiki", "page.html", 1, 1); err != nil || text != "# Runbook" {
		t.Error(text, err)
	}
	if res = storetest.Index(t, s, "wiki", root); res.Changed != 0 {
		t.Errorf("nothing changed: %+v", res)
	}
	q.Only = query.Code
	if got := first("warehouse invoice gold"); got != "" {
		t.Error("this is no code:", got)
	}

	// In a repository, a page is a part of the program.
	if out, err := exec.CommandContext(t.Context(), "git", "init", root).CombinedOutput(); err != nil {
		t.Skip(string(out), err)
	}
	if res = storetest.Index(t, s, "wiki", root); res.Files != 4 || res.Changed != 1 || res.Removed != 1 {
		t.Errorf("%+v", res)
	}
	if text, _, _, _, err := q.Read(t.Context(), "wiki", "page.html", 1, 1); err != nil || !strings.HasPrefix(text, "<title>") {
		t.Error(text, err)
	}
}

func TestPages(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	text := "# Refunds\n\n### One\nrefunds a\n\n### Two\nrefunds b\n\n### Three\nrefunds c\n\n## Wen Queue, 2026-01-02\n\nrefunds d\n"
	storetest.Write(t, root, map[string]string{"pages/1.md": text, "issues/1.md": text})
	threads := []index.Thread{{Path: "pages/1.md", Page: true}, {Path: "issues/1.md"}}
	if _, err := index.Threads(t.Context(), s, nil, "wiki", root, "", threads); err != nil {
		t.Fatal(err)
	}
	q := query.Reader{Store: s}
	hits, _, err := q.Search(t.Context(), "refunds", 6)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, h := range hits {
		if h.Path == "pages/1.md" {
			n++
		}
	}
	if n != 4 || len(hits) != 6 {
		t.Errorf("%d of %d are from the page", n, len(hits))
	}
	var titles, remotes int
	if err := s.QueryRow(t.Context(), `SELECT count(*) FROM chunk WHERE words @@ 'queue:A'`).Scan(&titles); err != nil || titles != 0 {
		t.Error("a name counts as a title", titles, err)
	}
	if err := s.QueryRow(t.Context(), `SELECT cardinality(remotes) FROM repo WHERE name = 'wiki'`).Scan(&remotes); err != nil || remotes != 0 {
		t.Error(remotes, err)
	}
}
