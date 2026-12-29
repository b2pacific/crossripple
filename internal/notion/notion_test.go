package notion

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestSync(t *testing.T) {
	object := func(id, title, edited, parent string) string {
		return fmt.Sprintf(`{"object":"page","id":%q,"url":"https://notion.example/%s","created_time":"2026-01-01T00:00:00.000Z","last_edited_time":"2026-01-%sT10:00:00.000Z","parent":%s,"properties":{"Name":{"type":"title","title":[{"plain_text":%q}]}%%s}}`, id, id, edited, parent, title)
	}
	home := fmt.Sprintf(object("home", "Handbook", "02", `{"type":"workspace"}`), "")
	child := fmt.Sprintf(object("child", "Refunds", "03", `{"type":"page_id","page_id":"home"}`), "")
	row := fmt.Sprintf(object("row", "Use queues", "04", `{"type":"data_source_id","data_source_id":"src"}`), `,"Status":{"type":"status","status":{"name":"Accepted"}},"Who":{"type":"people","people":[{"name":"Ann"},{"name":null}]}`)
	source := `{"object":"data_source","id":"src","title":[{"plain_text":"Decisions"}],"properties":{"Name":{"type":"title"},"Status":{"type":"status"},"Who":{"type":"people"},"Sum":{"type":"rollup"}}}`

	search := []string{home, child, source}
	alone := map[string]string{} // pages that only answer to their number
	silent := false
	markdown := map[string]string{"home": "Hello", "child": "# Limits\n<unknown url=\"x\" />", "more": "The rest", "row": "We decided."}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("Notion-Version") != version {
			t.Error(r.Header)
		}
		w.Header().Set("Date", "Tue, 06 Jan 2026 12:00:00 GMT")
		switch p := r.URL.Path; {
		case p == "/v1/search":
			var q struct {
				Next string `json:"start_cursor"`
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
			}
			if q.Next == "" {
				fmt.Fprintf(w, `{"results":[%s],"has_more":true,"next_cursor":"2"}`, search[0])
				return
			}
			fmt.Fprintf(w, `{"results":[%s],"has_more":false,"next_cursor":null}`, strings.Join(search[1:], ","))
		case p == "/v1/data_sources/src/query":
			if got := r.URL.Query()["filter_properties"]; fmt.Sprint(got) != "[Name Status Who]" {
				t.Error(got)
			}
			fmt.Fprintf(w, `{"results":[%s],"has_more":false}`, row)
		case strings.HasSuffix(p, "/markdown"):
			id := strings.Split(p, "/")[3]
			asked = append(asked, id)
			text, ok := markdown[id]
			if !ok {
				w.WriteHeader(404)
				return
			}
			unknown := []string{}
			if id == "child" {
				unknown = []string{"more", "closed"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"markdown": text, "truncated": len(unknown) > 0, "unknown_block_ids": unknown})
		case p == "/v1/comments":
			if silent {
				w.WriteHeader(403)
				return
			}
			if r.URL.Query().Get("block_id") != "child" {
				fmt.Fprint(w, `{"results":[]}`)
				return
			}
			fmt.Fprint(w, `{"results":[{"created_time":"2026-01-05T00:00:00.000Z","rich_text":[{"plain_text":"Why "},{"plain_text":"500?"}],"display_name":{"type":"user","resolved_name":"Bob"}}]}`)
		case strings.HasPrefix(p, "/v1/pages/"):
			if o, ok := alone[strings.TrimPrefix(p, "/v1/pages/")]; ok {
				fmt.Fprint(w, o)
				return
			}
			w.WriteHeader(404)
		default:
			t.Error(p)
		}
	}))
	defer srv.Close()
	var log bytes.Buffer
	c := client(srv.URL, "secret", t.TempDir(), &log)
	sync := func(full bool, want, wantAsked string) string {
		t.Helper()
		asked = nil
		root, threads, err := c.Sync(t.Context(), "team", full)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, th := range threads {
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(th.Path, "pages/"), ".md"))
		}
		slices.Sort(asked)
		if strings.Join(got, " ") != want || strings.Join(asked, " ") != wantAsked {
			t.Errorf("%s, asked for %s", got, asked)
		}
		return root
	}
	read := func(root, id string) string {
		b, err := os.ReadFile(filepath.Join(root, "pages", id+".md"))
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	root := sync(false, "child home row", "child closed home more row")
	if got, want := read(root, "child"), "# Refunds\n\nhttps://notion.example/child\nPage in Handbook. Changed 2026-01-03.\n\n### Limits\n\nThe rest\n\n## Bob, 2026-01-05\n\nWhy 500?\n"; got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	if got, want := read(root, "row"), "# Use queues\n\nhttps://notion.example/row\nPage in Decisions. Changed 2026-01-04.\n- Status: Accepted\n- Who: Ann\n\nWe decided.\n"; got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	sync(false, "child home row", "")

	// The search misses one page that is still there, and another one is gone.
	search = []string{strings.Replace(home, "2026-01-02", "2026-01-06", 1), source}
	alone["child"] = child
	sync(false, "child home row", "home")
	delete(alone, "child")
	sync(false, "home row", "")

	// A page that changed just before it was read can have changed again.
	search[0] = strings.Replace(home, "2026-01-02T10:00", "2026-01-06T11:59", 1)
	sync(false, "home row", "home")
	sync(false, "home row", "home")

	silent = true
	sync(true, "home row", "home row")
	if !strings.Contains(log.String(), "may not read comments") {
		t.Error(log.String())
	}
	if _, _, err := c.Sync(t.Context(), "../x", false); err == nil {
		t.Error("this is no name")
	}
}

func TestRows(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Filter json.RawMessage `json:"filter"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		asked = append(asked, string(q.Filter))
		if len(asked) == 1 {
			fmt.Fprint(w, `{"results":[{"id":"1","created_time":"2026-01-01T00:00:00Z"},{"id":"2","created_time":"2026-01-02T00:00:00Z"}],"request_status":{"type":"incomplete"}}`)
			return
		}
		fmt.Fprint(w, `{"results":[{"id":"2","created_time":"2026-01-02T00:00:00Z"},{"id":"3","created_time":"2026-01-03T00:00:00Z"}]}`)
	}))
	defer srv.Close()
	rows, err := client(srv.URL, "x", "", os.Stderr).rows(t.Context(), object{ID: "src"})
	if err != nil || len(rows) != 3 || len(asked) != 2 || !strings.Contains(asked[1], `"on_or_after":"2026-01-02T00:00:00Z"`) {
		t.Error(err, rows, asked)
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"Ask <mention url=\"user://1\">Ann</mention> by <date start=\"2026-01-02\" end=\"2026-01-05\" />.":     "Ask Ann by 2026-01-02 to 2026-01-05.",
		"![Plan](https://files.example/x?sig=1&exp=2) <span color=\"red\">**now**</span>":                      "Plan **now**",
		"Use `<b>` and List<String>, not \\<page> or &lt;p&gt;.":                                               "Use `<b>` and List<String>, not <page> or <p>.",
		"```html\n<callout>\\<x\n```\nafter":                                                                   "```html\n<callout>\\<x\n```\nafter",
		"````\n```\n<b>\n````\n<b>x</b>":                                                                       "````\n```\n<b>\n````\nx",
		"<toggle heading=\"h2\">\nDetails\n\ninside\n</toggle>":                                                "## Details\n\ninside",
		"<ul><li color=\"red\">one</li><li>two</li></ul>\n<todo checked=\"true\">done</todo>":                  "- one\n- two\n\n- [x] done",
		"<table header-row=\"true\"><tr><td>a</td><td>b<br />c</td></tr><tr><td>1</td><td>2</td></tr></table>": "a | b c | \n1 | 2 |",
		"POST /refunds/{id} \\~ 5\\_0":                                                                         "POST /refunds/{id} ~ 5_0",
	} {
		if got := plain(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}
