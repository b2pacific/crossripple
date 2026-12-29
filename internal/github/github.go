// Package github keeps the issues and pull requests of a repository on GitHub
// as text files, so they can be indexed like other documents.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/b2pacific/crossripple/internal/index"
)

const public = "https://api.github.com"

// A Client reads from GitHub. It never writes there.
type Client struct {
	URL   string // of the API
	Token string // or ""
	Dir   string // for the files of all repositories
}

// New makes a client with the settings of the environment. Without a token
// there, it takes the one of the gh program.
func New(ctx context.Context) (*Client, error) {
	dir, err := folder()
	if err != nil {
		return nil, err
	}
	c := &Client{URL: strings.TrimSuffix(os.Getenv("GITHUB_API_URL"), "/"), Dir: dir}
	if c.URL == "" {
		c.URL = public
	}
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if c.Token == "" {
			c.Token = os.Getenv(name)
		}
	}
	if c.Token == "" && c.URL == public { // the token is for no other server
		if out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output(); err == nil {
			c.Token = strings.TrimSpace(string(out))
		}
	}
	return c, nil
}

func folder() (string, error) {
	dir, err := os.UserCacheDir()
	return filepath.Join(dir, "crossripple", "github"), err
}

type user struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u *user) bot() bool { return u != nil && u.Type == "Bot" }

func (u *user) name() string {
	if u == nil || u.Login == "" {
		return "someone" // the account was deleted
	}
	return u.Login
}

type issue struct {
	Number  int       `json:"number"`
	Title   string    `json:"title"`
	Body    string    `json:"body"`
	URL     string    `json:"html_url"`
	State   string    `json:"state"`
	Reason  string    `json:"state_reason"`
	Draft   bool      `json:"draft"`
	User    *user     `json:"user"`
	Created time.Time `json:"created_at"`
	Closed  time.Time `json:"closed_at"`
	Labels  []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Pull *struct {
		Merged time.Time `json:"merged_at"`
	} `json:"pull_request"`
}

type comment struct {
	ID      int64     `json:"id"`
	Issue   string    `json:"issue_url,omitempty"`
	Pull    string    `json:"pull_request_url,omitempty"`
	Path    string    `json:"path,omitempty"` // of a comment on code
	Body    string    `json:"body"`
	User    *user     `json:"user"`
	Created time.Time `json:"created_at"`
}

// number of the issue or pull request that a comment belongs to.
func (c comment) number() int {
	s := c.Issue + c.Pull // it has one of them
	n, _ := strconv.Atoi(s[strings.LastIndexByte(s, '/')+1:])
	return n
}

// state is what is known of a repository.
type state struct {
	Since    time.Time         `json:"since"`
	Issues   map[int]issue     `json:"issues"`
	Comments map[int64]comment `json:"comments"` // in the discussion
	Reviews  map[int64]comment `json:"reviews"`  // on lines of code
	// Files are the ones that a pull request changes. If it is not here, nobody
	// asked yet.
	Files map[int][]string `json:"files"`
}

var name = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// Sync gets what changed since the last time, or everything if full. It returns
// the folder with the text files, and what they are. Without a token, GitHub does
// not tell which files a pull request changes.
func (c *Client) Sync(ctx context.Context, repo string, full bool) (root string, threads []index.Thread, err error) {
	if !name.MatchString(repo) || strings.HasSuffix(repo, "/.") || strings.HasSuffix(repo, "/..") {
		return "", nil, fmt.Errorf("%q is not OWNER/REPO", repo)
	}
	dir := filepath.Join(c.Dir, filepath.FromSlash(strings.ToLower(repo)))
	saved := filepath.Join(dir, "state.json")
	var st state
	if b, err := os.ReadFile(saved); err == nil && !full { // #nosec G304 -- the name was checked
		if json.Unmarshal(b, &st) != nil {
			st = state{} // everything is read again
		}
	}
	if st.Issues == nil || st.Comments == nil || st.Reviews == nil {
		st = state{Issues: map[int]issue{}, Comments: map[int64]comment{}, Reviews: map[int64]comment{}}
	}

	if st.Files == nil {
		st.Files = map[int][]string{}
	}

	var issues []issue
	var comments, reviews []comment
	var now time.Time
	errs := make([]error, 3)
	var wg sync.WaitGroup
	wg.Go(func() { issues, now, errs[0] = all[issue](ctx, c, repo, "issues", st.Since) })
	wg.Go(func() { comments, _, errs[1] = all[comment](ctx, c, repo, "issues/comments", st.Since) })
	wg.Go(func() { reviews, _, errs[2] = all[comment](ctx, c, repo, "pulls/comments", st.Since) })
	wg.Wait()
	for _, err := range errs { // mostly they are the same
		if err != nil {
			return "", nil, err
		}
	}
	for _, i := range issues {
		st.Issues[i.Number] = i
		delete(st.Files, i.Number) // there can be new commits
	}
	for _, x := range comments {
		st.Comments[x.ID] = x
	}
	for _, x := range reviews {
		st.Reviews[x.ID] = x
	}
	// The three lists did not begin at the same moment.
	st.Since = now.Add(-time.Minute)

	if c.Token != "" {
		var ask []int
		for n, i := range st.Issues {
			if _, ok := st.Files[n]; !ok && i.changes() {
				ask = append(ask, n)
			}
		}
		slices.Sort(ask)
		files, err := c.changed(ctx, repo, ask)
		if err != nil {
			return "", nil, err
		}
		maps.Copy(st.Files, files)
	}

	root = filepath.Join(dir, "text")
	threads, texts := st.texts()
	if err := write(root, texts); err != nil {
		return "", nil, err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(saved+".new", b, 0o600); err != nil {
		return "", nil, err
	}
	return root, threads, os.Rename(saved+".new", saved)
}

// Forget deletes the files of a repository, if the folder is one that Sync made.
func Forget(root string) error {
	dir, err := folder()
	if err != nil {
		return nil // then Sync made none
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil
	}
	rel, err := filepath.Rel(dir, root)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	if parts := strings.Split(filepath.ToSlash(rel), "/"); len(parts) != 3 || parts[2] != "text" {
		return nil
	}
	if err := os.RemoveAll(filepath.Dir(root)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(filepath.Dir(root))) // the owner, if there is nothing else
	return nil
}

// write makes the folder have these files and no others.
func write(root string, texts map[string]string) error {
	for _, d := range []string{"issues", "pulls"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			return err
		}
	}
	for p, text := range texts {
		at := filepath.Join(root, filepath.FromSlash(p))
		if b, err := os.ReadFile(at); err == nil && string(b) == text { // #nosec G304 -- our own file
			continue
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
	for _, d := range []string{"issues", "pulls"} {
		es, err := os.ReadDir(filepath.Join(root, d))
		if err != nil {
			return err
		}
		for _, e := range es {
			if p := d + "/" + e.Name(); texts[p] == "" {
				if err := dir.Remove(p); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// all reads a list to its end. The oldest come first: what is new then comes at
// the end, and nothing moves to a page that was read already.
func all[T any](ctx context.Context, c *Client, repo, list string, since time.Time) (out []T, now time.Time, err error) {
	q := url.Values{"sort": {"created"}, "direction": {"asc"}, "per_page": {"100"}}
	if list == "issues" {
		q.Set("state", "all")
	}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	next := c.URL + "/repos/" + repo + "/" + list + "?" + q.Encode()
	for next != "" {
		var part []T
		h, err := c.get(ctx, http.MethodGet, next, nil, &part)
		if err != nil {
			return nil, now, fmt.Errorf("%s of %s: %w", list, repo, err)
		}
		out = append(out, part...)
		if now.IsZero() {
			// The clock of the server counts, as it writes the times.
			if now, err = http.ParseTime(h.Get("Date")); err != nil {
				return nil, now, fmt.Errorf("%s of %s: the answer has no date", list, repo)
			}
		}
		if next = following(h.Get("Link")); next != "" && !strings.HasPrefix(next, c.URL+"/") {
			return nil, now, errors.New("GitHub names another server for the next page") // it must not get the token
		}
	}
	return out, now, nil
}

var link = regexp.MustCompile(`<([^<>]+)>;\s*rel="next"`)

func following(header string) string {
	if m := link.FindStringSubmatch(header); m != nil {
		return m[1]
	}
	return ""
}

const tries = 3

func (c *Client) get(ctx context.Context, method, address string, body []byte, into any) (http.Header, error) {
	for i := 1; ; i++ {
		h, code, err := c.once(ctx, method, address, body, into)
		if err == nil || i == tries || ctx.Err() != nil || code != 0 && code < 500 {
			return h, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(i) * time.Second):
		}
	}
}

func (c *Client) once(ctx context.Context, method, address string, body []byte, into any) (http.Header, int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "crossripple")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close() //nolint:errcheck // only read
	h := res.Header
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(into); err != nil {
			return nil, 0, err
		}
		return h, res.StatusCode, nil
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 10_000))
	var answer struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(b, &answer)
	err = fmt.Errorf("GitHub answered %s: %.200s", res.Status, answer.Message)
	switch {
	case h.Get("X-RateLimit-Remaining") == "0":
		if at, bad := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); bad == nil {
			err = fmt.Errorf("the limit of requests to GitHub is reached until %s", time.Unix(at, 0).Format("15:04"))
		}
		if c.Token == "" {
			err = fmt.Errorf("%w; with a GITHUB_TOKEN it is much higher", err)
		}
	case h.Get("Retry-After") != "":
		err = fmt.Errorf("GitHub asks to wait %s seconds", h.Get("Retry-After"))
	case res.StatusCode == http.StatusNotFound && c.Token == "":
		err = errors.New("it was not found; if it is private, set GITHUB_TOKEN or log in with gh")
	case res.StatusCode == http.StatusNotFound:
		err = errors.New("it was not found, or the token may not see it")
	}
	return nil, res.StatusCode, err
}
