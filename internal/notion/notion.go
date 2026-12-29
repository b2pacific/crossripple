// Package notion keeps the pages of Notion as text files, so they can be indexed
// like other documents. It never writes to Notion.
package notion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

const (
	public  = "https://api.notion.com"
	version = "2026-12-01" // of the API
	// atOnce is the number of requests at the same time. Notion allows three in a
	// second for most workspaces, and says so when it is too much.
	atOnce = 3
)

// A Client reads the pages that are shared with one connection.
type Client struct {
	api *remote.Client
	dir string // for the files of all sources
	log io.Writer
}

// New makes a client with the settings of the environment. It tells log what a
// person should know.
func New(log io.Writer) (*Client, error) {
	dir, err := remote.Folder()
	if err != nil {
		return nil, err
	}
	token := os.Getenv("NOTION_TOKEN")
	if token == "" {
		return nil, errors.New("set NOTION_TOKEN to the token of a connection, and share the pages with it")
	}
	return client(public, token, dir, log), nil
}

func client(address, token, dir string, log io.Writer) *Client {
	h := http.Header{"Authorization": {"Bearer " + token}, "Notion-Version": {version}}
	return &Client{&remote.Client{Name: "Notion", URL: address, Header: h}, dir, log}
}

type parent struct {
	Type   string `json:"type"`
	Page   string `json:"page_id"`
	Source string `json:"data_source_id"`
}

type words []struct {
	Text string `json:"plain_text"`
}

func (w words) String() string {
	s := ""
	for _, x := range w {
		s += x.Text
	}
	return s
}

// object is a page, or a data source, which is a table of pages.
type object struct {
	Object   string                     `json:"object"`
	ID       string                     `json:"id"`
	URL      string                     `json:"url"`
	Edited   time.Time                  `json:"last_edited_time"`
	Created  time.Time                  `json:"created_time"`
	Trash    bool                       `json:"in_trash"`
	Archived bool                       `json:"is_archived"`
	Parent   parent                     `json:"parent"`
	Title    words                      `json:"title"` // of a data source
	Fields   map[string]json.RawMessage `json:"properties"`
}

type page struct {
	Title, URL string
	Parent     parent
	Edited     time.Time
	Read       time.Time // by the clock of Notion
	Fields     []field
	Text       string // Markdown of Notion
	Said       []said
}

type said struct {
	By      string
	Created time.Time
	Text    string
}

type state struct {
	Pages   map[string]page
	Sources map[string]string // the titles
}

var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Sync gets the pages that changed since the last time, or all of them if full.
// It returns the folder with the text files, and what they are. The name is one
// that the user chose for what the connection sees.
func (c *Client) Sync(ctx context.Context, as string, full bool) (root string, threads []index.Thread, err error) {
	if !name.MatchString(as) {
		return "", nil, fmt.Errorf("%q cannot be a name; take letters, digits, dots and dashes", as)
	}
	dir := filepath.Join(c.dir, "notion", as)
	var st state
	if full || !remote.Load(dir, &st) || st.Pages == nil {
		st = state{Pages: map[string]page{}}
	}
	pages, err := c.list(ctx, &st)
	if err != nil {
		if remote.Is(err, http.StatusUnauthorized) {
			err = fmt.Errorf("%w; is NOTION_TOKEN right?", err)
		}
		return "", nil, err
	}
	if len(pages) == 0 {
		return "", nil, errors.New("there are no pages; share some with the connection that NOTION_TOKEN belongs to")
	}
	err = c.read(ctx, &st, pages)
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, st); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, err
	}
	threads, texts := st.texts()
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

type found struct {
	object
	fields []field
}

// list finds all pages. The search of Notion can miss some, so the tables are
// read too, and pages that were there the last time are asked for by number.
func (c *Client) list(ctx context.Context, st *state) (map[string]found, error) {
	pages := map[string]found{}
	sources := map[string]object{}
	keep := func(o object) {
		switch {
		case o.Trash || o.Archived:
		case o.Object == "page":
			pages[o.ID] = found{object: o}
		case o.Object == "data_source":
			sources[o.ID] = o
		}
	}
	_, err := c.all(ctx, "/v1/search", nil, keep)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	err = remote.Each(ctx, atOnce, slices.Collect(maps.Values(sources)), func(ctx context.Context, s object) error {
		rows, err := c.rows(ctx, s)
		if remote.Is(err, http.StatusNotFound) {
			return nil // it is gone since the search
		}
		if err != nil {
			return fmt.Errorf("table %q: %w", s.Title, err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, r := range rows {
			if r.Object == "page" && !r.Trash && !r.Archived {
				pages[r.ID] = found{r, values(s.Fields, r.Fields)}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	st.Sources = map[string]string{}
	for id, s := range sources {
		st.Sources[id] = s.Title.String()
	}

	var missing []string
	for id := range st.Pages {
		if _, ok := pages[id]; !ok {
			missing = append(missing, id)
		}
	}
	err = remote.Each(ctx, atOnce, missing, func(ctx context.Context, id string) error {
		var o object
		_, err := c.api.Get(ctx, "/v1/pages/"+url.PathEscape(id), &o)
		if remote.Is(err, http.StatusNotFound) {
			return nil // it was deleted, or is not shared any more
		}
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		if !o.Trash && !o.Archived {
			pages[id] = found{o, st.Pages[id].Fields}
		}
		return nil
	})
	return pages, err
}

// all reads a list to its end. It says whether that was all there is.
func (c *Client) all(ctx context.Context, address string, question map[string]any, keep func(object)) (whole bool, err error) {
	q := map[string]any{"page_size": 100}
	maps.Copy(q, question)
	whole = true
	for {
		var a struct {
			Results []object `json:"results"`
			More    bool     `json:"has_more"`
			Next    string   `json:"next_cursor"`
			Status  struct {
				Type string `json:"type"`
			} `json:"request_status"`
		}
		if err := c.api.Ask(ctx, address, q, &a); err != nil {
			return false, err
		}
		for _, o := range a.Results {
			keep(o)
		}
		whole = whole && a.Status.Type != "incomplete"
		if !a.More || a.Next == "" {
			return whole, nil
		}
		q["start_cursor"] = a.Next
	}
}

// rows gets the pages of a table with their simple fields. One question has at
// most 10,000 answers, so the next one begins where the last one stopped.
func (c *Client) rows(ctx context.Context, s object) (map[string]object, error) {
	q := url.Values{"filter_properties": simple(s.Fields)}
	rows := map[string]object{}
	ask := map[string]any{"sorts": []any{map[string]string{"timestamp": "created_time", "direction": "ascending"}}}
	for {
		before := len(rows)
		var last time.Time
		whole, err := c.all(ctx, "/v1/data_sources/"+url.PathEscape(s.ID)+"/query?"+q.Encode(), ask, func(o object) {
			rows[o.ID] = o
			if o.Created.After(last) {
				last = o.Created
			}
		})
		if err != nil || whole {
			return rows, err
		}
		if len(rows) == before {
			fmt.Fprintf(c.log, "not all rows of the table %q could be read\n", s.Title)
			return rows, nil
		}
		ask["filter"] = map[string]any{"timestamp": "created_time", "created_time": map[string]string{"on_or_after": last.Format(time.RFC3339)}}
	}
}

// settled is the time after which a change of a page has a later time for sure.
// Notion gives the time in minutes only.
const settled = 2 * time.Minute

func (c *Client) read(ctx context.Context, st *state, pages map[string]found) error {
	var ask []string
	for id, p := range pages {
		old, ok := st.Pages[id]
		if !ok || !old.Edited.Equal(p.Edited) || old.Read.Sub(old.Edited) < settled {
			ask = append(ask, id)
			continue
		}
		// A table can have got a new name for a field without a change of the page.
		old.URL, old.Parent, old.Fields = p.URL, p.Parent, p.fields
		st.Pages[id] = old
	}
	maps.DeleteFunc(st.Pages, func(id string, _ page) bool { _, ok := pages[id]; return !ok })
	slices.Sort(ask)
	if len(ask) > 100 {
		fmt.Fprintf(c.log, "reading %d pages; Notion allows only a few requests in a second, so this takes minutes\n", len(ask))
	}
	var mu sync.Mutex
	silent := false
	err := remote.Each(ctx, atOnce, ask, func(ctx context.Context, id string) error {
		f := pages[id]
		text, now, err := c.text(ctx, id)
		if remote.Is(err, http.StatusNotFound) {
			mu.Lock()
			defer mu.Unlock()
			delete(st.Pages, id)
			return nil
		}
		if err != nil {
			return fmt.Errorf("page %s: %w", f.URL, err)
		}
		mu.Lock()
		skip := silent
		mu.Unlock()
		var talk []said
		if !skip {
			talk, err = c.comments(ctx, id)
			if remote.Is(err, http.StatusForbidden) {
				mu.Lock()
				silent = true
				mu.Unlock()
			} else if err != nil && !remote.Is(err, http.StatusNotFound) {
				return fmt.Errorf("comments of %s: %w", f.URL, err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		st.Pages[id] = page{heading(f.Fields), f.URL, f.Parent, f.Edited, now, f.fields, text, talk}
		return nil
	})
	if silent {
		fmt.Fprintln(c.log, "the connection may not read comments; allow it in its settings on Notion, and index with -full")
	}
	return err
}

// mostParts is how many further pieces of a very long page are read.
const mostParts = 200

// text gets the content of a page, and the time at Notion.
func (c *Client) text(ctx context.Context, id string) (text string, now time.Time, err error) {
	ids, seen := []string{id}, map[string]bool{id: true}
	for i := 0; i < len(ids) && i <= mostParts; i++ {
		var a struct {
			Markdown  string   `json:"markdown"`
			Truncated bool     `json:"truncated"`
			Unknown   []string `json:"unknown_block_ids"`
		}
		h, err := c.api.Get(ctx, "/v1/pages/"+url.PathEscape(ids[i])+"/markdown", &a)
		if i > 0 && (remote.Is(err, http.StatusNotFound) || remote.Is(err, http.StatusBadRequest)) {
			continue // this part is not shared with us
		}
		if err != nil {
			return "", now, err
		}
		if i == 0 {
			if now, err = http.ParseTime(h.Get("Date")); err != nil {
				now = time.Time{} // then it is read again the next time
			}
		}
		text += a.Markdown + "\n\n"
		if a.Truncated {
			for _, u := range a.Unknown {
				if !seen[u] {
					seen[u] = true
					ids = append(ids, u)
				}
			}
		}
	}
	return text, now, nil
}

func (c *Client) comments(ctx context.Context, id string) (all []said, err error) {
	q := url.Values{"block_id": {id}, "page_size": {"100"}}
	for {
		var a struct {
			Results []struct {
				Created time.Time `json:"created_time"`
				Text    words     `json:"rich_text"`
				By      struct {
					Name string `json:"resolved_name"`
				} `json:"display_name"`
			} `json:"results"`
			More bool   `json:"has_more"`
			Next string `json:"next_cursor"`
		}
		if _, err := c.api.Get(ctx, "/v1/comments?"+q.Encode(), &a); err != nil {
			return nil, err
		}
		for _, r := range a.Results {
			all = append(all, said{r.By.Name, r.Created, r.Text.String()})
		}
		if !a.More || a.Next == "" {
			return all, nil
		}
		q.Set("start_cursor", a.Next)
	}
}
