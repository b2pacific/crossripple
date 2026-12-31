package atlassian

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

type named struct {
	Name string `json:"name"`
}

type person struct {
	Name string `json:"displayName"`
	Type string `json:"accountType"`
}

func (p *person) name() string {
	if p == nil {
		return ""
	}
	return p.Name
}

type key struct {
	Key string `json:"key"`
}

// moment is a time as Jira writes it, with +0000 for the zone.
type moment struct{ time.Time }

func (m *moment) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil || s == "" {
		return err
	}
	var err error
	if m.Time, err = time.Parse("2006-01-02T15:04:05.000-0700", s); err != nil {
		m.Time, err = time.Parse(time.RFC3339, s)
	}
	return err
}

type note struct {
	ID         string          `json:"id"`
	Author     *person         `json:"author"`
	Created    moment          `json:"created"`
	Visibility json.RawMessage `json:"visibility"`
	HTML       string          `json:"renderedBody"`
}

type fields struct {
	Summary    string `json:"summary"`
	Updated    string `json:"updated"`
	Created    moment `json:"created"`
	Resolved   moment `json:"resolutiondate"`
	Status     named  `json:"status"`
	Type       named  `json:"issuetype"`
	Priority   named  `json:"priority"`
	Resolution named  `json:"resolution"`

	Labels     []string `json:"labels"`
	Components []named  `json:"components"`
	Versions   []named  `json:"fixVersions"`

	Reporter *person `json:"reporter"`
	Assignee *person `json:"assignee"`
	Parent   *key    `json:"parent"`
	Links    []struct {
		Type struct {
			In  string `json:"inward"`
			Out string `json:"outward"`
		} `json:"type"`
		In  *key `json:"inwardIssue"`
		Out *key `json:"outwardIssue"`
	} `json:"issuelinks"`
	Security json.RawMessage `json:"security,omitempty"`
	Comment  *struct {
		Total    int    `json:"total"`
		Comments []note `json:"comments"`
	} `json:"comment,omitempty"`
}

var wanted = []string{
	"summary", "updated", "created", "resolutiondate", "status", "issuetype", "priority", "resolution", "labels", "components", "fixVersions",
	"reporter", "assignee", "parent", "issuelinks", "security", "comment", "description",
}

type issue struct {
	Key    string
	Fields fields
	HTML   string // the description
	Said   []said
	// Secret says that not everybody who sees the project sees the issue. Then
	// only the key and the time are kept.
	Secret bool
}

var project = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// Jira gets the issues of a project that changed since the last time, or all of
// them if full. It returns the folder with the text files, and what they are.
func (c *Client) Jira(ctx context.Context, name string, full bool) (root string, threads []index.Thread, err error) {
	name = strings.ToUpper(name)
	if !project.MatchString(name) {
		return "", nil, fmt.Errorf("%q is not the key of a project, such as PAY", name)
	}
	dir := c.folder("jira", name)
	known := map[string]issue{}
	if full || !remote.Load(dir, &known) || known == nil {
		known = map[string]issue{}
	}
	what := "project " + name
	now, err := c.issues(ctx, name)
	if err != nil {
		return "", nil, c.explain(what, err)
	}
	if len(now) == 0 {
		return "", nil, c.none(what)
	}
	// Issues that are not in the list were deleted or moved, or are not for us.
	maps.DeleteFunc(known, func(id string, _ issue) bool { return now[id] == "" })
	var ask []string
	for id, updated := range now {
		if i, ok := known[id]; !ok || i.Fields.Updated != updated {
			ask = append(ask, id)
		}
	}
	slices.Sort(ask)
	var mu sync.Mutex
	err = remote.Each(ctx, atOnce, parts(ask, 50), func(ctx context.Context, ids []string) error {
		got, err := c.fetch(ctx, ids)
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			for _, id := range ids {
				delete(known, id) // it can be gone since the list was made
			}
			maps.Copy(known, got)
		}
		return err
	})
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, known); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, c.explain(what, err)
	}
	threads, texts := c.write(known)
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

// issues tells when each issue of a project was changed.
func (c *Client) issues(ctx context.Context, project string) (map[string]string, error) {
	out := map[string]string{}
	for next := ""; ; {
		var a struct {
			Issues []struct {
				ID     string `json:"id"`
				Fields struct {
					Updated string `json:"updated"`
				} `json:"fields"`
			} `json:"issues"`
			Next string `json:"nextPageToken"`
		}
		kv := []string{"jql", fmt.Sprintf("project = %q ORDER BY created ASC", project), "fields", "updated", "maxResults", "1000"}
		if next != "" {
			kv = append(kv, "nextPageToken", next)
		}
		if _, err := c.jira.Get(ctx, "/rest/api/3/search/jql"+query(kv...), &a); err != nil {
			return nil, err
		}
		for _, i := range a.Issues {
			out[i.ID] = i.Fields.Updated
		}
		if a.Next == "" || a.Next == next {
			return out, nil
		}
		next = a.Next
	}
}

func (c *Client) fetch(ctx context.Context, ids []string) (map[string]issue, error) {
	var a struct {
		Issues []struct {
			ID       string `json:"id"`
			Key      string `json:"key"`
			Fields   fields `json:"fields"`
			Rendered struct {
				Description string `json:"description"`
				Comment     struct {
					Comments []struct {
						ID   string `json:"id"`
						Body string `json:"body"`
					} `json:"comments"`
				} `json:"comment"`
			} `json:"renderedFields"`
		} `json:"issues"`
	}
	if err := c.jira.Ask(ctx, "/rest/api/3/issue/bulkfetch", map[string]any{"issueIdsOrKeys": ids, "fields": wanted, "expand": []string{"renderedFields"}}, &a); err != nil {
		return nil, err
	}
	out := map[string]issue{}
	for _, x := range a.Issues {
		i := issue{Key: x.Key, Fields: x.Fields, HTML: x.Rendered.Description}
		if limited(x.Fields.Security) {
			out[x.ID] = issue{Key: x.Key, Fields: fields{Updated: x.Fields.Updated}, Secret: true}
			continue
		}
		if t := x.Fields.Comment; t != nil {
			notes := t.Comments
			if t.Total > len(notes) {
				var err error
				if notes, err = c.notes(ctx, x.ID); err != nil {
					return nil, err
				}
			} else {
				bodies := map[string]string{}
				for _, r := range x.Rendered.Comment.Comments {
					bodies[r.ID] = r.Body
				}
				for j := range notes {
					notes[j].HTML = bodies[notes[j].ID]
				}
			}
			for _, n := range notes {
				if limited(n.Visibility) || n.Author != nil && n.Author.Type == "app" {
					continue
				}
				i.Said = append(i.Said, said{n.ID, n.Author.name(), n.Created.Time, n.HTML})
			}
		}
		i.Fields.Comment, i.Fields.Security = nil, nil
		out[x.ID] = i
	}
	return out, nil
}

// limited says whether something is only for some of the people.
func limited(rule json.RawMessage) bool { return len(rule) > 0 && string(rule) != "null" }

// notes gets the comments of an issue that has many.
func (c *Client) notes(ctx context.Context, id string) (all []note, err error) {
	for {
		var a struct {
			Total    int    `json:"total"`
			Comments []note `json:"comments"`
		}
		if _, err := c.jira.Get(ctx, "/rest/api/3/issue/"+url.PathEscape(id)+"/comment"+query("startAt", fmt.Sprint(len(all)), "maxResults", "100", "orderBy", "created", "expand", "renderedBody"), &a); err != nil {
			return nil, err
		}
		if all = append(all, a.Comments...); len(a.Comments) == 0 || len(all) >= a.Total {
			return all, nil
		}
	}
}

func (c *Client) write(known map[string]issue) (threads []index.Thread, texts map[string]string) {
	titles := map[string]string{}
	for _, i := range known {
		if !i.Secret {
			titles[i.Key] = remote.Line(i.Fields.Summary)
		}
	}
	texts = map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(known)) {
		i := known[id]
		if i.Secret {
			continue
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s (%s)\n\n%s/browse/%s\n%s\n", titles[i.Key], i.Key, c.jira.URL, i.Key, i.about(titles))
		if text := plain(i.HTML); text != "" {
			b.WriteString("\n" + text + "\n")
		}
		talk(&b, i.Said, plain)
		t := index.Thread{Path: "issues/" + i.Key + ".md", Key: i.Key, Title: titles[i.Key], Status: i.Fields.Status.Name, Hidden: links(i.HTML, i.Said)}
		threads = append(threads, t)
		texts[t.Path] = b.String()
	}
	return threads, texts
}

func (i issue) about(titles map[string]string) string {
	f := i.Fields
	s := f.Type.Name
	if s == "" {
		s = "Issue"
	}
	s += " by " + someone(f.Reporter.name()) + ", " + remote.Day(f.Created.Time) + ". " + f.Status.Name
	if f.Resolution.Name != "" {
		s += ", " + f.Resolution.Name
		if !f.Resolved.IsZero() {
			s += " " + remote.Day(f.Resolved.Time)
		}
	}
	s += "."
	add := func(what string, values ...string) {
		if v := strings.Join(slices.DeleteFunc(values, func(v string) bool { return v == "" }), ", "); v != "" {
			s += " " + what + ": " + remote.Line(v) + "."
		}
	}
	names := func(all []named) (out []string) {
		for _, n := range all {
			out = append(out, n.Name)
		}
		return out
	}
	add("Priority", f.Priority.Name)
	add("Assigned to", f.Assignee.name())
	add("Labels", slices.Clone(f.Labels)...)
	add("Components", names(f.Components)...)
	add("Fixed in", names(f.Versions)...)
	if f.Parent != nil {
		add("Part of", strings.TrimSpace(f.Parent.Key+" "+titles[f.Parent.Key]))
	}
	for _, l := range f.Links {
		// Only the key, as the other issue can be one that not everybody sees.
		if l.In != nil {
			add(upper(l.Type.In), l.In.Key)
		}
		if l.Out != nil {
			add(upper(l.Type.Out), l.Out.Key)
		}
	}
	return s
}

func upper(s string) string {
	if s == "" {
		return "Linked to"
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
