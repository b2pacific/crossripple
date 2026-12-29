// Package slack keeps the messages of channels in Slack as text files, so they
// can be indexed like other documents. It never writes to Slack.
package slack

import (
	"cmp"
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
	"strings"
	"sync"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

const (
	public = "https://slack.com/api"
	// atOnce is the number of requests at the same time. Slack allows about 50 in
	// a minute for each method, and says so when it is too much.
	atOnce = 4
	// atMost is the number of messages in an answer.
	atMost = "900"
)

// A Client reads the channels that an app is in.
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
	token := os.Getenv("SLACK_TOKEN")
	if token == "" {
		return nil, errors.New("set SLACK_TOKEN to the token of an app, and invite the app to the channel")
	}
	return client(public, token, dir, log), nil
}

func client(address, token, dir string, log io.Writer) *Client {
	return &Client{&remote.Client{Name: "Slack", URL: address, Header: http.Header{"Authorization": {"Bearer " + token}}}, dir, log}
}

// refusal is the word with which Slack says no. Its answers are fine for HTTP
// even then.
type refusal struct{ method, word, needed string }

func (e *refusal) Error() string {
	s := "Slack answered " + e.word + " to " + e.method
	switch e.word {
	case "missing_scope":
		s += "; give the app the scope " + e.needed + ", and install it again"
	case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive":
		s += "; is SLACK_TOKEN right?"
	case "not_in_channel", "channel_not_found":
		s += "; invite the app to the channel"
	}
	return s
}

func refused(err error, words ...string) bool {
	var e *refusal
	return errors.As(err, &e) && slices.Contains(words, e.word)
}

func (c *Client) call(ctx context.Context, method string, q url.Values, into any) error {
	var raw json.RawMessage
	if _, err := c.api.Get(ctx, "/"+method+"?"+q.Encode(), &raw); err != nil {
		return err
	}
	var a struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Needed string `json:"needed"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return fmt.Errorf("Slack, %s: %w", method, err) //nolint:staticcheck // it is a name
	}
	if !a.OK {
		return &refusal{method, cmp.Or(a.Error, "nothing"), a.Needed}
	}
	return json.Unmarshal(raw, into)
}

// all reads a list to its end.
func all[T any](ctx context.Context, c *Client, method string, q url.Values, part func(T) (next string)) error {
	for {
		var a T
		if err := c.call(ctx, method, q, &a); err != nil {
			return err
		}
		next := part(a)
		if next == "" || next == q.Get("cursor") {
			return nil
		}
		q.Set("cursor", next)
	}
}

type more struct {
	Meta struct {
		Next string `json:"next_cursor"`
	} `json:"response_metadata"`
}

type channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	External bool   `json:"is_ext_shared"`
	Topic    struct {
		Value string `json:"value"`
	} `json:"topic"`
	Purpose struct {
		Value string `json:"value"`
	} `json:"purpose"`
}

type message struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	TS      string `json:"ts"` // the time, which is also the name of the message
	Thread  string `json:"thread_ts"`
	User    string `json:"user"`
	Bot     string `json:"bot_id"`
	Name    string `json:"username"` // of a bot
	Text    string `json:"text"`
	Count   int    `json:"reply_count"`
	Latest  string `json:"latest_reply"`
	Files   []struct {
		Title string `json:"title"`
		Name  string `json:"name"`
	} `json:"files"`
	Attachments []struct {
		Title    string `json:"title"`
		Text     string `json:"text"`
		Fallback string `json:"fallback"`
	} `json:"attachments"`
}

type thread struct {
	Count   int
	Latest  string
	Replies []message
}

type person struct {
	Name string // "" if Slack does not tell it
	Bot  bool
}

// state is what is known of a channel. The messages outside of threads are not
// here, as all of them are listed each time.
type state struct {
	Threads map[string]thread
	People  map[string]person
}

var (
	name = regexp.MustCompile(`^[\p{L}\p{M}\p{N}_-]+$`)
	safe = regexp.MustCompile(`^[A-Z0-9]+$`) // the number of a channel or a team
	when = regexp.MustCompile(`^\d{1,12}\.\d{6}$`)
)

// Sync gets the messages of a channel, which is given by its name or its number,
// and the threads that changed since the last time, or all if full. It returns
// the folder with the text files, and what they are.
func (c *Client) Sync(ctx context.Context, as string, full bool) (root string, threads []index.Thread, err error) {
	if !name.MatchString(as) {
		return "", nil, fmt.Errorf("%q is not the name of a channel, such as payments", as)
	}
	var team struct {
		URL string `json:"url"`
		ID  string `json:"team_id"`
	}
	if err := c.call(ctx, "auth.test", nil, &team); err != nil {
		return "", nil, err
	}
	ch, err := c.channel(ctx, as)
	if err != nil {
		return "", nil, err
	}
	if !safe.MatchString(team.ID) || !safe.MatchString(ch.ID) {
		return "", nil, fmt.Errorf("Slack gave the strange numbers %q and %q", team.ID, ch.ID) //nolint:staticcheck // it is a name
	}
	if ch.External {
		fmt.Fprintf(c.log, "#%s is shared with other companies, so their messages are read too\n", ch.Name)
	}
	dir := filepath.Join(c.dir, "slack", team.ID, ch.ID)
	var st state
	if full || !remote.Load(dir, &st) || st.Threads == nil || st.People == nil {
		st = state{map[string]thread{}, map[string]person{}}
	}
	top, err := c.history(ctx, ch)
	if err != nil {
		return "", nil, err
	}
	if len(top) == 0 { // what is in the index must not go away by an accident
		return "", nil, fmt.Errorf("Slack shows no messages in #%s", ch.Name) //nolint:staticcheck // it is a name
	}
	err = c.update(ctx, &st, ch.ID, top)
	// After an error, the next run goes on from here.
	if bad := remote.Save(dir, st); err == nil {
		err = bad
	}
	if err != nil {
		return "", nil, fmt.Errorf("#%s: %w", ch.Name, err)
	}
	threads, texts := (&room{strings.TrimSuffix(team.URL, "/"), ch, &st}).texts(top)
	root = remote.Texts(dir)
	return root, threads, remote.Write(root, texts)
}

// channel finds a channel among those that the app is in.
func (c *Client) channel(ctx context.Context, as string) (channel, error) {
	var found channel
	look := func(kinds string) error {
		type answer struct {
			more
			Channels []channel `json:"channels"`
		}
		return all(ctx, c, "users.conversations", url.Values{"types": {kinds}, "limit": {"900"}}, func(a answer) string {
			for _, ch := range a.Channels {
				if ch.ID == as || strings.EqualFold(ch.Name, as) {
					found = ch
					return ""
				}
			}
			return a.Meta.Next
		})
	}
	err := look("public_channel,private_channel")
	if refused(err, "missing_scope") { // it can be that only one kind is allowed
		if err = look("public_channel"); refused(err, "missing_scope") {
			err = look("private_channel")
		}
	}
	if err == nil && found.ID == "" {
		err = fmt.Errorf("the app is in no channel %q; invite it there with /invite, and see that it has the scopes channels:read, or groups:read for private ones", as)
	}
	return found, err
}

// history lists what is in a channel, but not the replies in threads.
func (c *Client) history(ctx context.Context, ch channel) (top []message, err error) {
	type answer struct {
		more
		Messages []message `json:"messages"`
		Limited  bool      `json:"is_limited"`
	}
	limited := false
	err = all(ctx, c, "conversations.history", url.Values{"channel": {ch.ID}, "limit": {atMost}}, func(a answer) string {
		for _, m := range a.Messages {
			if m.said() && (m.Thread == "" || m.Thread == m.TS) {
				top = append(top, m)
			}
		}
		limited = limited || a.Limited
		return a.Meta.Next
	})
	if limited {
		fmt.Fprintf(c.log, "the plan of this workspace hides older messages in #%s\n", ch.Name)
	}
	slices.SortFunc(top, early)
	return top, err
}

func early(a, b message) int {
	return cmp.Or(cmp.Compare(len(a.TS), len(b.TS)), strings.Compare(a.TS, b.TS))
}

// said tells messages from events, such as that somebody joined. A tombstone
// stands for a message that was deleted, but whose thread is still there.
func (m message) said() bool {
	return m.Type == "message" && when.MatchString(m.TS) &&
		slices.Contains([]string{"", "bot_message", "file_share", "me_message", "thread_broadcast", "tombstone"}, m.Subtype)
}

func (c *Client) update(ctx context.Context, st *state, id string, top []message) error {
	now := map[string]message{}
	var ask []message
	for _, m := range top {
		if m.Count == 0 {
			continue
		}
		now[m.TS] = m
		if old, ok := st.Threads[m.TS]; !ok || old.Count != m.Count || old.Latest != m.Latest {
			ask = append(ask, m)
		}
	}
	maps.DeleteFunc(st.Threads, func(ts string, _ thread) bool { _, ok := now[ts]; return !ok })
	if len(ask) > 100 {
		fmt.Fprintf(c.log, "reading %d threads; Slack allows about 50 in a minute, so this takes a while\n", len(ask))
	}
	slices.Reverse(ask) // the newest are wanted most, if this is stopped
	var mu sync.Mutex
	err := remote.Each(ctx, atOnce, ask, func(ctx context.Context, m message) error {
		replies, err := c.replies(ctx, id, m.TS)
		if err != nil && !refused(err, "thread_not_found") { // it was deleted since the list was made
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		st.Threads[m.TS] = thread{m.Count, m.Latest, replies}
		return nil
	})
	if err != nil {
		return err
	}
	return c.people(ctx, st, top)
}

func (c *Client) replies(ctx context.Context, id, ts string) (out []message, err error) {
	type answer struct {
		more
		Messages []message `json:"messages"`
	}
	seen := map[string]bool{ts: true} // the first message can be on each page
	err = all(ctx, c, "conversations.replies", url.Values{"channel": {id}, "ts": {ts}, "limit": {atMost}}, func(a answer) string {
		for _, m := range a.Messages {
			if m.said() && m.Subtype != "tombstone" && !seen[m.TS] {
				seen[m.TS] = true
				out = append(out, m)
			}
		}
		return a.Meta.Next
	})
	slices.SortFunc(out, early)
	return out, err
}

// people finds the names of those who wrote or are named, as a message only has
// numbers for them.
func (c *Client) people(ctx context.Context, st *state, top []message) error {
	ask := map[string]bool{}
	need := func(ms []message) {
		for _, m := range ms {
			ids := []string{m.User}
			for _, x := range user.FindAllStringSubmatch(m.Text, -1) {
				ids = append(ids, x[1])
			}
			for _, id := range ids {
				if _, ok := st.People[id]; !ok && id != "" {
					ask[id] = true
				}
			}
		}
	}
	need(top)
	for _, t := range st.Threads {
		need(t.Replies)
	}
	var mu sync.Mutex
	return remote.Each(ctx, atOnce, slices.Sorted(maps.Keys(ask)), func(ctx context.Context, id string) error {
		var a struct {
			User struct {
				Name    string `json:"name"`
				Bot     bool   `json:"is_bot"`
				Profile struct {
					Real string `json:"real_name"`
					Name string `json:"display_name"`
				} `json:"profile"`
			} `json:"user"`
		}
		err := c.call(ctx, "users.info", url.Values{"user": {id}}, &a)
		if err != nil && !refused(err, "user_not_found", "user_not_visible") {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		// The robot of Slack itself is a person for Slack.
		st.People[id] = person{remote.Line(cmp.Or(a.User.Profile.Real, a.User.Profile.Name, a.User.Name)), a.User.Bot || id == "USLACKBOT"}
		return nil
	})
}
