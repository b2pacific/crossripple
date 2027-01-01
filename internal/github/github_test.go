package github

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestSync(t *testing.T) {
	const at = `"created_at":"2026-01-02T10:00:00Z"`
	first := `{"number":1,"title":"Refunds are  slow","html_url":"https://github.com/a/b/issues/1","state":"open","body":"<!-- hint -->\r\n# Steps\r\nCall POST /refunds","user":{"login":"ann","type":"User"},"labels":[{"name":"bug"}],` + at + `}`
	merged := `{"number":2,"title":"Faster","html_url":"u2","state":"closed","body":null,"user":null,"pull_request":{"merged_at":"2026-01-05T00:00:00Z"},` + at + `}`
	update := `{"number":4,"title":"Update x","state":"open","body":"versions","user":{"login":"up","type":"Bot"},"pull_request":{"merged_at":null},` + at + `}`
	comments := `{"id":7,"issue_url":"x/issues/1","body":"` + "```\\nopen" + `","user":{"login":"bob","type":"User"},"created_at":"2026-01-03T00:00:00Z"},{"id":8,"issue_url":"x/issues/1","body":"coverage","user":{"login":"ci","type":"Bot"},` + at + `},{"id":9,"issue_url":"x/issues/1","body":"We drop the queue.","user":{"login":"ann","type":"User"},"created_at":"2026-01-04T00:00:00Z"}`
	answers := map[string]string{"issues": first, "issues2": merged + "," + update, "issues/comments": comments, "pulls/comments": `{"id":7,"pull_request_url":"x/pulls/2","path":"pay.go","body":"Why?","user":{"login":"bob","type":"User"},` + at + `}`}
	var since string
	var asked []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no token")
		}
		if r.URL.Path == "/graphql" {
			b, _ := io.ReadAll(r.Body)
			asked = append(asked, regexp.MustCompile(`number: (\d+)`).FindString(string(b)))
			fmt.Fprint(w, `{"data":{"repository":{"p2":{"headRefName":"fix/pay-7-x","files":{"totalCount":1,"nodes":[{"path":"pay.go"}]}}}}}`)
			return
		}
		list := strings.TrimPrefix(r.URL.Path, "/repos/a/b/")
		if list == "issues" {
			since = r.URL.Query().Get("since")
			if r.URL.Query().Get("page") == "2" {
				list = "issues2"
			} else if answers["issues2"] != "" {
				w.Header().Set("Link", `<`+srv.URL+`/repos/a/b/issues?page=1>; rel="prev", <`+srv.URL+`/repos/a/b/issues?page=2>; rel="next"`)
			}
		}
		w.Header().Set("Date", "Tue, 06 Jan 2026 12:00:00 GMT")
		fmt.Fprint(w, "["+answers[list]+"]")
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Token: "secret", Dir: t.TempDir()}
	sync := func(full bool, want string) string {
		t.Helper()
		root, threads, err := c.Sync(t.Context(), "a/b", full)
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, th := range threads {
			files = append(files, th.Path)
			if (th.Pull != nil) != (th.Path == "pulls/2.md") || th.Pull != nil && fmt.Sprint(*th.Pull) != "{false 2 Faster Merged 2026-01-05 [pay.go]}" {
				t.Errorf("%+v", th)
			}
			if th.Path == "pulls/2.md" && fmt.Sprint(th.Key, " ", th.Title, " ", th.Status, " ", th.Hidden) != "a/b#2 Faster Merged 2026-01-05 FIX/PAY-7-X" {
				t.Errorf("%+v", th)
			}
		}
		if got := strings.Join(files, " "); got != want {
			t.Errorf("files: %s", got)
		}
		return root
	}
	read := func(root, p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	root := sync(false, "issues/1.md pulls/2.md")
	want := "# Refunds are slow (#1)\n\nhttps://github.com/a/b/issues/1\nIssue by ann, 2026-01-02. Open. Labels: bug.\n\n### Steps\nCall POST /refunds\n\n## bob, 2026-01-03\n\n```\nopen\n```\n\n## ann, 2026-01-04\n\nWe drop the queue.\n"
	if got := read(root, "issues/1.md"); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	if got := read(root, "pulls/2.md"); got != "# Faster (#2)\n\nu2\nPull request by someone, 2026-01-02. Merged 2026-01-05.\n\n## bob on pay.go, 2026-01-02\n\nWhy?\n" {
		t.Error(got)
	}

	// Only what is new comes, and the old comments stay.
	answers = map[string]string{"issues": strings.Replace(first, `"open"`, `"closed","state_reason":"not_planned","closed_at":"2026-01-07T00:00:00Z"`, 1)}
	sync(false, "issues/1.md pulls/2.md")
	if since != "2026-01-06T11:59:00Z" {
		t.Error("since", since)
	}
	if got := read(root, "issues/1.md"); !strings.Contains(got, "Closed 2026-01-07 as not planned.") || !strings.Contains(got, "We drop the queue.") {
		t.Error(got)
	}
	if len(asked) != 1 || asked[0] != "number: 2" { // once, and not for the one of the bot
		t.Error(asked)
	}
	// What was deleted on GitHub goes away when everything is read.
	sync(true, "issues/1.md")
	if since != "" || strings.Contains(read(root, "issues/1.md"), "queue") {
		t.Error("the old state was used")
	}
	if _, err := os.Stat(filepath.Join(root, "pulls/2.md")); !os.IsNotExist(err) {
		t.Error("the old file is there")
	}
}

func TestErrors(t *testing.T) {
	var h http.HandlerFunc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h(w, r) }))
	defer srv.Close()
	c := &Client{URL: srv.URL, Dir: t.TempDir()}
	for want, answer := range map[string]http.HandlerFunc{
		"set GITHUB_TOKEN": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) },
		"the limit of requests": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Unix()))
			w.WriteHeader(403)
		},
		"another server": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Link", `<https://evil.example/x>; rel="next"`)
			_ = json.NewEncoder(w).Encode([]int{})
		},
	} {
		h = answer
		if _, _, err := c.Sync(t.Context(), "a/b", false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	for _, repo := range []string{"a", "../b", "a/..", "a/b/c", "a/b?x"} {
		if _, _, err := c.Sync(t.Context(), repo, false); err == nil || !strings.Contains(err.Error(), "OWNER/REPO") {
			t.Errorf("%s: %v", repo, err)
		}
	}
	if es, _ := os.ReadDir(c.Dir); len(es) != 0 {
		t.Error("something was written")
	}
}

func TestChanged(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" {
			t.Error(r.URL.Path)
		}
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/api/v3", Token: "x"}
	answer = `{"data":{"repository":{"p1":{"headRefName":"pay-7","files":{"totalCount":101,"nodes":[{"path":"a"}]}},"p2":null,"p3":{"files":{"totalCount":1,"nodes":[{"path":"b"}]}}}},"errors":[{"type":"NOT_FOUND","message":"no 2"}]}`
	if got, err := c.changed(t.Context(), "a/b", []int{1, 2, 3}); err != nil || fmt.Sprint(got) != "map[1:{[] pay-7} 2:{[] } 3:{[b] }]" {
		t.Error(got, err)
	}
	for _, answer = range []string{`{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"no"}]}`, `{"data":{"repository":{}},"errors":[{"type":"FORBIDDEN","message":"no"}]}`, `{}`} {
		if got, err := c.changed(t.Context(), "a/b", []int{1}); err == nil {
			t.Error(answer, got)
		}
	}
}

// What was read before an error is not read again.
func TestGoesOn(t *testing.T) {
	var asked []string
	fail := ""
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what, page := r.URL.Path, r.URL.Query().Get("page")
		switch b, _ := io.ReadAll(r.Body); {
		case what == "/graphql":
			what = regexp.MustCompile(`number: \d+`).FindString(string(b))
		case what != "/repos/a/b/issues":
			w.Header().Set("Date", "Tue, 06 Jan 2026 12:00:00 GMT")
			fmt.Fprint(w, "[]")
			return
		default:
			what = "page " + page + r.URL.Query().Get("since")
		}
		asked = append(asked, what)
		if what == fail {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(403)
			return
		}
		if strings.HasPrefix(what, "number") {
			fmt.Fprint(w, `{"data":{"repository":{}}}`)
			return
		}
		w.Header().Set("Date", "Tue, 06 Jan 2026 12:00:00 GMT")
		from := map[string]int{"page ": 1, "page 2": 31, "page 3": 61}[what]
		if from == 0 { // nothing is new
			fmt.Fprint(w, "[]")
			return
		}
		if from < 61 {
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/a/b/issues?page=%d>; rel="next"`, srv.URL, from/30+2))
		}
		var all []string
		for n := from; n < from+30; n++ {
			all = append(all, fmt.Sprintf(`{"number":%d,"title":"Faster","state":"open","pull_request":{}}`, n))
		}
		fmt.Fprint(w, "["+strings.Join(all, ",")+"]")
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Token: "x", Dir: t.TempDir()}
	for _, tc := range []struct{ fail, asked string }{
		{"page 3", "page , page 2, page 3"},
		{"number: 51", "page 2, page 3, page 2026-01-06T11:59:00Z, number: 1, number: 51"},
		{"", "page 2026-01-06T11:59:00Z, number: 51"},
	} {
		asked, fail = nil, tc.fail
		_, threads, err := c.Sync(t.Context(), "a/b", false)
		if (err != nil) != (fail != "") || err == nil && len(threads) != 90 {
			t.Error(len(threads), err)
		}
		if got := strings.Join(asked, ", "); got != tc.asked {
			t.Errorf("%s, want %s", got, tc.asked)
		}
	}
}

// A page that GitHub does not know any more must not stop all runs after it.
func TestLostPage(t *testing.T) {
	for _, code := range []int{404, 410, 422} {
		limit, known := true, "old"
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Date", "Tue, 06 Jan 2026 12:00:00 GMT")
			after := r.URL.Query().Get("after")
			next := ""
			switch {
			case r.URL.Path != "/repos/a/b/issues" || r.URL.Query().Has("since"):
				fmt.Fprint(w, "[]")
				return
			case after == "":
				next = known
			case after == "last" && limit:
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.WriteHeader(403)
				return
			case after == known:
				next = "last"
			case after != "last":
				w.WriteHeader(code)
				return
			}
			if next != "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/a/b/issues?after=%s>; rel="next"`, srv.URL, next))
			}
			n := map[string]int{"": 1, known: 2, "last": 3}[after]
			fmt.Fprintf(w, `[{"number":%d,"title":"Faster","state":"open"}]`, n)
		}))
		c := &Client{URL: srv.URL, Dir: t.TempDir()}
		if _, _, err := c.Sync(t.Context(), "a/b", false); err == nil {
			t.Error(code, "the limit is no error")
		}
		limit, known = false, "new"
		if _, threads, err := c.Sync(t.Context(), "a/b", false); err != nil || len(threads) != 3 {
			t.Error(code, len(threads), err)
		}
		srv.Close()
	}
}
