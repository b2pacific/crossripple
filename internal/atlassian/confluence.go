package atlassian

import (
	"context"
	"fmt"
	"html"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

type page struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	ParentID string `json:"parentId"`
	Version  struct {
		Number  int       `json:"number"`
		Created time.Time `json:"createdAt"`
		Author  string    `json:"authorId"`
	} `json:"version"`
	Links struct {
		Web string `json:"webui"`
	} `json:"_links"`
	Body struct {
		Storage struct {
			Value string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
	Post bool // in the blog
}

type remark struct {
	Version int
	Page    string
	Said    said
}

// wiki is what is known of a space.
type wiki struct {
	Pages   map[string]page
	Remarks map[string]remark
	People  map[string]string // "" if they have no name for us
}

var space = regexp.MustCompile(`^~?[A-Za-z0-9_-]+$`)

// Confluence is like Jira for the pages and the blog of a space.
func (c *Client) Confluence(ctx context.Context, name string, full bool) (root string, threads []index.Thread, err error) {
	if !space.MatchString(name) {
		return "", nil, fmt.Errorf("%q is not the key of a space, such as ENG", name)
	}
	what := "space " + name
	var spaces struct {
		Results []struct {
			ID   string `json:"id"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"results"`
	}
	if _, err := c.wiki.Get(ctx, "/wiki/api/v2/spaces"+query("keys", name), &spaces); err != nil {
		return "", nil, c.explain(what, err)
	}
	if len(spaces.Results) == 0 {
		return "", nil, c.none(what)
	}
	s := spaces.Results[0]
	if !space.MatchString(s.ID) {
		return "", nil, fmt.Errorf("%s has the strange number %q", what, s.ID)
	}
	dir := c.folder("confluence", name)
	var w wiki
	if full || !remote.Load(dir, &w) || w.Pages == nil || w.Remarks == nil || w.People == nil {
		w = wiki{map[string]page{}, map[string]remark{}, map[string]string{}}
	}
	err = c.update(ctx, &w, s.ID, s.Key)
	if len(w.Pages) == 0 && err == nil {
		return "", nil, c.none(what)
	}
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, w); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, c.explain(what, err)
	}
	threads, texts := c.pages(&w, s.Name)
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

func (c *Client) update(ctx context.Context, w *wiki, id, key string) error {
	var pages, posts []page
	var remarks map[string]bool
	var recent map[string]int
	var mu sync.Mutex
	err := remote.Each(ctx, atOnce, []func(context.Context) error{
		func(ctx context.Context) (err error) { pages, err = c.list(ctx, id, "pages"); return err },
		func(ctx context.Context) (err error) { posts, err = c.list(ctx, id, "blogposts"); return err },
		func(ctx context.Context) (err error) { remarks, err = c.remarks(ctx, key); return err },
		func(ctx context.Context) (err error) { recent, err = c.recent(ctx, key, w.Remarks); return err },
	}, func(ctx context.Context, do func(context.Context) error) error { return do(ctx) })
	if err != nil {
		return err
	}

	now := map[string]page{}
	ask := map[string][]string{}
	for kind, all := range map[string][]page{"pages": pages, "blogposts": posts} {
		for _, p := range all {
			p.Post = kind == "blogposts"
			old, ok := w.Pages[p.ID]
			if !ok || old.Version.Number != p.Version.Number {
				ask[kind] = append(ask[kind], p.ID)
			}
			now[p.ID] = p
		}
	}
	for id, p := range w.Pages {
		if n, ok := now[id]; !ok {
			delete(w.Pages, id)
		} else { // it can have moved without a new version
			p.ParentID, p.Title, p.Links = n.ParentID, n.Title, n.Links
			w.Pages[id] = p
		}
	}
	for kind, ids := range ask {
		err := remote.Each(ctx, atOnce, parts(ids, 50), func(ctx context.Context, ids []string) error {
			var a struct {
				Results []page `json:"results"`
			}
			if _, err := c.wiki.Get(ctx, "/wiki/api/v2/"+kind+query("id", strings.Join(ids, ","), "body-format", "storage", "limit", "250"), &a); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			for _, p := range a.Results {
				p.Post = kind == "blogposts"
				w.Pages[p.ID] = p
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	var ids []string
	for id := range remarks {
		old, ok := w.Remarks[id]
		if version, changed := recent[id]; !ok || changed && old.Version != version {
			ids = append(ids, id)
		}
	}
	maps.DeleteFunc(w.Remarks, func(id string, _ remark) bool { _, ok := remarks[id]; return !ok })
	err = remote.Each(ctx, atOnce, parts(ids, 50), func(ctx context.Context, ids []string) error {
		var got []found
		err := c.find(ctx, "type = comment AND id IN ("+strings.Join(ids, ",")+")", "body.storage,history,version,container", 50, func(part []found) bool {
			got = append(got, part...)
			return true
		})
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		for _, r := range got {
			w.Remarks[r.ID] = remark{r.Version.Number, r.Container.ID, said{r.ID, r.History.By.Name, r.History.Created, r.Body.Storage.Value}}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.people(ctx, w)
}

// list gets the pages of a space without their text.
func (c *Client) list(ctx context.Context, space, kind string) (all []page, err error) {
	next := "/wiki/api/v2/spaces/" + space + "/" + kind + query("status", "current", "limit", "250")
	for next != "" {
		var a struct {
			Results []page `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if _, err := c.wiki.Get(ctx, next, &a); err != nil {
			return nil, err
		}
		all, next = append(all, a.Results...), a.Links.Next
	}
	return all, nil
}

type found struct {
	ID        string `json:"id"`
	Container struct {
		ID string `json:"id"`
	} `json:"container"`
	Version struct {
		Number int `json:"number"`
	} `json:"version"`
	History struct {
		By      person    `json:"createdBy"`
		Created time.Time `json:"createdDate"`
	} `json:"history"`
	Body struct {
		Storage struct {
			Value string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
}

// remarks lists the comments in a space. With their versions it would take three
// times as long.
func (c *Client) remarks(ctx context.Context, space string) (map[string]bool, error) {
	all := map[string]bool{}
	err := c.find(ctx, fmt.Sprintf("type = comment AND space = %q", space), "", 250, func(part []found) bool {
		for _, r := range part {
			all[r.ID] = true
		}
		return true
	})
	return all, err
}

// recent tells the versions of the comments that changed last. It ends where
// nothing is new.
func (c *Client) recent(ctx context.Context, space string, known map[string]remark) (map[string]int, error) {
	out := map[string]int{}
	if len(known) == 0 {
		return out, nil // all of them are read
	}
	err := c.find(ctx, fmt.Sprintf("type = comment AND space = %q ORDER BY lastmodified DESC", space), "version", 50, func(part []found) (more bool) {
		for _, r := range part {
			out[r.ID] = r.Version.Number
			if old, ok := known[r.ID]; !ok || old.Version != r.Version.Number {
				more = true
			}
		}
		return more
	})
	return out, err
}

// find gives the answers to a question part by part, until more says no.
func (c *Client) find(ctx context.Context, cql, expand string, limit int, more func([]found) bool) error {
	next := "/rest/api/content/search" + query("cql", cql, "expand", expand, "limit", fmt.Sprint(limit))
	for next != "" {
		var a struct {
			Results []found `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if _, err := c.wiki.Get(ctx, "/wiki"+next, &a); err != nil {
			return err
		}
		if next = a.Links.Next; !more(a.Results) {
			return nil
		}
	}
	return nil
}

var mentioned = regexp.MustCompile(`<ri:user[^>]*ri:account-id="([^"]+)"[^>]*>`)

// people finds the names of those who wrote pages or are named there, as a page
// only has numbers for them.
func (c *Client) people(ctx context.Context, w *wiki) error {
	ask := map[string]bool{}
	need := func(id string) {
		if _, ok := w.People[id]; !ok && id != "" {
			ask[id] = true
		}
	}
	in := func(text string) {
		for _, m := range mentioned.FindAllStringSubmatch(text, -1) {
			need(m[1])
		}
	}
	for _, p := range w.Pages {
		need(p.Version.Author)
		in(p.Body.Storage.Value)
	}
	for _, r := range w.Remarks {
		in(r.Said.HTML)
	}
	for _, ids := range parts(slices.Sorted(maps.Keys(ask)), 100) {
		var a struct {
			Results []struct {
				ID     string `json:"accountId"`
				Name   string `json:"displayName"`
				Public string `json:"publicName"`
			} `json:"results"`
		}
		err := c.wiki.Ask(ctx, "/wiki/api/v2/users-bulk", map[string]any{"accountIds": ids}, &a)
		if remote.Is(err, http.StatusNotFound) || remote.Is(err, http.StatusForbidden) || remote.Is(err, http.StatusUnauthorized) {
			return nil // this account may read pages, but not who people are
		}
		if err != nil {
			return err
		}
		for _, id := range ids {
			w.People[id] = ""
		}
		for _, p := range a.Results {
			if w.People[p.ID] = p.Name; p.Name == "" {
				w.People[p.ID] = p.Public
			}
		}
	}
	return nil
}

func (c *Client) pages(w *wiki, space string) (threads []index.Thread, texts map[string]string) {
	remarks := map[string][]said{}
	for _, r := range w.Remarks {
		remarks[r.Page] = append(remarks[r.Page], r.Said)
	}
	read := func(s string) string { return plain(storage(s, w.People)) }
	named := map[string]string{} // the pages by their title, which is there once in a space
	for id, p := range w.Pages {
		if !p.Post {
			named[p.Title] = id
		}
	}
	texts = map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(w.Pages)) {
		p := w.Pages[id]
		in := []string{}
		seen := map[string]bool{id: true}
		for up, ok := w.Pages[p.ParentID]; ok && !seen[up.ID]; up, ok = w.Pages[up.ParentID] {
			seen[up.ID] = true
			in = append(in, remote.Line(up.Title))
		}
		if len(in) == 0 || in[len(in)-1] != space { // the first page often has its name
			in = append(in, space)
		}
		slices.Reverse(in)
		kind, folder := "Page", "pages"
		if p.Post {
			kind, folder = "Blog post", "blog"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n%s/wiki%s\n%s in %s. Changed by %s, %s.\n", remote.Line(p.Title), c.wiki.URL, p.Links.Web, kind, strings.Join(in, " / "), someone(w.People[p.Version.Author]), remote.Day(p.Version.Created))
		if text := read(p.Body.Storage.Value); text != "" {
			b.WriteString("\n" + text + "\n")
		}
		talk(&b, remarks[id], read)
		hidden := links(p.Body.Storage.Value, remarks[id])
		for _, s := range append([]said{{HTML: p.Body.Storage.Value}}, remarks[id]...) {
			for _, m := range within.FindAllString(s.HTML, -1) {
				if to := titleOf.FindStringSubmatch(m); to != nil && !strings.Contains(m, "ri:space-key=") && named[html.UnescapeString(to[1])] != "" {
					hidden += "\n/wiki/pages/viewpage.action?pageId=" + named[html.UnescapeString(to[1])]
				}
			}
			for _, m := range issueOf.FindAllStringSubmatch(s.HTML, -1) {
				hidden += "\n" + m[1]
			}
		}
		t := index.Thread{Path: folder + "/" + id + ".md", Page: true, Key: "confluence:" + id, Title: remote.Line(p.Title), Hidden: hidden}
		threads = append(threads, t)
		texts[t.Path] = b.String()
	}
	return threads, texts
}

var (
	// A link to a page has its title, and the space only if it is another one.
	within  = regexp.MustCompile(`<ri:page\b[^>]*>`)
	titleOf = regexp.MustCompile(`\bri:content-title="([^"]*)"`)
	// An issue of Jira that a page shows.
	issueOf = regexp.MustCompile(`<ac:parameter ac:name="key">\s*([A-Z][A-Z0-9_]+-[0-9]+)\s*</ac:parameter>`)
)

var (
	cdata = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	// Settings of macros, hints of a template, and what is there a second time.
	noise  = regexp.MustCompile(`(?s)<ac:(?:parameter|placeholder|task-id|adf-attribute|adf-fallback)\b[^>]*/>|<ac:parameter\b.*?</ac:parameter>|<ac:placeholder\b.*?</ac:placeholder>|<ac:task-id\b.*?</ac:task-id>|<ac:adf-attribute\b.*?</ac:adf-attribute>|<ac:adf-fallback\b.*?</ac:adf-fallback>`)
	titled = regexp.MustCompile(`(?s)<ac:parameter ac:name="title">(.*?)</ac:parameter>`)
	// A link without a text of its own shows the title of the page.
	bare = regexp.MustCompile(`<ac:link\b[^>]*>\s*<ri:(?:page|blog-post)\b[^>]*ri:content-title="([^"]*)"[^>]*/>\s*</ac:link>`)
	tags = strings.NewReplacer(
		"<ac:plain-text-body>", "<pre>", "</ac:plain-text-body>", "</pre>",
		"<ac:task>", "<li>", "</ac:task>", "</li>",
		"<ac:task-status>incomplete</ac:task-status>", "[ ] ", "<ac:task-status>complete</ac:task-status>", "[x] ",
		"<ac:rich-text-body>", "<div>", "</ac:rich-text-body>", "</div>",
		"<ac:layout-cell>", "<div>", "</ac:layout-cell>", "</div>",
	)
)

// storage makes HTML of the format in which Confluence keeps pages.
func storage(s string, people map[string]string) string {
	s = cdata.ReplaceAllStringFunc(s, func(m string) string { return html.EscapeString(cdata.FindStringSubmatch(m)[1]) })
	s = titled.ReplaceAllString(s, " $1 ")
	s = noise.ReplaceAllString(s, "")
	s = bare.ReplaceAllString(s, "$1")
	s = mentioned.ReplaceAllStringFunc(s, func(m string) string {
		return html.EscapeString("@" + someone(people[mentioned.FindStringSubmatch(m)[1]]))
	})
	return tags.Replace(s)
}
