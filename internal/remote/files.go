// Package remote has what all sources outside of this computer need: a folder
// for their texts, and requests that wait when a server asks for it.
package remote

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Folder is where the texts of all sources are kept.
func Folder() (string, error) {
	dir, err := os.UserCacheDir()
	return filepath.Join(dir, "crossripple"), err
}

const saved = "state.json"

// Load reads what Save wrote in dir. If that is not possible, it says false,
// and everything has to be read again.
func Load(dir string, into any) bool {
	b, err := os.ReadFile(filepath.Join(dir, saved)) // #nosec G304 -- our own file
	return err == nil && json.Unmarshal(b, into) == nil
}

// Save keeps what is known of a source.
func Save(dir string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	at := filepath.Join(dir, saved)
	if err := os.WriteFile(at+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(at+".new", at)
}

// Texts is the folder in dir with the files that are indexed.
func Texts(dir string) string { return filepath.Join(dir, "text") }

// Write makes the folder root have these files and no others.
func Write(root string, texts map[string]string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	for p, text := range texts {
		at := filepath.Join(root, filepath.FromSlash(p))
		if b, err := os.ReadFile(at); err == nil && string(b) == text { // #nosec G304 -- our own file
			continue
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			return err
		}
	}
	// Nothing outside of the folder can be deleted by way of a link in it.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close() //nolint:errcheck // nothing is open for writing
	return filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, at)
		if err != nil {
			return err
		}
		if _, ok := texts[filepath.ToSlash(rel)]; ok {
			return nil
		}
		return dir.Remove(rel)
	})
}

// Forget deletes what is kept of a source, if root is a folder that Texts made.
func Forget(root string) error {
	top, err := Folder()
	if err != nil {
		return nil // then nothing was kept
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return nil
	}
	rel, err := filepath.Rel(top, root)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	// Such as github/OWNER/REPO/text, commits/ID/text or notion/NAME/text.
	if len(parts) < 3 || len(parts) > 4 || parts[len(parts)-1] != "text" || !slices.Contains([]string{"github", "jira", "confluence", "notion", "slack", "commits", "drive"}, parts[0]) {
		return nil
	}
	dir := filepath.Dir(root)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if len(parts) == 4 {
		_ = os.Remove(filepath.Dir(dir)) // the owner, if there is nothing else
	}
	return nil
}

// Day writes a date.
func Day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// Line makes a text fit in a heading.
func Line(s string) string { return strings.Join(strings.Fields(s), " ") }

var heading = regexp.MustCompile(`^#{1,6}(\s)`)

// Below makes a text a part of another one: its headings go below ours.
func Below(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		if fence || !heading.MatchString(l) {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, "#"))
		lines[i] = strings.Repeat("#", min(n+2, 6)) + l[n:]
	}
	if fence {
		lines = append(lines, "```") // else the rest of the file is code
	}
	return strings.Join(lines, "\n")
}
