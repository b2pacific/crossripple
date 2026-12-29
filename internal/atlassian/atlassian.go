// Package atlassian keeps the issues of Jira and the pages of Confluence as text
// files, so they can be indexed like other documents. It reads from the cloud of
// Atlassian, and never writes there.
package atlassian

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/b2pacific/crossripple/internal/document"
	"github.com/b2pacific/crossripple/internal/remote"
)

// atOnce is the number of requests at the same time.
const atOnce = 4

// A Client reads from one site.
type Client struct {
	jira, wiki *remote.Client
	dir        string // for the files of all sources
	host       string
	known      bool // that is, with an account
}

// New makes a client with the settings of the environment.
func New() (*Client, error) {
	dir, err := remote.Folder()
	if err != nil {
		return nil, err
	}
	return client(os.Getenv("ATLASSIAN_URL"), os.Getenv("ATLASSIAN_EMAIL"), os.Getenv("ATLASSIAN_TOKEN"), dir)
}

func client(address, email, token, dir string) (*Client, error) {
	if address == "" {
		return nil, errors.New("set ATLASSIAN_URL, such as https://acme.atlassian.net")
	}
	u, err := remote.Server(address)
	if err != nil {
		return nil, fmt.Errorf("ATLASSIAN_URL: %w", err)
	}
	if (email == "") != (token == "") {
		return nil, errors.New("ATLASSIAN_EMAIL and ATLASSIAN_TOKEN belong together, but only one is set")
	}
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(email+":"+token)))
	}
	return &Client{
		jira: &remote.Client{Name: "Jira", URL: u.String(), Header: h},
		wiki: &remote.Client{Name: "Confluence", URL: u.String(), Header: h},
		dir:  dir, host: strings.ReplaceAll(u.Host, ":", "_"), known: token != "",
	}, nil
}

func (c *Client) folder(kind, key string) string { return filepath.Join(c.dir, kind, c.host, key) }

// explain says what to do about an error.
func (c *Client) explain(what string, err error) error {
	switch {
	case remote.Is(err, http.StatusUnauthorized) && c.known:
		err = fmt.Errorf("%w; are ATLASSIAN_EMAIL and ATLASSIAN_TOKEN right?", err)
	case !c.known && (remote.Is(err, http.StatusUnauthorized) || remote.Is(err, http.StatusForbidden) || remote.Is(err, http.StatusNotFound)):
		err = fmt.Errorf("%w; set ATLASSIAN_EMAIL and ATLASSIAN_TOKEN", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// none is the error if a source is empty. The service does not say why, and what
// is in the index must not go away because a token has ended.
func (c *Client) none(what string) error {
	err := fmt.Errorf("%s was not found, is empty, or the account may not see it", what)
	if !c.known {
		err = fmt.Errorf("%w; set ATLASSIAN_EMAIL and ATLASSIAN_TOKEN", err)
	}
	return err
}

type said struct {
	ID      string
	By      string
	Created time.Time
	HTML    string
}

// talk writes comments, the oldest first.
func talk(b *strings.Builder, all []said, read func(string) string) {
	slices.SortFunc(all, func(x, y said) int { return cmp.Or(x.Created.Compare(y.Created), cmp.Compare(x.ID, y.ID)) })
	for _, s := range all {
		if text := read(s.HTML); text != "" {
			fmt.Fprintf(b, "\n## %s, %s\n\n%s\n", someone(s.By), remote.Day(s.Created), text)
		}
	}
}

var address = regexp.MustCompile(`\bhref="([^"]+)"`)

// links are the addresses in a text and its comments, one on each line. The text
// file has only the words that are linked.
func links(text string, all []said) string {
	var out []string
	add := func(s string) {
		for _, m := range address.FindAllStringSubmatch(s, -1) {
			out = append(out, html.UnescapeString(m[1]))
		}
	}
	add(text)
	for _, s := range all {
		add(s.HTML)
	}
	return strings.Join(out, "\n")
}

func someone(name string) string {
	return cmp.Or(remote.Line(name), "someone") // the account was deleted
}

func plain(s string) string {
	text, err := document.HTML(s)
	if err != nil {
		return ""
	}
	return remote.Below(text)
}

// parts cuts a list into pieces of at most n.
func parts(all []string, n int) [][]string { return slices.Collect(slices.Chunk(all, n)) }

func query(kv ...string) string {
	q := url.Values{}
	for pair := range slices.Chunk(kv, 2) {
		q.Add(pair[0], pair[len(pair)-1])
	}
	return "?" + q.Encode()
}
