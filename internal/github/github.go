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
	"github.com/b2pacific/crossripple/internal/remote"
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
	dir, err := remote.Folder()
	if err != nil {
		return nil, err
	}
	c := &Client{URL: strings.TrimSuffix(os.Getenv("GITHUB_API_URL"), "/"), Dir: filepath.Join(dir, "github")}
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
	Since    time.Time         `json:"since,omitzero"` // of all lists, in what older versions wrote
	Lists    map[string]*place `json:"lists"`
	Issues   map[int]issue     `json:"issues"`
	Comments map[int64]comment `json:"comments"` // in the discussion
	Reviews  map[int64]comment `json:"reviews"`  // on lines of code
	// Changes are the ones of pull requests. If one is not here, nobody asked yet.
	Changes map[int]change `json:"changes"`
}

// A place says how far a list was read.
type place struct {
	Since time.Time `json:"since,omitzero"` // what changed before is known
	// Page is the last one that was read if an error stopped it, and Began the time
	// of the first one.
	Page  string    `json:"page,omitempty"`
	Began time.Time `json:"began,omitzero"`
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
	var st state
	if full || !remote.Load(dir, &st) || st.Issues == nil || st.Comments == nil || st.Reviews == nil {
		st = state{Issues: map[int]issue{}, Comments: map[int64]comment{}, Reviews: map[int64]comment{}}
	}

	if st.Changes == nil {
		st.Changes = map[int]change{}
	}
	if st.Lists == nil {
		st.Lists = map[string]*place{"issues": {Since: st.Since}, "issues/comments": {Since: st.Since}, "pulls/comments": {Since: st.Since}}
	}

	err = c.update(ctx, &st, repo)
	if err != nil && len(st.Issues)+len(st.Comments)+len(st.Reviews) == 0 {
		return "", nil, err // there is nothing to keep
	}
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, st); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, err
	}
	threads, texts := st.texts(repo)
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

// update puts into st what is new. With an error, it has what came until then.
func (c *Client) update(ctx context.Context, st *state, repo string) error {
	var issues []issue
	var comments, reviews []comment
	errs := make([]error, 3)
	var wg sync.WaitGroup
	wg.Go(func() { issues, errs[0] = all[issue](ctx, c, repo, "issues", st.Lists["issues"]) })
	wg.Go(func() { comments, errs[1] = all[comment](ctx, c, repo, "issues/comments", st.Lists["issues/comments"]) })
	wg.Go(func() { reviews, errs[2] = all[comment](ctx, c, repo, "pulls/comments", st.Lists["pulls/comments"]) })
	wg.Wait()
	for _, i := range issues {
		st.Issues[i.Number] = i
		delete(st.Changes, i.Number) // there can be new commits
	}
	for _, x := range comments {
		st.Comments[x.ID] = x
	}
	for _, x := range reviews {
		st.Reviews[x.ID] = x
	}
	for _, err := range errs { // mostly they are the same
		if err != nil {
			return err
		}
	}
	if c.Token == "" {
		return nil
	}
	var ask []int
	for n, i := range st.Issues {
		if _, ok := st.Changes[n]; !ok && i.changes() {
			ask = append(ask, n)
		}
	}
	slices.Sort(ask)
	changes, err := c.changed(ctx, repo, ask)
	maps.Copy(st.Changes, changes)
	return err
}

// refused is an answer that stays the same if the request is sent again.
type refused struct{ error }

// all reads a list from its place to its end. The oldest come first: what is new
// then comes at the end, and nothing moves to a page that was read already. With
// an error, it gives what came until then, and the next call goes on from there.
func all[T any](ctx context.Context, c *Client, repo, list string, at *place) (out []T, err error) {
	q := url.Values{"sort": {"created"}, "direction": {"asc"}, "per_page": {"100"}}
	if list == "issues" {
		q.Set("state", "all")
	}
	if !at.Since.IsZero() {
		q.Set("since", at.Since.UTC().Format(time.RFC3339))
	}
	next := c.URL + "/repos/" + repo + "/" + list + "?" + q.Encode()
	on := strings.HasPrefix(at.Page, c.URL+"/") // no other server must get the token
	if on {
		// The last page comes again, as what was deleted since then moved others to it.
		next = at.Page
	} else {
		at.Began = time.Time{}
	}
	for next != "" {
		var part []T
		h, err := c.get(ctx, http.MethodGet, next, nil, &part)
		if on && next == at.Page && errors.As(err, new(refused)) {
			*at = place{Since: at.Since} // GitHub does not know this page any more
			return all[T](ctx, c, repo, list, at)
		}
		if err != nil {
			return out, fmt.Errorf("%s of %s: %w", list, repo, err)
		}
		out = append(out, part...)
		if at.Began.IsZero() {
			// The clock of the server counts, as it writes the times.
			if at.Began, err = http.ParseTime(h.Get("Date")); err != nil {
				return out, fmt.Errorf("%s of %s: the answer has no date", list, repo)
			}
		}
		at.Page = next
		if next = following(h.Get("Link")); next != "" && !strings.HasPrefix(next, c.URL+"/") {
			return out, errors.New("GitHub names another server for the next page") // it must not get the token
		}
	}
	// The answer can be a little older than its date.
	*at = place{Since: at.Began.Add(-time.Minute)}
	if on { // the list began in another run, and more can have changed since then
		more, err := all[T](ctx, c, repo, list, at)
		return append(out, more...), err
	}
	return out, nil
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
	if limited := h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != ""; !limited {
		switch res.StatusCode {
		case http.StatusNotFound, http.StatusGone, http.StatusUnprocessableEntity:
			err = refused{err}
		}
	}
	return nil, res.StatusCode, err
}
