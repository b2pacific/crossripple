package history_test

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/history"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Ann", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func titles(threads []index.Thread) map[string]index.Thread {
	out := map[string]index.Thread{}
	for _, t := range threads {
		out[t.Title] = t
	}
	return out
}

func TestSync(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache) // for a Mac
	t.Setenv("XDG_CACHE_HOME", cache)
	s := storetest.Open(t)
	root := t.TempDir()
	change := func(files map[string]string, message string, args ...string) {
		t.Helper()
		storetest.Write(t, root, files)
		git(t, root, "add", "-A")
		git(t, root, append([]string{"commit", "-q", "-m", message}, args...)...)
	}
	git(t, root, "init", "-q", "-b", "main")
	change(map[string]string{"api/refund.go": "package api\n\nfunc giveBack() {}\n"}, "wip")
	change(map[string]string{"api/refund.go": "package api\n\nfunc giveBack() { twice() }\n"}, "Retry refunds\n\n# Why\ngiveBack fails, see PAY-12 and #3.\n\nSigned-off-by: Ann <a@example.com>")
	change(map[string]string{"ünï.txt": "x"}, "Bump x from 1 to 2", "--author", "dependabot[bot] <x@example.com>")
	git(t, root, "switch", "-q", "-c", "work")
	change(map[string]string{"web.ts": "x"}, "one")
	git(t, root, "switch", "-q", "main")
	change(map[string]string{"other.txt": "x"}, "Say more in other")
	git(t, root, "merge", "-q", "--no-ff", "-m", "Merge pull request #7 from ann/fix-PAY-13", "work")
	git(t, root, "switch", "-q", "-c", "more")
	change(map[string]string{"web.ts": "y"}, "two")
	git(t, root, "switch", "-q", "main")
	git(t, root, "merge", "-q", "--no-ff", "-m", "Merge branch 'more' into main", "more")
	git(t, root, "remote", "add", "origin", "git@github.com:Acme/orders.git")
	git(t, root, "config", "log.showSignature", "true")

	var log bytes.Buffer
	run := func(at string, full bool, want ...string) (string, map[string]index.Thread) {
		t.Helper()
		texts, threads, err := history.Sync(t.Context(), at, full, &log)
		if err != nil {
			t.Fatal(err)
		}
		got := titles(threads)
		for _, w := range want {
			if _, ok := got[w]; !ok {
				t.Errorf("%q is missing in %v", w, got)
			}
		}
		if len(got) != len(want) {
			t.Error(got)
		}
		return texts, got
	}
	all := []string{"Retry refunds", "Say more in other", "Merge pull request #7 from ann/fix-PAY-13"}
	texts, got := run(root, false, all...)
	if f := got[all[2]].Pull.Files; strings.Join(f, " ") != "web.ts" {
		t.Error("a merge has the files that it brought:", f)
	}
	retry := got["Retry refunds"]
	id := strings.TrimPrefix(retry.Key, "commit:")

	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	commits := func(texts string, got map[string]index.Thread) {
		t.Helper()
		var threads []index.Thread
		for _, th := range got {
			threads = append(threads, th)
		}
		if _, err := index.Commits(t.Context(), s, rules, "commits/orders", texts, root, threads); err != nil {
			t.Fatal(err)
		}
	}
	commits(texts, got)
	q := query.Reader{Store: s}
	text, _, _, _, err := q.Read(t.Context(), "commits/orders", retry.Path, 0, 0)
	if want := "# Retry refunds\n\nhttps://github.com/Acme/orders/commit/" + id + "\nCommit " + id[:12] + " by Ann, " + retry.Status + ".\n\n### Why\ngiveBack fails, see PAY-12 and #3."; err != nil || text != want {
		t.Errorf("%q %v", text, err)
	}

	// The folder in the index is only a part of the clone.
	storetest.Index(t, s, "code", filepath.Join(root, "api"))
	jira := t.TempDir()
	storetest.Write(t, jira, map[string]string{"issues/PAY-12.md": "# Twice (PAY-12)\n"})
	if _, err := index.Threads(t.Context(), s, rules, "jira/PAY", jira, "", []index.Thread{{Path: "issues/PAY-12.md", Key: "PAY-12", Title: "Twice", Status: "Done"}}); err != nil {
		t.Fatal(err)
	}
	impact := func() *query.Impact {
		t.Helper()
		im, err := q.Impact(t.Context(), "", "giveBack")
		if err != nil {
			t.Fatal(err)
		}
		return im
	}
	im := impact()
	if len(im.Pulls) != 0 || len(im.Commits) != 1 || im.Commits[0].Title != "Retry refunds" || im.Commits[0].Number != 0 || len(im.Commits[0].Reasons) != 1 || im.Commits[0].Reasons[0].Key != "PAY-12" {
		t.Errorf("%+v", im)
	}
	if len(im.Documents) != 0 {
		t.Error("what was does not get wrong:", im.Documents)
	}
	for what, want := range map[string]string{id[:7]: "It names:\n  jira/PAY/issues/PAY-12.md", "PAY-12": "It is named by:\n  commits/orders/" + retry.Path + ":"} {
		var b strings.Builder
		if a, err := q.About(t.Context(), what); err != nil {
			t.Error(err)
		} else if a.Write(&b); !strings.Contains(b.String(), want) {
			t.Error(b.String())
		}
	}
	// A pull request in the index says more than its commit.
	pulls := t.TempDir()
	storetest.Write(t, pulls, map[string]string{"pulls/3.md": "# Retry (#3)\n"})
	pull := &index.Pull{Number: 3, Title: "Retry", Files: []string{"api/refund.go"}}
	if _, err := index.Threads(t.Context(), s, rules, "acme/orders", pulls, "acme/orders", []index.Thread{{Path: "pulls/3.md", Key: "acme/orders#3", Title: "Retry", Pull: pull}}); err != nil {
		t.Fatal(err)
	}
	if im = impact(); len(im.Pulls) != 1 || len(im.Commits) != 0 {
		t.Errorf("%+v", im)
	}

	// Only what is new is read, and a history that was written anew is read again.
	change(map[string]string{"web.ts": "z"}, "Close the third window")
	run(root, false, append(all, "Close the third window")...)
	git(t, root, "commit", "-q", "--amend", "-m", "Close the fourth window")
	run(root, false, append(all, "Close the fourth window")...)
	run(root, true, append(all, "Close the fourth window")...)
	run(filepath.Join(root, "api"), false, "Retry refunds")

	// The work on another branch is not what the code is.
	git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD~1")
	run(root, false, all...)
	if log.Len() != 0 {
		t.Error(log.String())
	}
	for _, at := range []string{t.TempDir(), filepath.Join(root, "nope")} {
		if _, _, err := history.Sync(t.Context(), at, false, &log); err == nil {
			t.Error(at)
		}
	}
}
