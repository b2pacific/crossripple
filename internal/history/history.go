// Package history keeps the messages of commits as text files, so they can be
// indexed like other documents. They often name the issue behind a change, also
// where nobody uses pull requests.
package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/git"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

const (
	// most is the number of commits that are kept, the newest ones.
	most = 20_000
	// mostFiles is the largest change whose files are kept. One that touches
	// more, such as a new format for all code, says nothing about each of them.
	mostFiles = 100
)

type commit struct {
	ID      string
	By      string
	At      int64
	Merge   bool
	Message string
	Files   []string // from the top of the repository
}

// state is what is known of a clone.
type state struct {
	Head    string
	Commits []commit // the newest first
}

// Sync reads the commits of the clone at root that are new since the last time,
// or all if full. It takes those of the main branch, and if root is a folder in a
// clone, only those that touch it. It returns the folder with the text files, and
// what they are.
func Sync(ctx context.Context, root string, full bool, log io.Writer) (texts string, threads []index.Thread, err error) {
	top, err := remote.Folder()
	if err != nil {
		return "", nil, err
	}
	return sync(ctx, root, top, full, log)
}

func sync(ctx context.Context, root, top string, full bool, log io.Writer) (texts string, threads []index.Thread, err error) {
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return "", nil, err
	}
	head := ""
	for _, n := range []string{"origin/HEAD", "origin/main", "origin/master", "HEAD"} {
		if head, err = ask(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", n+"^{commit}"); err == nil {
			break
		}
	}
	if err != nil {
		if _, bad := ask(ctx, root, "rev-parse", "--git-dir"); bad != nil {
			return "", nil, bad
		}
		return "", nil, fmt.Errorf("%s has no commits", root)
	}
	if s, _ := ask(ctx, root, "rev-parse", "--is-shallow-repository"); s == "true" {
		_, _ = fmt.Fprintln(log, "this clone has only a part of the history; git fetch --unshallow gets the rest")
	}

	// Two clones can have the same name.
	sum := sha256.Sum256([]byte(root))
	dir := filepath.Join(top, "commits", hex.EncodeToString(sum[:8]))
	var st state
	if full || !remote.Load(dir, &st) || st.Head == "" {
		st = state{}
	}
	if st.Head != head {
		if st.Head != "" {
			if _, err := ask(ctx, root, "merge-base", "--is-ancestor", st.Head, head); err != nil {
				st = state{} // the history was written anew
			}
		}
		added, err := read(ctx, root, st.Head, head)
		if err != nil {
			return "", nil, err
		}
		st.Head, st.Commits = head, append(added, st.Commits...)
		if len(st.Commits) >= most {
			st.Commits = st.Commits[:most]
			_, _ = fmt.Fprintf(log, "only the last %d commits are read\n", most)
		}
	}
	threads, files := st.texts(address(ctx, root))
	if len(threads) == 0 {
		return "", nil, errors.New("no commit has a message that says something")
	}
	texts = remote.Texts(dir)
	if err := remote.Write(texts, files); err != nil {
		return "", nil, err
	}
	return texts, threads, remote.Save(dir, st)
}

func ask(ctx context.Context, root string, args ...string) (string, error) {
	out, err := git.Run(ctx, root, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// read gets the commits after old up to head.
func read(ctx context.Context, root, old, head string) ([]commit, error) {
	which := head
	if old != "" {
		which = old + ".." + head
	}
	// A merge has the files of all that it brought, as a pull request has.
	args := []string{
		"log", "-z", "--max-count=" + strconv.Itoa(most), "--format=%x1e%H%x1f%aN%x1f%ct%x1f%P%x1f%B%x1f", "--name-only", "--no-renames", "--diff-merges=first-parent",
		"--no-relative", "--no-show-signature", "--no-color", "--no-ext-diff", "--no-textconv", "--encoding=UTF-8", which, "--",
	}
	if prefix, err := ask(ctx, root, "rev-parse", "--show-prefix"); err != nil {
		return nil, err
	} else if prefix != "" {
		args = append(args, ".")
	}
	out, err := git.Run(ctx, root, nil, args...)
	if err != nil {
		return nil, err
	}
	var all []commit
	for part := range strings.SplitSeq(strings.ToValidUTF8(string(out), ""), "\x1e") {
		f := strings.Split(part, "\x1f")
		if len(f) != 6 || !number.MatchString(f[0]) {
			continue // the space before the first one, or a strange message
		}
		c := commit{ID: f[0], By: remote.Line(f[1]), Merge: strings.Contains(f[3], " "), Message: strings.TrimSpace(f[4])}
		if c.At, err = strconv.ParseInt(f[2], 10, 64); err != nil {
			return nil, fmt.Errorf("git log: the time of %s: %w", c.ID, err)
		}
		for p := range strings.SplitSeq(f[5], "\x00") {
			if p = strings.Trim(p, "\n"); p != "" {
				c.Files = append(c.Files, p)
			}
		}
		if len(c.Files) > mostFiles {
			c.Files = nil
		}
		all = append(all, c)
	}
	return all, nil
}

var (
	number   = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
	onGitHub = regexp.MustCompile(`github\.com[/:]([^/:\s]+/[^/:\s]+?)(?:\.git)?/?$`)
	// Lines at the end for programs. Who signed says nothing about the change.
	trailer = regexp.MustCompile(`(?im)^(?:signed-off-by|co-authored-by|reviewed-by|acked-by|tested-by|change-id|git-svn-id|cherry-picked from):.*$`)
	gaps    = regexp.MustCompile(`\n\s*\n\s*\n`)
	merge   = regexp.MustCompile(`^Merge (?:remote-tracking )?(?:branch|tag|commit)`)
)

// address is the page of the repository on GitHub, or "".
func address(ctx context.Context, root string) string {
	for _, n := range []string{"upstream", "origin"} {
		if u, err := ask(ctx, root, "config", "--local", "--get", "remote."+n+".url"); err == nil {
			if m := onGitHub.FindStringSubmatch(u); m != nil {
				return "https://github.com/" + m[1]
			}
		}
	}
	return ""
}

func (st *state) texts(address string) (threads []index.Thread, texts map[string]string) {
	texts = map[string]string{}
	for _, c := range st.Commits {
		title, body, _ := strings.Cut(c.Message, "\n")
		title = remote.Line(title)
		body = strings.TrimSpace(gaps.ReplaceAllString(trailer.ReplaceAllString(body, ""), "\n\n"))
		if !c.says(title, body) {
			continue
		}
		at := time.Unix(c.At, 0)
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", title)
		if address != "" {
			fmt.Fprintf(&b, "%s/commit/%s\n", address, c.ID)
		}
		fmt.Fprintf(&b, "Commit %s by %s, %s.\n", c.ID[:12], c.By, remote.Day(at))
		if body != "" {
			b.WriteString("\n" + remote.Below(body) + "\n")
		}
		t := index.Thread{
			Path: "commits/" + c.ID + ".md", Past: true, Key: "commit:" + c.ID, Title: title, Status: remote.Day(at),
			Pull: &index.Pull{Commit: true, Number: int(c.At), Title: title, Status: remote.Day(at), Files: c.Files},
		}
		threads = append(threads, t)
		texts[t.Path] = b.String()
	}
	slices.SortFunc(threads, func(a, b index.Thread) int { return strings.Compare(a.Path, b.Path) })
	return threads, texts
}

// says tells whether a message helps anybody. "wip" does not, and neither do
// merges of branches, unless they name an issue. What bots write is left out.
func (c commit) says(title, body string) bool {
	if strings.HasSuffix(c.By, "[bot]") { // also with an issue, as these are lists of versions
		return false
	}
	if len(document.Refs(c.Message, "a/b")) > 0 {
		return true
	}
	if c.Merge && merge.MatchString(title) {
		return false
	}
	return body != "" || len(strings.Fields(title)) > 2
}
