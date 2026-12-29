package slack

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

// A room is a channel with all that is needed to write it down.
type room struct {
	url string // of the workspace
	channel
	*state
}

// quiet is the time after which something new begins, where nobody uses threads.
const quiet = time.Hour

// texts writes each thread into a file, and what is outside of threads into one
// file for each day. What programs write is left out, except where people answer
// to it: an alarm belongs to the talk about it.
func (r *room) texts(top []message) (threads []index.Thread, texts map[string]string) {
	texts = map[string]string{}
	add := func(t index.Thread, text string) {
		threads = append(threads, t)
		texts[t.Path] = text
	}
	days := map[string][]message{}
	for _, m := range top {
		talk := slices.DeleteFunc(slices.Clone(r.Threads[m.TS].Replies), func(x message) bool { return r.bot(x) || r.empty(x) })
		switch {
		case len(talk) > 0:
			add(r.thread(m, talk))
		case !r.bot(m) && !r.empty(m) && m.Subtype != "tombstone":
			day := remote.Day(m.time())
			days[day] = append(days[day], m)
		}
	}
	for day, ms := range days {
		add(r.day(day, ms))
	}
	slices.SortFunc(threads, func(a, b index.Thread) int { return strings.Compare(a.Path, b.Path) })
	return threads, texts
}

func (r *room) thread(m message, talk []message) (index.Thread, string) {
	all := talk
	if m.Subtype != "tombstone" && !r.empty(m) {
		all = append([]message{m}, talk...)
	}
	title, hidden := r.title(all[0]), ""
	var b strings.Builder
	last := talk[len(talk)-1].time()
	fmt.Fprintf(&b, "# %s\n\n%s\nThread in #%s, %s", title, r.link(m), r.Name, remote.Day(m.time()))
	if to := remote.Day(last); to != remote.Day(m.time()) {
		b.WriteString(" to " + to)
	}
	b.WriteString(".\n")
	for _, x := range all {
		hidden += r.say(&b, x)
	}
	return index.Thread{Path: "threads/" + m.TS + ".md", Key: "slack:" + r.ID + ":" + m.TS, Title: title, Hidden: hidden}, b.String()
}

func (r *room) day(day string, ms []message) (index.Thread, string) {
	title, hidden := "#"+r.Name+", "+day, ""
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", title)
	if about := remote.Line(r.plain(cmp.Or(r.Topic.Value, r.Purpose.Value))); about != "" {
		fmt.Fprintf(&b, "\nThe channel is about: %s\n", about)
	}
	for i, m := range ms {
		if i == 0 || m.time().Sub(ms[i-1].time()) > quiet {
			fmt.Fprintf(&b, "\n## %s UTC\n\n%s\n", m.time().Format("15:04"), r.link(m))
		}
		hidden += r.say(&b, m)
	}
	return index.Thread{Path: "days/" + day + ".md", Page: true, Key: "slack:" + r.ID + ":" + day, Title: title, Hidden: hidden}, b.String()
}

// say writes a message, and returns the addresses behind its words.
func (r *room) say(b *strings.Builder, m message) (hidden string) {
	gap, text := " ", r.body(m)
	if strings.HasPrefix(text, "```") { // code must begin on a line of its own
		gap = "\n"
	}
	fmt.Fprintf(b, "\n%s:%s%s\n", r.who(m), gap, text)
	for _, x := range labelled.FindAllStringSubmatch(m.raw(r.bot(m)), -1) {
		hidden += entities.Replace(x[1]) + "\n"
	}
	return hidden
}

func (m message) time() time.Time {
	s, _, _ := strings.Cut(m.TS, ".")
	n, _ := strconv.ParseInt(s, 10, 64) // it was checked when it came
	return time.Unix(n, 0).UTC()
}

func (r *room) link(m message) string {
	return r.url + "/archives/" + r.ID + "/p" + strings.ReplaceAll(m.TS, ".", "")
}

// bot says whether a program wrote it. Some apps write in the name of a person,
// and that counts as the person.
func (r *room) bot(m message) bool {
	return m.Subtype == "bot_message" || r.People[m.User].Bot || m.User == "" && m.Bot != ""
}

func (r *room) who(m message) string {
	return cmp.Or(r.People[m.User].Name, remote.Line(m.Name), "someone")
}

func (r *room) empty(m message) bool { return r.body(m) == "" }

// raw is the text as Slack writes it. Programs often put theirs into attachments.
// Those of people are only previews of what they link to.
func (m message) raw(bot bool) string {
	s := m.Text
	if !bot {
		return s
	}
	for _, a := range m.Attachments {
		text := strings.TrimSpace(a.Title + "\n" + a.Text)
		if text = cmp.Or(text, a.Fallback); !strings.Contains(s, text) {
			s += "\n" + text
		}
	}
	return s
}

func (r *room) body(m message) string {
	s := r.plain(m.raw(r.bot(m)))
	var files []string
	for _, f := range m.Files {
		if n := remote.Line(cmp.Or(f.Title, f.Name)); n != "" {
			files = append(files, n)
		}
	}
	if len(files) > 0 {
		s = strings.TrimSpace(s + "\n(attached: " + strings.Join(files, ", ") + ")")
	}
	return s
}

const longest = 90 // letters of a title

// title is the first line of a message that says something.
func (r *room) title(m message) string {
	for l := range strings.SplitSeq(r.body(m), "\n") {
		if l = remote.Line(strings.TrimLeft(l, "`#> ")); l == "" {
			continue
		}
		if utf8.RuneCountInString(l) > longest {
			l = string([]rune(l)[:longest])
			if i := strings.LastIndexByte(l, ' '); i > longest/2 {
				l = l[:i]
			}
			l += "…"
		}
		return l
	}
	return "Thread in #" + r.Name
}

var (
	user     = regexp.MustCompile(`<@([A-Z0-9]+)(?:\|[^<>]*)?>`)
	labelled = regexp.MustCompile(`<((?:https?://)[^<>|]+)\|[^<>]*>`)
	special  = regexp.MustCompile(`<([^<>]*)>`)
	entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	heading  = regexp.MustCompile(`(?m)^#`)
)

// plain writes a text of Slack in the way that people see it.
func (r *room) plain(s string) string {
	s = special.ReplaceAllStringFunc(s, func(t string) string {
		in, label, _ := strings.Cut(t[1:len(t)-1], "|")
		switch {
		case strings.HasPrefix(in, "@"):
			return "@" + cmp.Or(r.People[in[1:]].Name, label, "someone")
		case strings.HasPrefix(in, "#"):
			if in[1:] == r.ID {
				label = r.Name
			}
			return "#" + cmp.Or(label, "another-channel")
		case strings.HasPrefix(in, "!subteam"):
			return "@" + cmp.Or(strings.TrimPrefix(label, "@"), "a-group")
		case strings.HasPrefix(in, "!date"):
			return label
		case strings.HasPrefix(in, "!"):
			return "@" + cmp.Or(strings.TrimPrefix(label, "@"), in[1:])
		}
		return cmp.Or(label, strings.TrimPrefix(in, "mailto:"))
	})
	// Code can begin in the middle of a line. In Markdown it cannot. Without an
	// end, it goes to the end of the message, and not into the next one.
	parts := strings.Split(entities.Replace(strings.ReplaceAll(s, "\r\n", "\n")), "```")
	var b strings.Builder
	for i, p := range parts {
		if i%2 == 1 {
			b.WriteString("\n```\n" + strings.Trim(p, "\n") + "\n```\n")
			continue
		}
		b.WriteString(heading.ReplaceAllString(strings.Trim(p, "\n"), " #")) // it is no heading of ours
	}
	return strings.Trim(b.String(), "\n\t ")
}
