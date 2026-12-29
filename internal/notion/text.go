package notion

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

// field is a value of a page in a table.
type field struct{ Name, Value string }

// easy are the kinds of fields that are quick to get and say something as text.
var easy = []string{"title", "rich_text", "select", "multi_select", "status", "date", "people", "checkbox", "number", "url", "email", "unique_id"}

func kind(raw json.RawMessage) string {
	var k struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &k) // then it is of no kind that we know
	return k.Type
}

// simple are the names of the fields of a table that are easy to get.
func simple(schema map[string]json.RawMessage) (names []string) {
	for _, n := range slices.Sorted(maps.Keys(schema)) {
		if slices.Contains(easy, kind(schema[n])) {
			names = append(names, n)
		}
	}
	return names[:min(len(names), 100)]
}

func values(schema, all map[string]json.RawMessage) (out []field) {
	for _, n := range simple(schema) {
		if raw, ok := all[n]; ok && kind(raw) != "title" {
			if v := remote.Line(value(raw)); v != "" {
				out = append(out, field{remote.Line(n), v})
			}
		}
	}
	return out
}

// heading is the title of a page. The name of that field is not always the same.
func heading(fields map[string]json.RawMessage) string {
	for _, raw := range fields {
		if kind(raw) == "title" {
			return remote.Line(value(raw))
		}
	}
	return ""
}

type choice struct {
	Name string `json:"name"`
}

func value(raw json.RawMessage) string {
	var v struct {
		Title    words    `json:"title"`
		Text     words    `json:"rich_text"`
		Select   *choice  `json:"select"`
		Status   *choice  `json:"status"`
		Multi    []choice `json:"multi_select"`
		People   []choice `json:"people"`
		Checkbox *bool    `json:"checkbox"`
		Number   *float64 `json:"number"`
		URL      string   `json:"url"`
		Email    string   `json:"email"`
		Date     *struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"date"`
		ID *struct {
			Prefix string `json:"prefix"`
			Number int    `json:"number"`
		} `json:"unique_id"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch {
	case v.Select != nil:
		return v.Select.Name
	case v.Status != nil:
		return v.Status.Name
	case v.Checkbox != nil && *v.Checkbox:
		return "yes"
	case v.Checkbox != nil:
		return "no"
	case v.Number != nil:
		return strconv.FormatFloat(*v.Number, 'f', -1, 64)
	case v.Date != nil && v.Date.End != "":
		return v.Date.Start + " to " + v.Date.End
	case v.Date != nil:
		return v.Date.Start
	case v.ID != nil && v.ID.Prefix != "":
		return fmt.Sprintf("%s-%d", v.ID.Prefix, v.ID.Number)
	case v.ID != nil:
		return strconv.Itoa(v.ID.Number)
	}
	var names []string
	for _, c := range append(v.Multi, v.People...) {
		if c.Name != "" {
			names = append(names, c.Name)
		}
	}
	return v.Title.String() + v.Text.String() + v.URL + v.Email + strings.Join(names, ", ")
}

func (st *state) texts() (threads []index.Thread, texts map[string]string) {
	texts = map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(st.Pages)) {
		p := st.Pages[id]
		var in []string
		seen := map[string]bool{id: true}
		for up := p.Parent; ; {
			if up.Type == "data_source_id" {
				in = append(in, cmp.Or(remote.Line(st.Sources[up.Source]), "a table"))
				break
			}
			above, ok := st.Pages[up.Page]
			if up.Type != "page_id" || !ok || seen[up.Page] {
				break
			}
			seen[up.Page] = true
			in = append(in, title(above))
			up = above.Parent
		}
		slices.Reverse(in)
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n%s\nPage", title(p), p.URL)
		if len(in) > 0 {
			b.WriteString(" in " + strings.Join(in, " / "))
		}
		fmt.Fprintf(&b, ". Changed %s.\n", remote.Day(p.Edited))
		for _, f := range p.Fields {
			fmt.Fprintf(&b, "- %s: %s\n", f.Name, f.Value)
		}
		if text := remote.Below(plain(p.Text)); text != "" {
			b.WriteString("\n" + text + "\n")
		}
		talk := slices.Clone(p.Said)
		slices.SortStableFunc(talk, func(x, y said) int { return x.Created.Compare(y.Created) })
		for _, s := range talk {
			if text := remote.Below(s.Text); text != "" {
				fmt.Fprintf(&b, "\n## %s, %s\n\n%s\n", cmp.Or(remote.Line(s.By), "someone"), remote.Day(s.Created), text)
			}
		}
		// The text of Notion has the addresses of pages in its tags.
		t := index.Thread{Path: "pages/" + id + ".md", Page: true, Key: "notion:" + strings.ReplaceAll(id, "-", ""), Title: title(p), Hidden: html.UnescapeString(p.Text)}
		threads = append(threads, t)
		texts[t.Path] = b.String()
	}
	return threads, texts
}

func title(p page) string { return cmp.Or(p.Title, "Untitled") }

var (
	// What Notion adds to Markdown. Other names in angle brackets are text, such
	// as List<String>.
	tag  = regexp.MustCompile(`(?s)(\\?)<(/?)(b|i|s|u|span|mention|date|link-preview|p|h[1-4]|quote|toggle|li|ul|ol|columns?|tabs?|mail|meeting-notes(?:-section-\w+)?|callout|todo|equation|table-of-contents|image|pdf|file|audio|video|bookmark|embed|external_object_instance|page|folder|database|synced-block(?:-reference)?|custom-block|unknown|table|colgroup|col|tr|th|td|br)((?:\s+[\w-]+(?:="[^"]*")?)*)\s*/?>`)
	attr = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
	// The address of a file is another one each time, and leads nowhere later.
	picture = regexp.MustCompile(`!\[([^\]]*)\]\([^)\s]*\)`)
	// The title of a toggle can stand on the line after its tag.
	apart   = regexp.MustCompile(`(?m)^(#{1,4}) *\n\s*`)
	inline  = regexp.MustCompile("`+[^`\n]+`+")
	escaped = regexp.MustCompile(`\\([<>\[\]$~|*_{}^` + "`" + `\\])`)
)

// plain takes out what is only for Notion.
func plain(s string) string {
	var out, text []string
	flush := func() {
		if len(text) > 0 {
			out = append(out, untag(strings.Join(text, "\n")))
			text = nil
		}
	}
	fence := ""
	for l := range strings.SplitSeq(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		ticks := t[:len(t)-len(strings.TrimLeft(t, "`"))]
		switch {
		case fence == "" && len(ticks) >= 3 && !strings.Contains(t[len(ticks):], "`"):
			flush()
			fence = ticks
			out = append(out, l)
		case fence != "":
			out = append(out, l)
			if len(ticks) >= len(fence) && t == ticks {
				fence = ""
			}
		default:
			text = append(text, l)
		}
	}
	flush()
	return strings.TrimSpace(gaps.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
}

var gaps = regexp.MustCompile(`\n[ \t]*\n\s*\n`)

func untag(s string) string {
	var b strings.Builder
	at := 0
	for _, m := range inline.FindAllStringIndex(s, -1) { // code stays as it is
		b.WriteString(prose(s[at:m[0]]) + s[m[0]:m[1]])
		at = m[1]
	}
	b.WriteString(prose(s[at:]))
	return b.String()
}

func prose(s string) string {
	s = picture.ReplaceAllString(s, "$1")
	s = tag.ReplaceAllStringFunc(s, func(t string) string {
		m := tag.FindStringSubmatch(t)
		if m[1] != "" {
			return t // it is not a tag, but text about one
		}
		end := m[2] != ""
		attrs := map[string]string{}
		for _, a := range attr.FindAllStringSubmatch(m[4], -1) {
			attrs[a[1]] = html.UnescapeString(a[2])
		}
		name := m[3]
		if name == "toggle" && len(attrs["heading"]) == 2 {
			name = attrs["heading"]
		}
		switch name {
		case "h1", "h2", "h3", "h4":
			if end {
				return "\n"
			}
			return "\n" + strings.Repeat("#", int(name[1]-'0')) + " "
		case "li", "todo":
			if end {
				return ""
			}
			switch attrs["checked"] {
			case "true":
				return "\n- [x] "
			case "false":
				return "\n- [ ] "
			}
			return "\n- "
		case "td", "th":
			if end {
				return " | "
			}
			return ""
		case "date":
			d := strings.TrimSpace(attrs["start"] + " " + attrs["start-time"])
			if to := strings.TrimSpace(attrs["end"] + " " + attrs["end-time"]); to != "" {
				d += " to " + to
			}
			return d
		case "link-preview", "bookmark", "embed":
			if u := attrs["url"] + attrs["source"]; !end && u != "" {
				return u + " "
			}
			return ""
		case "b", "i", "s", "u", "span", "mention", "col", "colgroup":
			return ""
		case "br":
			return " "
		case "tr":
			if !end { // the end of the last row began this line
				return ""
			}
		}
		return "\n"
	})
	s = apart.ReplaceAllString(s, "$1 ")
	return html.UnescapeString(escaped.ReplaceAllString(s, "$1"))
}
