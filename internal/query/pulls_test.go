package query_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestPulls(t *testing.T) {
	s := storetest.Open(t)
	top := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "git@github.com:me/Orders.git"}, {"remote", "add", "upstream", "https://github.com/Acme/orders"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", top}, args...)...).CombinedOutput(); err != nil {
			t.Skip(string(out), err)
		}
	}
	// Only a folder of the clone is in the index.
	storetest.Write(t, top, map[string]string{"api/refund.go": "package api\n\nfunc giveBack() {}\n", "api/other.go": "package api\n\nfunc other() {}\n"})
	storetest.Index(t, s, "code", filepath.Join(top, "api"))

	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	texts, threads := map[string]string{}, []index.Thread{}
	add := func(p string, pull *index.Pull) {
		texts[p] = "# " + p + "\n\nIt is auto-generated.\n"
		threads = append(threads, index.Thread{Path: p, Pull: pull})
	}
	for n := 1; n <= 12; n++ {
		add(fmt.Sprintf("pulls/%d.md", n), &index.Pull{Number: n, Title: "T", Status: "Open", Files: []string{"api/refund.go", "x"}})
	}
	add("pulls/13.md", &index.Pull{Number: 13, Files: []string{"refund.go"}})
	add("issues/14.md", nil)
	texts["issues/14.md"] = "# Slow\n" + strings.Repeat("\n## ann\n\nThe warehouse is slow.\n", 5)
	add("issues/15.md", nil)
	texts["issues/15.md"] = "# Else\n\nSomebody painted the old warehouse in a colour that nobody else in the whole town would like to see.\n"
	add("issues/16.md", nil)
	texts["issues/16.md"] = "# Hours\n\n## wen-long, 2026-01-02\n\nYes.\n\n## ann, 2026-01-03\n\nA delivery takes very long on Sundays.\n"
	storetest.Write(t, root, texts)
	run := func(name, remote string) *index.Result {
		t.Helper()
		res, err := index.Threads(t.Context(), s, rules, name, root, remote, threads)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run("acme/orders", "acme/Orders")
	run("else/orders", "else/orders") // another project with the same paths
	if res := run("acme/orders", "acme/orders"); res.Changed != 0 || res.Files != 16 {
		t.Errorf("%+v", res)
	}

	q := query.Reader{Store: s}
	pulls := func(q query.Reader, what string) string {
		t.Helper()
		im, err := q.Impact(t.Context(), "", what)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range im.Pulls {
			out = append(out, fmt.Sprint(p.Repo, " ", p.Number, " ", p.Files))
		}
		return strings.Join(out, ", ")
	}
	if got := pulls(q, "giveBack"); got != "acme/orders 12 [api/refund.go], acme/orders 11 [api/refund.go], acme/orders 10 [api/refund.go], acme/orders 9 [api/refund.go], acme/orders 8 [api/refund.go]" {
		t.Error(got)
	}
	if got := pulls(q, "other") + pulls(q.Within([]string{"code"}), "giveBack"); got != "" {
		t.Error(got)
	}
	// New files in a pull request count, although its text is the same.
	threads[0].Pull.Files = []string{"api/other.go"}
	if res := run("acme/orders", "acme/orders"); res.Changed != 1 {
		t.Errorf("%+v", res)
	}
	if got := pulls(q, "other"); got != "acme/orders 1 [api/other.go]" {
		t.Error(got)
	}

	// The name of an author is not the subject, but it can be found.
	for text, want := range map[string]string{"how long is a delivery": "Hours > ann, 2026-01-03", "what did wen-long say": "Hours > wen-long, 2026-01-02"} {
		if hits, _, err := q.Search(t.Context(), text, 1); err != nil || len(hits) != 1 || hits[0].Title != want {
			t.Errorf("%s: %+v %v", text, hits, err)
		}
	}

	// A long discussion does not hide the others, but nothing is lost.
	hits, _, err := q.Within([]string{"acme/orders"}).Search(t.Context(), "warehouse slow", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, filepath.Base(h.Path))
	}
	if s := strings.Join(got, " "); s != "14.md 14.md 15.md 14.md 14.md 14.md 14.md" {
		t.Error(s)
	}
}
