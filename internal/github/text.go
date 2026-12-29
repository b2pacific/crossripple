package github

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/remote"
)

// texts writes each issue and pull request as Markdown. What programs write in
// comments and pull requests is left out: test reports and lists of versions
// would hide what people say.
func (st *state) texts(repo string) ([]index.Thread, map[string]string) {
	type said struct {
		comment
		review bool
	}
	talk := map[int][]said{}
	for _, c := range st.Comments {
		talk[c.number()] = append(talk[c.number()], said{c, false})
	}
	for _, c := range st.Reviews {
		talk[c.number()] = append(talk[c.number()], said{c, true})
	}
	out := map[string]string{}
	var threads []index.Thread
	for _, n := range slices.Sorted(maps.Keys(st.Issues)) {
		i := st.Issues[n]
		if i.Pull != nil && i.User.bot() {
			continue
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s (#%d)\n\n%s\n%s\n", remote.Line(i.Title), n, i.URL, i.status())
		if text := clean(i.Body); text != "" {
			b.WriteString("\n" + text + "\n")
		}
		cs := talk[n]
		slices.SortFunc(cs, func(a, b said) int { return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID)) })
		for _, c := range cs {
			text := clean(c.Body)
			if c.User.bot() || text == "" {
				continue
			}
			on := ""
			if c.review {
				on = " on " + c.Path
			}
			fmt.Fprintf(&b, "\n## %s%s, %s\n\n%s\n", c.User.name(), on, remote.Day(c.Created), text)
		}
		folder := "issues"
		if i.Pull != nil {
			folder = "pulls"
		}
		t := index.Thread{
			Path: fmt.Sprintf("%s/%d.md", folder, n), Key: fmt.Sprintf("%s#%d", repo, n), Title: remote.Line(i.Title), Status: i.now(),
			Hidden: strings.ToUpper(st.Changes[n].Branch), // as in fix/pay-12-retry
		}
		if i.changes() {
			t.Pull = &index.Pull{Number: n, Title: t.Title, Status: t.Status, Files: st.Changes[n].Files}
		}
		threads = append(threads, t)
		out[t.Path] = b.String()
	}
	return threads, out
}

// changes says whether it is a pull request that changed the code, or still can.
func (i issue) changes() bool {
	return i.Pull != nil && !i.User.bot() && (i.State == "open" || !i.Pull.Merged.IsZero())
}

func (i issue) status() string {
	s := "Issue"
	if i.Pull != nil {
		s = "Pull request"
	}
	s += " by " + i.User.name() + ", " + remote.Day(i.Created) + ". " + i.now() + "."
	var labels []string
	for _, l := range i.Labels {
		labels = append(labels, l.Name)
	}
	if len(labels) > 0 {
		s += " Labels: " + strings.Join(labels, ", ") + "."
	}
	return s
}

func (i issue) now() string {
	switch {
	case i.Pull != nil && !i.Pull.Merged.IsZero():
		return "Merged " + remote.Day(i.Pull.Merged)
	case i.State == "closed":
		s := "Closed " + remote.Day(i.Closed)
		switch {
		case i.Pull != nil:
			s += " without a merge"
		case i.Reason != "":
			s += " as " + strings.ReplaceAll(i.Reason, "_", " ")
		}
		return s
	case i.Draft:
		return "Draft"
	}
	return "Open"
}

var hidden = regexp.MustCompile(`(?s)<!--.*?-->`) // the hints of a template

func clean(s string) string {
	return remote.Below(hidden.ReplaceAllString(strings.ReplaceAll(s, "\r\n", "\n"), ""))
}
