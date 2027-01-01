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
	// Client is for an interface that Feign makes a client of.
	Client = "client"
	// Variable is for a name that stands for an object of a type, in one file.
	Variable = "variable"
)

// Rules of links that are made of more files than one.
const (
	// Implemented is for an endpoint that is written at an interface, and counts
	// for the class behind it.
	Implemented = "implemented"
	// Called is for a request that is written at an interface, and counts for the
	// function that makes it.
	Called = "feign-call"
)

var (
	generic  = regexp.MustCompile(`<[^<>]*>`)
	typeHead = regexp.MustCompile(`\b(class|interface|record)\s+(\w+)([^{]*)\{`)
	typeWord = regexp.MustCompile(`\b(?:extends|implements)\b`)

	variableOf  = regexp.MustCompile(`\b([A-Z]\w*)\s*(?:<[^;(){}=]*>)?\s+(\w+)\s*[;,)=]`)
	javaPackage = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)
	javaImport  = regexp.MustCompile(`(?m)^\s*import\s+([\w.]+?)(\.\*)?\s*;`)
	library     = regexp.MustCompile(`^(java|javax|jakarta|lombok|org\.springframework|org\.slf4j|org\.apache)\.`)
	javaLang    = []string{"String", "StringBuilder", "Integer", "Long", "Boolean", "Double", "Object", "Class", "Exception", "Thread"}
)

// springTypes finds the controllers and the interfaces of Spring. The endpoints
// of a controller can be written at an interface in another file. Key has the
// name, To what it extends or implements, Path the first part of the path, and
// Open says whether it has one, even if it is empty. An interface of Feign is there
// once more as a client, with the path and the name of the service that only
// count for its calls.
func (rs Rules) springTypes(f *source.File) []Link {
	i := slices.IndexFunc(rs, func(r *Rule) bool { return r.ID == "spring" })
	if f.Lang != "java" || i < 0 || !strings.Contains(f.Text, "org.springframework") {
		return nil
	}
	r := rs[i]
	feign := slices.IndexFunc(rs, func(r *Rule) bool { return r.ID == "feign" })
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
		if feign >= 0 && l.Method == Interface && len(annotated(s, rs[feign].Service)) > 0 {
			l.Method, l.Open = Client, false
			l.Host, l.Path = rs[feign].service(f, at)
			if l.Path != "" {
				l.Path, _, _, _ = Path(l.Path)
			}
			out = append(out, l)
		}
	}
	return out
}

// javaVariables finds the names in a file on which something is called, and their
// types. Key has the name of the type, To the one of the field or the variable,
// and Path the files in which the type can be.
func javaVariables(f *source.File) []Link {
	if f.Lang != "java" {
		return nil
	}
	called := map[string]bool{}
	for _, c := range f.Calls {
		called[strings.TrimPrefix(c.Receiver, "this.")] = true
	}
	folder := func(pkg string) string { return strings.ReplaceAll(pkg, ".", "/") + "/" }
	imported := map[string]string{}
	folders := []string{""}
	if m := javaPackage.FindStringSubmatch(f.Text); m != nil {
		folders[0] = folder(m[1])
	}
	for _, m := range javaImport.FindAllStringSubmatch(f.Text, -1) {
		switch _, last := cut(m[1]); {
		case m[2] == "":
			imported[last] = m[1]
		case !library.MatchString(m[1] + "."):
			folders = append(folders, folder(m[1]))
		}
	}
	var out []Link
	seen := map[[2]string]bool{}
	for _, m := range variableOf.FindAllStringSubmatch(f.Text, -1) {
		k := [2]string{m[1], m[2]}
		from := imported[m[1]]
		if !called[m[2]] || seen[k] || library.MatchString(from) || from == "" && slices.Contains(javaLang, m[1]) {
			continue
		}
		seen[k] = true
		files := strings.TrimSuffix(folder(from), "/") + ".java"
		if from == "" {
			var all []string
			for _, d := range folders {
				all = append(all, d+m[1]+".java")
			}
			files = strings.Join(all, ",")
		}
		out = append(out, Link{Kind: "type", Role: IsType, Key: m[1], Method: Variable, Path: files, To: m[2], Rule: "java-variable"})
	}
	return out
}

// rebase puts another first part in front of the path of an endpoint.
func rebase(l Link, from, to string) Link {
	rest := l.Path
	if p := strings.TrimSuffix(from, "/"); rest == p || strings.HasPrefix(rest, p+"/") {
		rest = rest[len(p):]
	}
	if x, ok := httpLink(l.Role, l.Method, join(to, rest)); ok {
		l.Path, l.Key = x.Path, x.Key
	}
	return l
}

// In gives a request of a client the path that it has at the server, and Out the
// other way round. Only the client has the path that is in FeignClient.
func In(l, client Link) Link { return rebase(l, client.Path, "/") }

// Out is the opposite of In.
func Out(l, client Link) Link { return rebase(l, "", client.Path) }

// Below gives an endpoint of an interface the first part of the path that its
// controller has. Only if that has none, the one of the interface counts.
func Below(l, iface, controller Link) Link {
	if !controller.Open {
		return l
	}
	return rebase(l, iface.Path, controller.Path)
}
