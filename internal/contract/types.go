package contract

import (
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

// The methods of a link with the role IsType.
const (
	Interface  = "interface"
	Controller = "controller"
)

// Implemented is the rule of an endpoint that is written at an interface, and
// counts for the class behind it.
const Implemented = "implemented"

var (
	generic  = regexp.MustCompile(`<[^<>]*>`)
	typeHead = regexp.MustCompile(`\b(class|interface|record)\s+(\w+)([^{]*)\{`)
	typeWord = regexp.MustCompile(`\b(?:extends|implements)\b`)
)

// springTypes finds the controllers and the interfaces of Spring. The endpoints
// of a controller can be written at an interface in another file. Key has the
// name, To what it extends or implements, Path the first part of the path, and
// Open says whether it has one, even if it is empty.
func (rs Rules) springTypes(f *source.File) []Link {
	i := slices.IndexFunc(rs, func(r *Rule) bool { return r.ID == "spring" })
	if f.Lang != "java" || i < 0 || !strings.Contains(f.Text, "org.springframework") {
		return nil
	}
	r := rs[i]
	if slices.ContainsFunc(r.Without, func(s string) bool { return strings.Contains(f.Text, s) }) {
		return nil // an interface for calls
	}
	var out []Link
	for at, s := range f.Symbols {
		if s.Kind != source.Class {
			continue
		}
		text := f.Text[s.From:s.To]
		var head []string
		for _, m := range typeHead.FindAllStringSubmatch(text, -1) {
			if m[2] == s.Name {
				head = m
				break
			}
		}
		if head == nil {
			continue
		}
		rest := head[3]
		for generic.MatchString(rest) {
			rest = generic.ReplaceAllString(rest, "")
		}
		var bases []string
		rest, _, _ = strings.Cut(rest, " permits ")
		if loc := typeWord.FindStringIndex(rest); loc != nil { // a record has its fields before
			for b := range strings.SplitSeq(typeWord.ReplaceAllString(rest[loc[1]:], ","), ",") {
				if _, b = cut(strings.TrimSpace(b)); b != "" {
					bases = append(bases, b)
				}
			}
		}
		l := Link{Kind: "type", Role: IsType, Key: s.Name, Method: Interface, To: strings.Join(bases, ","), Line: s.Start, Symbol: s.Full, Rule: "spring-type"}
		if head[1] != Interface {
			if len(bases) == 0 || len(annotated(s, []string{"RestController", "Controller"})) == 0 {
				continue
			}
			l.Method = Controller
		}
		for _, a := range annotated(s, r.Class) {
			l.Open = true
			v, _ := pick(a, r.Path, resolver(f, at, s.From))
			for _, x := range append(slices.Clone(v.List), v) {
				if p, _, _, ok := Path(x.Text); ok && x.Known && l.Path == "" {
					l.Path = p // if there are more, the first one
				}
			}
		}
		out = append(out, l)
	}
	return out
}

// Below gives an endpoint of an interface the first part of the path that its
// controller has. Only if that has none, the one of the interface counts.
func Below(l, iface, controller Link) Link {
	if !controller.Open {
		return l
	}
	rest := l.Path
	if p := strings.TrimSuffix(iface.Path, "/"); rest == p || strings.HasPrefix(rest, p+"/") {
		rest = rest[len(p):]
	}
	if x, ok := httpLink(l.Role, l.Method, join(controller.Path, rest)); ok {
		l.Path, l.Key = x.Path, x.Key
	}
	return l
}
