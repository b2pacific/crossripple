package contract

import (
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

// The host of .NET Aspire says in its code which programs there are and which of
// them get the address of another one. These are the methods of such links, whose
// kind is Aspire and whose role is IsType.
const (
	Aspire    = "aspire"
	Resource  = "resource"  // Key has the name of a program, To its project or folder
	Reference = "reference" // Key has the name of the program that gets one, To the other
)

// Referred is the rule of the links that are made of them.
const Referred = "aspire-reference"

var (
	aspireProject = regexp.MustCompile(`^[^;]*?\bAddProject\s*<\s*(?:\w+\.)*(\w+)\s*>`)
	aspireFolder  = regexp.MustCompile(`^\.{0,2}[\w./\\-]*[/\\][\w./\\-]*$`)
)

// aspireHost reads the host of .NET Aspire:
// builder.AddProject<Projects.Web>("web").WithReference(orders)
func aspireHost(f *source.File) (out []Link) {
	if f.Lang != "csharp" || !strings.Contains(f.Text, "DistributedApplication.") {
		return nil
	}
	names := map[int]string{} // by the call that adds it
	for i, c := range f.Calls {
		if !strings.HasPrefix(c.Name, "Add") || len(c.Args.List) == 0 || !c.Args.List[0].Known {
			continue
		}
		to := ""
		if m := aspireProject.FindStringSubmatch(f.Text[c.At():]); m != nil && c.Name == "AddProject" {
			to = m[1]
		} else if len(c.Args.List) > 1 && c.Args.List[1].Known && aspireFolder.MatchString(c.Args.List[1].Text) {
			to = strings.ReplaceAll(c.Args.List[1].Text, `\`, "/")
		}
		if to == "" {
			continue
		}
		names[i] = c.Args.List[0].Text
		out = append(out, Link{Kind: Aspire, Role: IsType, Key: names[i], Method: Resource, To: to, Line: c.Line, Rule: "aspire-host"})
	}
	// from follows a call or a variable back to the program that it belongs to.
	from := func(call int, name string, c source.Call) string {
		for range 50 {
			if call < 0 {
				v, ok := f.Lookup(name, c.Symbol, c.At())
				if !ok || v.Call < 0 || v.Call >= len(f.Calls) {
					return ""
				}
				call = v.Call
			}
			if n, ok := names[call]; ok {
				return n
			}
			c = f.Calls[call]
			call, name = c.On, c.Receiver
		}
		return ""
	}
	calls := slices.Clone(f.Calls) // the last one of a chain comes first
	slices.SortStableFunc(calls, func(a, b source.Call) int { return a.Line - b.Line })
	for _, c := range calls {
		args := c.Args.List
		switch {
		case c.Name == "WithReference" && len(args) > 0:
			args = args[:1]
		case c.Name == "WithEnvironment" && len(args) == 2:
			args = args[1:]
		default:
			continue
		}
		user, used := from(c.On, c.Receiver, c), ""
		if args[0].Call >= 0 || args[0].Ident != "" {
			used = from(args[0].Call, args[0].Ident, c)
		}
		if user == "" || used == "" || user == used {
			continue
		}
		// A program that others log in with gets their addresses too, to send people
		// back to them. That can only be said after the others are there.
		if c.Name == "WithEnvironment" && slices.ContainsFunc(out, func(l Link) bool {
			return l.Method == Reference && l.Key == used && l.To == user && l.Line < c.Line
		}) {
			continue
		}
		out = append(out, Link{Kind: Aspire, Role: IsType, Key: user, Method: Reference, To: used, Line: c.Line, Rule: "aspire-host"})
	}
	return out
}
