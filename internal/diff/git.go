package diff

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"

	"github.com/b2pacific/crossripple/internal/index"
)

// git runs a command that only reads. Nothing that the configuration of the
// repository names may run, so there are no checkouts and no filters.
func git(ctx context.Context, root string, in io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "safe.directory=*", "-c", "core.fsmonitor=false", "-C", root}, args...)...) // #nosec G204 -- the user names the folder and the commit
	// A part of a clone must not get the rest from a server.
	c.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	c.Stdin = in
	out, err := c.Output()
	var e *exec.ExitError
	if errors.As(err, &e) {
		return nil, fmt.Errorf("git %s: %s", args[0], bytes.TrimSpace(e.Stderr))
	}
	return out, err
}

// baseOf is the commit at which the work in a folder began.
func baseOf(ctx context.Context, root, name string) (string, error) {
	names := []string{name}
	if name == "" {
		names = []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"}
	}
	for _, n := range names {
		b, err := git(ctx, root, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", n+"^{commit}")
		if err != nil {
			continue
		}
		commit := strings.TrimSpace(string(b))
		if b, err = git(ctx, root, nil, "merge-base", commit, "HEAD"); err != nil {
			return "", fmt.Errorf("%s and HEAD have no commit in common; a clone that is not complete needs more of the history (fetch-depth: 0 in GitHub Actions)", n)
		}
		return strings.TrimSpace(string(b)), nil
	}
	if name != "" {
		return "", fmt.Errorf("git does not know the commit %q in %s", name, root)
	}
	return "", fmt.Errorf("no main branch was found in %s; say what to compare with: crossripple diff PATH BASE", root)
}

// checkout writes the files of a commit into an empty folder, as they are in
// git. Links and files that the index leaves out for their size are not written.
func checkout(ctx context.Context, root, commit, to string) ([]string, error) {
	list, err := git(ctx, root, nil, "ls-tree", "-r", "-l", "-z", commit)
	if err != nil {
		return nil, err
	}
	paths := []string{} // not nil, also if there are none
	var ids strings.Builder
	for e := range strings.SplitSeq(string(list), "\x00") {
		about, p, ok := strings.Cut(e, "\t")
		f := strings.Fields(about) // mode, type, id and size
		if !ok || len(f) != 4 || f[1] != "blob" || !strings.HasPrefix(f[0], "100") {
			continue
		}
		if n, err := strconv.Atoi(f[3]); err != nil || n > index.Large {
			continue
		}
		paths = append(paths, p)
		ids.WriteString(f[2] + "\n")
	}
	blobs, err := git(ctx, root, strings.NewReader(ids.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(to) // no path can lead out of it
	if err != nil {
		return nil, err
	}
	defer dir.Close() //nolint:errcheck // the files are closed
	r := bufio.NewReader(bytes.NewReader(blobs))
	for _, p := range paths {
		head, err := r.ReadString('\n')
		f := strings.Fields(head)
		if err != nil || len(f) != 3 {
			return nil, fmt.Errorf("git cat-file: %s of %s is missing", p, commit)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, err
		}
		b := make([]byte, n+1) // with the line break
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		if err := dir.MkdirAll(path.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := dir.WriteFile(p, b[:n], 0o600); err != nil {
			return nil, err
		}
	}
	return paths, nil
}
