package contract

import (
	"regexp"
	"slices"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

var (
	dubboPackage = regexp.MustCompile(`^(?:com\.alibaba|org\.apache)\.dubbo\.config\.annotation\b`)
	dubboField   = regexp.MustCompile(`@((?:[\w.]+\.)?(?:DubboReference|Reference))\b\s*(?:\((?:[^()"]|"[^"]*"|\([^()]*\))*\))?\s*` +
		`(?:(?:@[\w.]+(?:\([^)]*\))?|private|public|protected|final|static|transient|volatile)\s+)*([\w.]+)(?:\s*<[^;=(){}]*>)?\s+(\w+)\s*;`)
	dubboClass = regexp.MustCompile(`\binterfaceClass\s*=\s*([\w.]+)\.class\b`)
	isPublic   = regexp.MustCompile(`\bpublic\b`)
	isStatic   = regexp.MustCompile(`\bstatic\b`)
)

// RPC says whether a contract is a method of a service, and not an address or a
// topic.
func RPC(kind string) bool { return kind == GRPC || kind == Dubbo }

// dubboLinks finds the services of Dubbo and the calls of them. Both sides name the
// same interface. Key has its name and the method, and Path the files in which
// it can be, as others can have the same name.
func dubboLinks(f *source.File) []Link {
	if f.Lang != "java" || !strings.Contains(f.Text, "dubbo.config.annotation") {
		return nil
	}
	names := javaImports(f)
	// Spring has a Service too, and others have a Reference.
	ours := func(annotation string, simple ...string) bool {
		pkg, last := cut(annotation)
		if !slices.Contains(simple, last) {
			return false
		}
		if pkg == "" {
			pkg = names.one[last]
		}
		if pkg == "" {
			return slices.ContainsFunc(names.all, dubboPackage.MatchString)
		}
		return dubboPackage.MatchString(pkg)
	}
	var out []Link
	add := func(role Role, service, method string, line int, symbol string) {
		_, last := cut(service)
		out = append(out, Link{Kind: Dubbo, Role: role, Key: last + "/" + method, Path: names.files(service), Line: line, Symbol: symbol, Rule: "dubbo"})
	}
	for i, s := range f.Symbols {
		if s.Kind != source.Class {
			continue
		}
		at := slices.IndexFunc(s.Annotations, func(a source.Annotation) bool { return ours(a.Name, "DubboService", "Service") })
		if at < 0 {
			continue
		}
		_, extends, implements := header(f, s)
		service := ""
		if len(implements) > 0 {
			service = implements[0] // if nothing is said, Dubbo takes the first one
		}
		if v, ok := s.Annotations[at].Args.Named["interfaceName"]; ok && v.Known {
			service = v.Text
		}
		text := f.Text[s.From:s.To]
		if loc := typeHead.FindStringIndex(text); loc != nil {
			if m := dubboClass.FindStringSubmatch(text[:loc[0]]); m != nil {
				service = m[1]
			}
		}
		if service == "" {
			continue
		}
		for _, m := range f.Symbols {
			if m.Parent != i || m.Kind != source.Method || m.Name == s.Name {
				continue
			}
			if before, _, _ := strings.Cut(m.Signature, m.Name+"("); isPublic.MatchString(before) && !isStatic.MatchString(before) {
				add(Provides, service, m.Name, m.Start, m.Full)
			}
		}
		if len(extends) > 0 { // it can have methods from there
			add(Provides, service, "*", s.Start, s.Full)
		}
	}
	for _, m := range dubboField.FindAllStringSubmatchIndex(f.Text, -1) {
		before := f.Text[strings.LastIndexByte(f.Text[:m[0]], '\n')+1 : m[0]]
		if !ours(f.Text[m[2]:m[3]], "DubboReference", "Reference") || strings.Contains(before, "//") || strings.HasPrefix(strings.TrimSpace(before), "*") {
			continue
		}
		service, field := f.Text[m[4]:m[5]], f.Text[m[6]:m[7]]
		called := false
		for _, c := range f.Calls {
			if strings.TrimPrefix(c.Receiver, "this.") == field && c.Name != "" {
				symbol := ""
				if c.Symbol >= 0 {
					symbol = f.Symbols[c.Symbol].Full
				}
				add(Uses, service, c.Name, c.Line, symbol)
				called = true
			}
		}
		if !called { // another file calls it, such as the one of a subclass
			add(Uses, service, "*", 1+strings.Count(f.Text[:m[6]], "\n"), "")
		}
	}
	return out
}

// sameFile says whether two lists of files have one that is the same.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	all := strings.Split(b, ",")
	return slices.ContainsFunc(strings.Split(a, ","), func(s string) bool { return slices.Contains(all, s) })
}
