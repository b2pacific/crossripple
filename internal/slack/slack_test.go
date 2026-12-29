package slack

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

const (
	t1 = "1767348000.000100" // 2026-01-02 10:00
	t2 = "1767348060.000200"
	t3 = "1767355200.000300" // 12:00
	t4 = "1767434400.000400" // the next day
	t5 = "1767434460.000500"
)

func TestSync(t *testing.T) {
	msg := func(ts, user, text, rest string) string {
		b, _ := json.Marshal(text)
		return fmt.Sprintf(`{"type":"message","ts":%q,"user":%q,"text":%s%s}`, ts, user, b, rest)
	}
	parent := func(ts string, n int, latest string) string {
		return fmt.Sprintf(`,"thread_ts":%q,"reply_count":%d,"latest_reply":%q`, ts, n, latest)
	}
	pages := []string{
		msg(t5, "", "", `,"subtype":"bot_message","bot_id":"B1","username":"Alarm","attachments":[{"title":"Refunds down","text":"500 on POST /refunds"}]`+parent(t5, 2, "1767434480.000100")) + "," +
			msg(t4, "", "build 7 is green", `,"subtype":"bot_message","bot_id":"B1"`) + "," +
			msg(t3, "U2", "# Lunch?", ""),
		msg("1767348070.000100", "U1", "joined", `,"subtype":"channel_join"`) + "," +
			msg("1767348065.000100", "U2", "also here", `,"subtype":"thread_broadcast","thread_ts":"`+t2+`"`) + "," +
			msg(t2, "U1", "Why do we retry <https://acme.atlassian.net/browse/PAY-12|the refunds>, <@U2>?", parent(t2, 1, "1767348061.000100")) + "," +
			msg(t1, "U1", "Hello &lt;all&gt;", `,"files":[{"title":"plan.pdf"}]`),
	}
	replies := map[string]string{
		t2: msg(t2, "U1", "the first one", "") + "," + msg("1767348061.000100", "U2", "```POST /refunds\n# twice```", ""),
		t5: msg("1767434470.000100", "UB", "on it", "") + "," + msg("1767434480.000100", "U2", "The queue was full.", ""),
	}
	people := map[string]string{"USLACKBOT": `{"name":"slackbot"}`, "U1": `{"profile":{"real_name":"Ann Lee"}}`, "U2": `{"name":"bob","profile":{}}`, "UB": `{"name":"helper","is_bot":true}`}
	var mu sync.Mutex
	var asked []string
	private, stop := true, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no token")
		}
		q := r.URL.Query()
		if r.URL.Path == "/"+stop {
			fmt.Fprint(w, `{"ok":false,"error":"internal_error"}`)
			return
		}
		switch r.URL.Path {
		case "/auth.test":
			fmt.Fprint(w, `{"ok":true,"url":"https://acme.slack.com/","team_id":"T1"}`)
		case "/users.conversations":
			if !private && strings.Contains(q.Get("types"), "private") {
				fmt.Fprint(w, `{"ok":false,"error":"missing_scope","needed":"groups:read"}`)
				return
			}
			if q.Get("cursor") == "" {
				fmt.Fprint(w, `{"ok":true,"channels":[{"id":"C0","name":"else"}],"response_metadata":{"next_cursor":"x"}}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"channels":[{"id":"C1","name":"payments","is_ext_shared":true,"purpose":{"value":"Money"}}]}`)
		case "/conversations.history":
			i := len(q.Get("cursor"))
			next := ""
			if i+1 < len(pages) {
				next = "x"
			}
			fmt.Fprintf(w, `{"ok":true,"messages":[%s],"response_metadata":{"next_cursor":%q}}`, pages[i], next)
		case "/conversations.replies":
			asked = append(asked, q.Get("ts"))
			if replies[q.Get("ts")] == "" {
				fmt.Fprint(w, `{"ok":false,"error":"thread_not_found"}`)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"messages":[%s]}`, replies[q.Get("ts")])
		case "/users.info":
			asked = append(asked, q.Get("user"))
			fmt.Fprintf(w, `{"ok":true,"user":%s}`, people[q.Get("user")])
		default:
			t.Error(r.URL)
		}
	}))
	defer srv.Close()
	var log bytes.Buffer
	c := client(srv.URL, "secret", t.TempDir(), &log)
	run := func(full bool, want, wantAsked string) string {
		t.Helper()
		asked = nil
		root, threads, err := c.Sync(t.Context(), "payments", full)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, th := range threads {
			got = append(got, th.Path)
			if th.Page != strings.HasPrefix(th.Path, "days/") {
				t.Errorf("%+v", th)
			}
			if th.Path == "threads/"+t2+".md" && (th.Key != "slack:C1:"+t2 || (strings.HasPrefix(th.Title, "Why do we") && th.Hidden != "https://acme.atlassian.net/browse/PAY-12\n")) {
				t.Errorf("%+v", th)
			}
		}
		slices.Sort(asked)
		if strings.Join(got, " ") != want || strings.Join(asked, " ") != wantAsked {
			t.Errorf("%s, asked for %s", got, asked)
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
	every := "days/2026-01-02.md threads/" + t2 + ".md threads/" + t5 + ".md"
	root := run(false, every, t2+" "+t5+" U1 U2 UB")
	for p, want := range map[string]string{
		"days/2026-01-02.md": "# #payments, 2026-01-02\n\nThe channel is about: Money\n\n## 10:00 UTC\n\nhttps://acme.slack.com/archives/C1/p1767348000000100\n\nAnn Lee: Hello <all>\n(attached: plan.pdf)\n\n" +
			"## 12:00 UTC\n\nhttps://acme.slack.com/archives/C1/p1767355200000300\n\nbob: # Lunch?\n",
		"threads/" + t2 + ".md": "# Why do we retry the refunds, @bob?\n\nhttps://acme.slack.com/archives/C1/p1767348060000200\nThread in #payments, 2026-01-02.\n\nAnn Lee: Why do we retry the refunds, @bob?\n\nbob:\n```\nPOST /refunds\n# twice\n```\n",
		// People answered to the alarm, so it is here, but not what another bot said.
		"threads/" + t5 + ".md": "# Refunds down\n\nhttps://acme.slack.com/archives/C1/p1767434460000500\nThread in #payments, 2026-01-03.\n\nAlarm: Refunds down\n500 on POST /refunds\n\nbob: The queue was full.\n",
	} {
		if got := read(root, p); got != want {
			t.Errorf("%s: %q\nwant %q", p, got, want)
		}
	}
	if !strings.Contains(log.String(), "shared with other companies") {
		t.Error(log.String())
	}
	private = false // one scope is enough for a public channel
	run(false, every, "")

	// One thread has an answer more, one message was changed, and one is gone.
	pages[1] = msg(t2, "U1", "Why twice?", parent(t2, 2, "1767348062.000100"))
	pages[0] = strings.Replace(pages[0], "Lunch", "Tea", 1)
	replies[t2] += "," + msg("1767348062.000100", "U1", "Thanks", "")
	stop = "conversations.replies"
	if _, _, err := c.Sync(t.Context(), "payments", false); err == nil || !strings.Contains(err.Error(), "internal_error") {
		t.Error(err)
	}
	if !strings.Contains(read(root, "days/2026-01-02.md"), "Lunch") {
		t.Error("an error changed the texts")
	}
	stop = ""
	run(false, every, t2)
	if got := read(root, "threads/"+t2+".md"); !strings.HasPrefix(got, "# Why twice?\n") || !strings.Contains(got, "Ann Lee: Thanks") {
		t.Error(got)
	}
	if got := read(root, "days/2026-01-02.md"); !strings.Contains(got, "Tea") || strings.Contains(got, "Hello") {
		t.Error(got)
	}
	run(true, every, t2+" "+t5+" U1 U2 UB")

	// The first message of a thread was deleted, and another thread is gone.
	pages = []string{msg(t2, "USLACKBOT", "This message was deleted.", `,"subtype":"tombstone"`+parent(t2, 3, "1767348062.000100")) + "," + msg(t3, "U2", "x", parent(t3, 1, "1767355201.000300"))}
	run(false, "days/2026-01-02.md threads/"+t2+".md", t2+" "+t3+" USLACKBOT")
	if got := read(root, "threads/"+t2+".md"); strings.Contains(got, "deleted") {
		t.Error(got)
	}

	pages = []string{""}
	for as, want := range map[string]string{"payments": "shows no messages", "nope": "the app is in no channel", "../x": "is not the name"} {
		if _, _, err := c.Sync(t.Context(), as, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", as, err)
		}
	}
	if read(root, "threads/"+t2+".md") == "" {
		t.Error("the texts are gone")
	}
}

func TestPlain(t *testing.T) {
	r := &room{"", channel{ID: "C1", Name: "payments"}, &state{People: map[string]person{"U1": {"Ann", false}}}}
	for in, want := range map[string]string{
		"<@U1> <@U9|carl> <@U8> <!here> <!subteam^S1|@web> <!subteam^S2>": "@Ann @carl @someone @here @web @a-group",
		"<#C1> <#C2|web> <#C3|>": "#payments #web #another-channel",
		"<https://a.example/x?a=1&amp;b=2> <mailto:a@b.example|a@b.example> <!date^1^{date}|May 1>": "https://a.example/x?a=1&b=2 a@b.example May 1",
		"use ```a &lt; b``` now":  "use \n```\na < b\n```\n now",
		"an open ``` ends":        "an open \n```\n ends\n```",
		"one\n# two\n&amp;lt; #x": "one\n # two\n&lt; #x",
	} {
		if got := r.plain(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	long := r.title(message{Text: strings.Repeat("wörter ", 30)})
	if !strings.HasSuffix(long, "wörter…") || len([]rune(long)) > longest+1 {
		t.Error(long)
	}
}
