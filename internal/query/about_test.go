package query_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestAbout(t *testing.T) {
	s := storetest.Open(t)
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	code := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "https://github.com/acme/orders"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", code}, args...)...).CombinedOutput(); err != nil {
			t.Skip(string(out), err)
		}
	}
	storetest.Write(t, code, map[string]string{"refund.go": "package api\n\n// See PAY-12.\nfunc giveBack() {}\n"})
	storetest.Index(t, s, "orders", code)
	shelf := t.TempDir()
	storetest.Write(t, shelf, map[string]string{"PAY-12-notes.md": "# Notes\n\nAsk about GHOST-1.\n"})
	storetest.Index(t, s, "shelf", shelf)

	threads := func(name, remote string, texts map[string]string, all ...index.Thread) int {
		t.Helper()
		root := t.TempDir()
		storetest.Write(t, root, texts)
		res, err := index.Threads(t.Context(), s, rules, name, root, remote, all)
		if err != nil {
			t.Fatal(err)
		}
		return res.Changed
	}
	threads("jira/PAY", "", map[string]string{
		"issues/PAY-12.md": "# Refunds fail (PAY-12)\n\nBug. Part of: PAY-1. See the policy.\n",
		"issues/PAY-13.md": "# Else (PAY-13)\n",
	}, index.Thread{Path: "issues/PAY-12.md", Key: "PAY-12", Title: "Refunds fail", Status: "Done", Hidden: "https://acme.atlassian.net/wiki/spaces/ENG/pages/11/x"},
		index.Thread{Path: "issues/PAY-13.md", Key: "PAY-13", Title: "Else", Status: "Open"})
	threads("confluence/ENG", "", map[string]string{"pages/11.md": "# Refund policy\n\nThirty days.\n"},
		index.Thread{Path: "pages/11.md", Page: true, Key: "confluence:11", Title: "Refund policy"})
	pulls := map[string]string{
		"pulls/7.md":  "# Retry (#7)\n\nFixes #3.\n\n## ann, 2026-01-02\n\nLike PAY-13.\n",
		"issues/3.md": "# Twice (#3)\n\nMoney comes twice.\n",
	}
	pull := index.Thread{Path: "pulls/7.md", Key: "acme/Orders#7", Title: "Retry", Status: "Open", Hidden: "FIX/PAY-12-X", Pull: &index.Pull{Number: 7, Title: "Retry", Status: "Open", Files: []string{"refund.go"}}}
	issue := index.Thread{Path: "issues/3.md", Key: "acme/Orders#3", Title: "Twice", Status: "Open"}
	threads("acme/orders", "acme/Orders", pulls, pull, issue)

	q := query.Reader{Store: s}
	show := func(q query.Reader, what string) string {
		t.Helper()
		a, err := q.About(t.Context(), what)
		if err != nil {
			t.Fatal(what, err)
		}
		var b strings.Builder
		a.Write(&b)
		return b.String()
	}
	want := `PAY-12 Refunds fail (Done)
  jira/PAY/issues/PAY-12.md:1

It names:
  confluence/ENG/pages/11.md:1  Refund policy

It is named by:
  acme/orders/pulls/7.md:1  acme/Orders#7 Retry (Open)
    changes refund.go
  orders/refund.go:3  giveBack
`
	for _, what := range []string{"PAY-12", "pay-12", "https://acme.atlassian.net/browse/PAY-12", "jira/PAY/issues/PAY-12.md"} {
		if got := show(q, what); got != want {
			t.Errorf("%s: %s", what, got)
		}
	}
	for what, part := range map[string]string{
		"acme/orders#7": "It names:\n  jira/PAY/issues/PAY-12.md:1  PAY-12 Refunds fail (Done)\n  acme/orders/issues/3.md:3  acme/Orders#3 Twice (Open)\n  jira/PAY/issues/PAY-13.md:7  PAY-13 Else (Open)\n",
		"https://acme.atlassian.net/wiki/spaces/ENG/pages/11/Fix+PAY-13": "It is named by:\n  jira/PAY/issues/PAY-12.md:1  PAY-12 Refunds fail (Done)\n",
		"GHOST-1":               "not in the index itself, but it is named there.\n\nIt is named by:\n  shelf/PAY-12-notes.md:3  Notes\n",
		"shelf/PAY-12-notes.md": "Nothing else in the index names it.",
	} {
		if got := show(q, what); !strings.Contains(got, part) {
			t.Errorf("%s: %s", what, got)
		}
	}
	// Who may not see a source does not learn of it, not even by a name.
	if got := show(q.Within([]string{"jira/PAY"}), "PAY-12"); strings.Contains(got, "orders") || strings.Contains(got, "policy") {
		t.Error(got)
	}
	for _, what := range []string{"PAY-99", "PAY-1 "} {
		if _, err := q.Within([]string{"orders"}).About(t.Context(), what); !errors.Is(err, store.ErrNotFound) {
			t.Error(what, err)
		}
	}

	// A change leads to its reasons, but not to what only a comment names.
	reasons := func(q query.Reader) string {
		t.Helper()
		im, err := q.Impact(t.Context(), "", "giveBack")
		if err != nil || len(im.Pulls) != 1 {
			t.Fatal(im, err)
		}
		var out []string
		for _, r := range im.Pulls[0].Reasons {
			out = append(out, r.Key)
		}
		return strings.Join(out, " ")
	}
	if got := reasons(q); got != "PAY-12 acme/Orders#3" {
		t.Error(got)
	}
	if got := reasons(q.Within([]string{"orders", "acme/orders"})); got != "acme/Orders#3" {
		t.Error(got)
	}
	// Another branch counts, although the text is the same.
	pull.Hidden = ""
	if n := threads("acme/orders", "acme/Orders", pulls, pull, issue); n != 1 {
		t.Error(n)
	}
	if got := reasons(q); got != "acme/Orders#3" {
		t.Error(got)
	}
}
