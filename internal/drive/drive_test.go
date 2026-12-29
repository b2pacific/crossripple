package drive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestSync(t *testing.T) {
	item := func(id, name, kind, parent, rest string) string {
		return fmt.Sprintf(`{"id":%q,"name":%q,"mimeType":%q,"parents":[%q],"modifiedTime":"2026-01-02T10:00:00.000Z","webViewLink":"https://docs.google.com/x/%s","lastModifyingUser":{"displayName":"Ann"}%s}`, id, name, kind, parent, id, rest)
	}
	book := excelize.NewFile()
	if err := book.SetSheetRow("Sheet1", "A1", &[]any{"Fee", 3}); err != nil {
		t.Fatal(err)
	}
	var sheet bytes.Buffer
	if err := book.Write(&sheet); err != nil {
		t.Fatal(err)
	}
	items := map[string]string{
		"top-1":   item("top-1", "Company", folder, "else", `,"driveId":"D1"`),
		"below-1": item("below-1", "Rules", folder, "top-1", ""),
		"doc-1":   item("doc-1", "Refund policy", own+"document", "below-1", ""),
		"sheet-1": item("sheet-1", "Fees", own+"spreadsheet", "top-1", ""),
		"page-1":  item("page-1", "old.HTML", "text/html", "top-1", `,"md5Checksum":"a","size":"20"`),
		"note-1":  item("note-1", "note", "text/plain", "top-1", `,"size":"20"`),
		"shut-1":  item("shut-1", "secret.pdf", "application/pdf", "top-1", `,"capabilities":{"canDownload":false}`),
		"huge-1":  item("huge-1", "film.pdf", "application/pdf", "top-1", `,"size":"99999999999"`),
		"long-1":  item("long-1", "Long", own+"document", "top-1", ""),
		"gone-1":  item("gone-1", "gone.txt", "text/plain", "top-1", ""),
		"form-1":  item("form-1", "Form", own+"form", "top-1", ""),
		"link-1":  item("link-1", "Elsewhere", own+"shortcut", "top-1", ""),
		"code-1":  item("code-1", "a.py", "text/x-python", "top-1", ""),
	}
	bodies := map[string]string{
		"doc-1":   "# **Refunds** {#refunds}\n\nPAY\\-12: call POST /refunds/\\{id\\} ![][image1]\n\n```\na\\-b\n```\n\n[image1]: <data:image/png;base64,AAAA>\n",
		"sheet-1": sheet.String(), "page-1": "<h1>Old</h1><p>Page</p>", "note-1": "Remember.\r\n",
	}
	var mu sync.Mutex
	var asked []string
	busy, part := true, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no token")
		}
		q := r.URL.Query()
		if r.URL.Path == "/files" {
			if q.Get("corpora") != "drive" || q.Get("driveId") != "D1" || q.Get("includeItemsFromAllDrives") != "true" {
				t.Error(q)
			}
			if busy {
				busy = false
				w.WriteHeader(403)
				fmt.Fprint(w, `{"error":{"code":403,"message":"User Rate Limit Exceeded","errors":[{"reason":"userRateLimitExceeded"}]}}`)
				return
			}
			var all []string
			for _, x := range items {
				var f file
				if err := json.Unmarshal([]byte(x), &f); err != nil {
					t.Error(err)
				}
				if strings.Contains(q.Get("q"), "'"+f.Parents[0]+"' in parents") {
					all = append(all, x)
				}
			}
			slices.Sort(all)
			next := ""
			if q.Get("pageToken") == "" && len(all) > 1 {
				all, next = all[:1], "2"
			} else if len(all) > 1 {
				all = all[1:]
			}
			fmt.Fprintf(w, `{"files":[%s],"nextPageToken":%q,"incompleteSearch":%t}`, strings.Join(all, ","), next, part)
			return
		}
		id, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/files/"), "/")
		if q.Get("fields") != "" {
			if items[id] == "" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":{"message":"File not found"}}`)
				return
			}
			fmt.Fprint(w, items[id])
			return
		}
		asked = append(asked, id)
		switch {
		case id == "long-1":
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"message":"This file is too large to be exported.","errors":[{"reason":"exportSizeLimitExceeded"}]}}`)
		case bodies[id] == "":
			w.WriteHeader(404)
		case (what == "export") != (id == "doc-1" || id == "sheet-1") || (what == "") != (q.Get("alt") == "media"):
			t.Error(r.URL)
		default:
			fmt.Fprint(w, bodies[id])
		}
	}))
	defer srv.Close()
	var log bytes.Buffer
	c := client(srv.URL, t.TempDir(), "bot@acme.example", &log, func() (string, error) { return "secret", nil })
	run := func(full bool, want, wantAsked string) string {
		t.Helper()
		asked = nil
		root, threads, err := c.Sync(t.Context(), "top-1", full)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, th := range threads {
			id := strings.TrimPrefix(th.Key, "drive:")
			if got = append(got, id); th.Path != "files/"+id+".md" || !th.Page {
				t.Errorf("%+v", th)
			}
		}
		slices.Sort(asked)
		if strings.Join(got, " ") != want || strings.Join(asked, " ") != wantAsked {
			t.Errorf("%s, asked for %s", got, asked)
		}
		return root
	}
	read := func(root, id string) string {
		b, err := os.ReadFile(filepath.Join(root, "files", id+".md"))
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	all := "doc-1 note-1 page-1 sheet-1"
	root := run(false, all, "doc-1 gone-1 long-1 note-1 page-1 sheet-1")
	if got, want := read(root, "doc-1"), "# Refund policy\n\nhttps://docs.google.com/x/doc-1\nDocument in Company / Rules. Changed by Ann, 2026-01-02.\n\n### Refunds\n\nPAY-12: call POST /refunds/{id}\n\n```\na\\-b\n```\n"; got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	if got := read(root, "sheet-1"); !strings.Contains(got, "Fee | 3") {
		t.Error(got)
	}
	if got := read(root, "page-1"); !strings.Contains(got, "### Old\n\nPage") {
		t.Error(got)
	}
	for _, want := range []string{"secret.pdf: the owner", "film.pdf: it is larger", "Long: Google Drive answered 403 Forbidden: This file is too large"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("%q is not in %s", want, log.String())
		}
	}

	// Only what changed is read. A file that could not be read is not tried again.
	delete(items, "gone-1")
	run(false, all, "")
	items["doc-1"] = strings.Replace(items["doc-1"], "01-02T", "01-03T", 1)
	items["note-1"] = strings.Replace(items["note-1"], `"note"`, `"memo"`, 1)
	delete(items, "page-1")
	run(false, "doc-1 note-1 sheet-1", "doc-1")
	if got := read(root, "note-1"); !strings.HasPrefix(got, "# memo\n") || !strings.HasSuffix(got, "\n\nRemember.\n") {
		t.Error(got)
	}
	run(true, "doc-1 note-1 sheet-1", "doc-1 long-1 note-1 sheet-1")

	// Nothing goes away because an answer was not whole or empty.
	fails := func(id, want string) {
		t.Helper()
		if _, _, err := c.Sync(t.Context(), id, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
	}
	part = true
	fails("top-1", "did not look everywhere")
	part = false
	fails("nope-1", "share the folder with bot@acme.example")
	fails("doc-1", "is not a folder")
	fails("a' or 'b", "is not a folder")
	for id := range items {
		if id != "top-1" {
			delete(items, id)
		}
	}
	fails("top-1", "there are no documents")
	if read(root, "doc-1") == "" {
		t.Error("the texts are gone")
	}
	c.api.Token = func() (string, error) { return "", errors.New("no login") }
	fails("top-1", "no login")
}
