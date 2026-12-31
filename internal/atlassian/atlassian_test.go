package atlassian

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/index"
)

func site(t *testing.T, h http.HandlerFunc) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "ann@acme.example" || p != "secret" {
			t.Error("no token")
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := client(srv.URL+"/wiki", "ann@acme.example", "secret", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func paths(threads []index.Thread) string {
	var s []string
	for _, t := range threads {
		s = append(s, t.Path)
	}
	return strings.Join(s, " ")
}

func read(t *testing.T, root, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, p))
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func TestJira(t *testing.T) {
	const day = `T10:00:00.000+0000`
	updated := map[string]string{"1": "a", "2": "a", "3": "a"}
	issues := map[string]string{
		"1": `{"id":"1","key":"PAY-1","fields":{"updated":"a","summary":"Refunds  epic","issuetype":{"name":"Epic"},"status":{"name":"Open"},"created":"2026-01-01` + day + `","priority":null,"security":null}}`,
		"2": `{"id":"2","key":"PAY-2","fields":{"updated":"a","summary":"Retry","issuetype":{"name":"Bug"},"status":{"name":"Done"},"resolution":{"name":"Fixed"},"resolutiondate":"2026-01-05` + day + `","created":"2026-01-02` + day + `",
			"reporter":{"displayName":"Ann"},"assignee":{"displayName":"Bob"},"labels":["money"],"components":[{"name":"api"}],"parent":{"key":"PAY-1"},"issuelinks":[{"type":{"inward":"is blocked by","outward":"blocks"},"outwardIssue":{"key":"HR-9","fields":{"summary":"a secret"}}}],
			"comment":{"total":4,"comments":[{"id":"9","author":{"displayName":"Bob"},"created":"2026-01-04` + day + `"},{"id":"8","author":{"displayName":"Ann"},"created":"2026-01-03` + day + `"},
				{"id":"7","author":{"displayName":"Ann"},"visibility":{"type":"role"},"created":"2026-01-03` + day + `"},{"id":"6","author":{"displayName":"Robot","accountType":"app"},"created":"2026-01-03` + day + `"}]}},
			"renderedFields":{"description":"<h2>Steps</h2><p>Call <tt>POST /refunds</tt></p>","comment":{"comments":[{"id":"9","body":"<p>Second</p>"},{"id":"8","body":"<p>First</p>"},{"id":"7","body":"for few"},{"id":"6","body":"a report"}]}}}`,
		"3": `{"id":"3","key":"PAY-3","fields":{"updated":"a","summary":"Fraud","security":{"name":"few"}}}`,
	}
	var asked []string
	fail := false
	c := site(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/3/search/jql":
			if q := r.URL.Query(); q.Get("nextPageToken") == "" {
				if q.Get("jql") != `project = "PAY" ORDER BY created ASC` {
					t.Error(q)
				}
				fmt.Fprint(w, `{"issues":[],"nextPageToken":"x"}`)
				return
			}
			var list []string
			for id, u := range updated {
				list = append(list, fmt.Sprintf(`{"id":%q,"fields":{"updated":%q}}`, id, u))
			}
			fmt.Fprint(w, `{"issues":[`+strings.Join(list, ",")+`]}`)
		case "/rest/api/3/issue/bulkfetch":
			if fail {
				w.WriteHeader(403)
				return
			}
			var q struct {
				IDs []string `json:"issueIdsOrKeys"`
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
			}
			asked = q.IDs
			var list []string
			for _, id := range q.IDs {
				list = append(list, issues[id])
			}
			fmt.Fprint(w, `{"issues":[`+strings.Join(list, ",")+`]}`)
		case "/rest/api/3/issue/1/comment":
			n := r.URL.Query().Get("startAt")
			fmt.Fprintf(w, `{"total":2,"comments":[{"id":"c%s","created":"2026-02-01`+day+`","renderedBody":"<p>Long %s</p>"}]}`, n, n)
		default:
			t.Error(r.URL)
		}
	})
	sync := func(full bool, want, wantAsked string) string {
		t.Helper()
		asked = nil
		root, threads, err := c.Jira(t.Context(), "pay", full)
		if err != nil {
			t.Fatal(err)
		}
		if got := paths(threads); got != want || strings.Join(asked, " ") != wantAsked {
			t.Errorf("%s, asked for %s", got, asked)
		}
		return root
	}
	root := sync(false, "issues/PAY-1.md issues/PAY-2.md", "1 2 3")
	want := "# Retry (PAY-2)\n\n" + c.jira.URL + "/browse/PAY-2\nBug by Ann, 2026-01-02. Done, Fixed 2026-01-05. Assigned to: Bob. Labels: money. Components: api. Part of: PAY-1 Refunds epic. Blocks: HR-9.\n\n" +
		"#### Steps\n\nCall POST /refunds\n\n## Ann, 2026-01-03\n\nFirst\n\n## Bob, 2026-01-04\n\nSecond\n"
	if got := read(t, root, "issues/PAY-2.md"); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	if b := read(t, filepath.Dir(root), "state.json"); strings.Contains(b, "Fraud") || strings.Contains(b, "for few") || strings.Contains(b, "a secret") {
		t.Error("a secret was kept")
	}
	sync(false, "issues/PAY-1.md issues/PAY-2.md", "")

	// One has more comments than the answer shows, and one was deleted.
	updated["1"] = "b"
	delete(updated, "2")
	issues["1"] = strings.Replace(strings.Replace(issues["1"], `"updated":"a"`, `"updated":"b"`, 1), `"security":null`, `"comment":{"total":2,"comments":[{"id":"c0"}]}`, 1)
	sync(false, "issues/PAY-1.md", "1")
	if got := read(t, root, "issues/PAY-1.md"); !strings.Contains(got, "Long 0") || !strings.Contains(got, "Long 1") {
		t.Error(got)
	}
	if _, err := os.Stat(filepath.Join(root, "issues/PAY-2.md")); !os.IsNotExist(err) {
		t.Error("the old file is there")
	}
	sync(true, "issues/PAY-1.md", "1 3")

	// An error or an empty list changes nothing.
	updated["1"], fail = "c", true
	if _, _, err := c.Jira(t.Context(), "PAY", false); err == nil || !strings.Contains(err.Error(), "403") {
		t.Error(err)
	}
	clear(updated)
	if _, _, err := c.Jira(t.Context(), "PAY", false); err == nil || !strings.Contains(err.Error(), "was not found, is empty") {
		t.Error(err)
	}
	if read(t, root, "issues/PAY-1.md") == "" {
		t.Error("the file is gone")
	}
	if _, _, err := c.Jira(t.Context(), `A" OR 1`, false); err == nil {
		t.Error("this is no key")
	}
}

func TestConfluence(t *testing.T) {
	pages := map[string]string{
		"10": `"title":"Home","version":{"number":1,"createdAt":"2026-01-01T00:00:00Z","authorId":"a"}`,
		"11": `"title":"Refunds","parentId":"10","version":{"number":2,"createdAt":"2026-01-02T00:00:00Z","authorId":"a"},"_links":{"webui":"/spaces/ENG/pages/11"}`,
	}
	bodies := map[string]string{"10": `<p>Hello <ac:link><ri:page ri:content-title="Refunds" /></ac:link> <a href="https://github.com/a/b/pull/1?x=1&amp;y=2">x</a><ac:parameter ac:name="key">PAY-2</ac:parameter></p>`, "11": `<h1>Rules</h1><p>Ask <ac:link><ri:user ri:account-id="b" /></ac:link></p>`}
	comments := map[string]int{"20": 1}
	var asked []string
	c := site(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		list := func(ids []string, body bool) {
			var out []string
			for _, id := range ids {
				x := pages[id]
				if body {
					b, _ := json.Marshal(bodies[id])
					x += `,"body":{"storage":{"value":` + string(b) + `}}`
				}
				out = append(out, `{"id":"`+id+`",`+x+`}`)
			}
			next := ""
			if !body && q.Get("cursor") == "" {
				next = r.URL.Path + "?cursor=2"
				out = nil
			}
			fmt.Fprintf(w, `{"results":[%s],"_links":{"next":%q}}`, strings.Join(out, ","), next)
		}
		switch r.URL.Path {
		case "/wiki/api/v2/spaces":
			if q.Get("keys") == "ENG" {
				fmt.Fprint(w, `{"results":[{"id":"5","key":"ENG","name":"Engineering"}]}`)
			} else {
				fmt.Fprint(w, `{"results":[]}`)
			}
		case "/wiki/api/v2/spaces/5/pages":
			var ids []string
			for id := range pages {
				ids = append(ids, id)
			}
			list(ids, false)
		case "/wiki/api/v2/spaces/5/blogposts":
			fmt.Fprint(w, `{"results":[]}`)
		case "/wiki/api/v2/pages":
			ids := strings.Split(q.Get("id"), ",")
			asked = append(asked, ids...)
			list(ids, true)
		case "/wiki/rest/api/content/search":
			var out []string
			for id, n := range comments {
				out = append(out, fmt.Sprintf(`{"id":%q,"version":{"number":%d},"container":{"id":"11"},"history":{"createdBy":{"displayName":"Bob"},"createdDate":"2026-01-03T00:00:00Z"},"body":{"storage":{"value":"<p>Why %d?</p>"}}}`, id, n, n))
			}
			if strings.Contains(q.Get("cql"), "id IN") {
				asked = append(asked, "comments")
			}
			fmt.Fprintf(w, `{"results":[%s]}`, strings.Join(out, ","))
		case "/wiki/api/v2/users-bulk":
			b, _ := io.ReadAll(r.Body)
			asked = append(asked, string(b))
			fmt.Fprint(w, `{"results":[{"accountId":"a","displayName":"Ann"},{"accountId":"b","displayName":"","publicName":"Bob"}]}`)
		default:
			t.Error(r.URL)
		}
	})
	sync := func(want, wantAsked string) string {
		t.Helper()
		asked = nil
		root, threads, err := c.Confluence(t.Context(), "ENG", false)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(asked)
		if got := paths(threads); got != want || strings.Join(asked, " ") != wantAsked {
			t.Errorf("%s, asked for %s", got, asked)
		}
		for _, th := range threads {
			if !th.Page {
				t.Error("this is a page")
			}
			if th.Key == "confluence:10" && th.Hidden != "https://github.com/a/b/pull/1?x=1&y=2\n/wiki/pages/viewpage.action?pageId=11\nPAY-2" {
				t.Errorf("%+v", th)
			}
		}
		return root
	}
	root := sync("pages/10.md pages/11.md", `10 11 comments {"accountIds":["a","b"]}`)
	want := "# Refunds\n\n" + c.wiki.URL + "/wiki/spaces/ENG/pages/11\nPage in Engineering / Home. Changed by Ann, 2026-01-02.\n\n### Rules\n\nAsk @Bob\n\n## Bob, 2026-01-03\n\nWhy 1?\n"
	if got := read(t, root, "pages/11.md"); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	sync("pages/10.md pages/11.md", "")

	// Only what has a new version is read.
	delete(pages, "10")
	pages["11"] = strings.Replace(pages["11"], `"number":2`, `"number":3`, 1)
	bodies["11"], comments["20"] = "<p>New</p>", 2
	sync("pages/11.md", "11 comments")
	if got := read(t, root, "pages/11.md"); !strings.Contains(got, "New") || !strings.Contains(got, "Why 2?") || !strings.Contains(got, "Page in Engineering. ") {
		t.Error(got)
	}
	clear(comments)
	sync("pages/11.md", "")
	if got := read(t, root, "pages/11.md"); strings.Contains(got, "Why") {
		t.Error("the comment is there")
	}
	for _, name := range []string{"NOPE", "../x", `a"b`} {
		if _, _, err := c.Confluence(t.Context(), name, false); err == nil {
			t.Error(name)
		}
	}
}

func TestStorage(t *testing.T) {
	for in, want := range map[string]string{
		`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">sh</ac:parameter><ac:parameter ac:name="title">Start</ac:parameter><ac:plain-text-body><![CDATA[# run <it>
a && b]]></ac:plain-text-body></ac:structured-macro><p>after</p>`: "Start\n```\n# run <it>\na && b\n```\n\nafter",
		`<p>See <ac:link><ri:page ri:content-title="A &amp; B" ri:version-at-save="1" /></ac:link> and <ac:link><ri:page ri:content-title="X" /><ac:link-body>this</ac:link-body></ac:link>.</p>`:                                                                                    "See A & B and this.",
		`<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>Ask</ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Do</ac:task-body></ac:task></ac:task-list>`: "- [x] Ask\n- [ ] Do",
		`<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">ACCEPTED</ac:parameter><ac:parameter ac:name="colour">Green</ac:parameter></ac:structured-macro> since May<ac:placeholder>hint</ac:placeholder></p>`:                                                 "ACCEPTED  since May",
		`<ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">note</ac:adf-attribute><ac:adf-content><p>Once</p></ac:adf-content></ac:adf-node><ac:adf-fallback><p>Once</p></ac:adf-fallback></ac:adf-extension>`:                                          "Once",
	} {
		if got := plain(storage(in, nil)); got != want {
			t.Errorf("%q\nwant\n%q", got, want)
		}
	}
}

func TestClient(t *testing.T) {
	for _, x := range [][3]string{{"", "", ""}, {"http://acme.atlassian.net", "", ""}, {"https://acme.atlassian.net", "a", ""}, {"https://acme.atlassian.net", "", "b"}} {
		if _, err := client(x[0], x[1], x[2], ""); err == nil {
			t.Error(x)
		}
	}
}

func TestUpper(t *testing.T) {
	for in, want := range map[string]string{"": "Linked to", "blocks": "Blocks", "блокирует": "Блокирует", "を妨げる": "を妨げる"} {
		if got := upper(in); got != want {
			t.Errorf("upper(%q) = %q", in, got)
		}
	}
}
