package contract

import (
	"regexp"
	"strings"

	"github.com/b2pacific/crossripple/internal/source"
)

var (
	goClient   = regexp.MustCompile(`^New(\w+)Client$`)
	goServer   = regexp.MustCompile(`^Register(\w+)Server$`)
	pyStub     = regexp.MustCompile(`^(\w+)Stub$`)
	pyServer   = regexp.MustCompile(`^add_(\w+)Servicer_to_server$`)
	javaStub   = regexp.MustCompile(`^new(Blocking|Future|BlockingV2)?Stub$`)
	netClient  = regexp.MustCompile(`^(?:\w+\.)*(\w+)Client$`)
	jsService  = regexp.MustCompile(`\.(\w+)\.service$`)
	baseClass  = regexp.MustCompile(`\b(\w+?)(?:ImplBase|Servicer|Base)\b`)
	protoPlace = regexp.MustCompile(`(?m)^\s*(?:service\s+(\w+)|rpc\s+(\w+)\s*\()`)
	comments   = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
)

func grpcLink(role Role, service, method string) Link {
	if method != "*" {
		method = strings.ToUpper(method[:1]) + method[1:]
	}
	return Link{Kind: GRPC, Role: role, Key: service + "/" + method, Rule: "grpc"}
}

// grpcLinks finds the clients and servers that are made from .proto files, by
// the names that the generators give to them.
func grpcLinks(f *source.File) []Link {
	low := strings.ToLower(f.Text)
	if !strings.Contains(low, "grpc") && !strings.Contains(f.Text, "pb.") {
		return nil
	}
	var out []Link
	fields := clientFields(f)
	add := func(l Link, line, symbol int) {
		l.Line = line
		if symbol >= 0 {
			l.Symbol = f.Symbols[symbol].Full
		}
		out = append(out, l)
	}
	for _, c := range f.Calls {
		// A server that is registered.
		if m := goServer.FindStringSubmatch(c.Name); m != nil && f.Lang == "go" && len(c.Args.List) == 2 {
			add(grpcLink(Provides, m[1], "*"), c.Line, c.Symbol)
		}
		if m := pyServer.FindStringSubmatch(c.Name); m != nil {
			add(grpcLink(Provides, m[1], "*"), c.Line, c.Symbol)
		}
		if c.Name == "addService" && len(c.Args.List) == 2 {
			if m := jsService.FindStringSubmatch(c.Args.List[0].Ident); m != nil {
				if fs := c.Args.List[1].Field; len(fs) > 0 {
					for name := range fs {
						if name != "" {
							add(grpcLink(Provides, m[1], name), c.Line, c.Symbol)
						}
					}
				} else {
					add(grpcLink(Provides, m[1], "*"), c.Line, c.Symbol)
				}
			}
		}
		// A method of a client.
		if c.Receiver == "" || c.Name == "" {
			continue
		}
		on := c.On
		if on < 0 {
			if v, ok := f.Lookup(c.Receiver, c.Symbol, c.At()); ok {
				on = v.Call
			}
		}
		s := client(f, fields, on, 0)
		if s == "" {
			_, last := cut(c.Receiver)
			s = fields[last]
		}
		if method := strings.TrimSuffix(c.Name, "Async"); s != "" && method != "" && !strings.HasPrefix(c.Name, "with") && !javaStub.MatchString(c.Name) {
			add(grpcLink(Uses, s, method), c.Line, c.Symbol)
		}
	}
	// A class that extends the generated one.
	for i, s := range f.Symbols {
		if s.Kind != source.Class || f.Lang == "go" {
			continue
		}
		_, after, _ := strings.Cut(s.Signature, s.Name)
		m := baseClass.FindStringSubmatch(after)
		if m == nil || f.Lang == "csharp" && !strings.Contains(after, m[1]+"."+m[1]+"Base") {
			continue
		}
		for j, x := range f.Symbols {
			if x.Parent == i && x.Kind == source.Method && x.Name != s.Name && !strings.HasPrefix(x.Name, "_") &&
				(f.Lang != "csharp" || strings.Contains(x.Signature, "override ")) { // the others are its own
				add(grpcLink(Provides, m[1], x.Name), x.Start, j)
			}
		}
	}
	return out
}

// client is the name of the service if a call makes a client of one.
func client(f *source.File, fields map[string]string, call, depth int) string {
	if call < 0 || depth > 3 {
		return ""
	}
	c := f.Calls[call]
	switch f.Lang {
	case "go":
		if m := goClient.FindStringSubmatch(c.Name); m != nil && len(c.Args.List) == 1 {
			return m[1]
		}
	case "python":
		if m := pyStub.FindStringSubmatch(c.Name); m != nil {
			return m[1]
		}
	case "java":
		if javaStub.MatchString(c.Name) {
			_, last := cut(c.Receiver)
			return strings.TrimSuffix(last, "Grpc")
		}
		if strings.HasPrefix(c.Name, "with") { // stub.withDeadlineAfter(…)
			on := c.On
			if v, ok := f.Lookup(c.Receiver, c.Symbol, c.At()); on < 0 && ok {
				on = v.Call
			}
			if on < 0 {
				_, last := cut(c.Receiver)
				return fields[last]
			}
			return client(f, fields, on, depth+1)
		}
	case "csharp":
		if m := netClient.FindStringSubmatch(c.Name); m != nil && strings.Contains(f.Text, m[1]+"."+m[1]+"Client") {
			return m[1]
		}
	case "javascript", "typescript":
		if len(c.Args.List) >= 2 && c.Args.List[1].Call >= 0 && strings.Contains(strings.ToLower(f.Calls[c.Args.List[1].Call].Name), "insecure") {
			return strings.TrimSuffix(c.Name, "Client")
		}
	}
	return ""
}

var types = map[string]*regexp.Regexp{
	"go":     regexp.MustCompile(`(\w+)\s+\w+\.(\w+)Client\b`),
	"java":   regexp.MustCompile(`\b(\w+?)(?:BlockingV2|Blocking|Future|Async)?Stub\s+(\w+)`),
	"csharp": regexp.MustCompile(`(\w+)\.(\w+)Client\s+(\w+)`),
}

var netAlias = regexp.MustCompile(`\busing\s+(\w+)\s*=\s*(?:[\w:]+\.)*(\w+)\.(\w+)Client\s*;`)

// clientFields are the services of the fields and parameters whose type is a
// client, by their names. If a name is there twice, the first one counts.
func clientFields(f *source.File) map[string]string {
	out := map[string]string{}
	re := types[f.Lang]
	if re == nil {
		return out
	}
	if f.Lang == "csharp" { // using BasketClient = Shop.Basket.BasketClient;
		for _, a := range netAlias.FindAllStringSubmatch(f.Text, -1) {
			if a[2] != a[3] {
				continue
			}
			for _, m := range regexp.MustCompile(`\b`+a[1]+`\s+(\w+)\s*[;,)=]`).FindAllStringSubmatch(f.Text, -1) {
				out[m[1]] = a[2]
			}
		}
	}
	for _, m := range re.FindAllStringSubmatch(f.Text, -1) {
		name, service := m[1], m[2] // Go
		switch f.Lang {
		case "java":
			name, service = m[2], m[1]
		case "csharp":
			if m[1] != m[2] {
				continue
			}
			name = m[3]
		}
		if _, ok := out[name]; !ok {
			out[name] = service
		}
	}
	return out
}

// Proto reads the methods of a .proto file.
func Proto(text string) []Link {
	// Comments become spaces, so that the lines stay as they are.
	text = comments.ReplaceAllStringFunc(text, func(s string) string { return strings.Repeat("\n", strings.Count(s, "\n")) })
	var out []Link
	service := ""
	for _, m := range protoPlace.FindAllStringSubmatchIndex(text, -1) {
		if m[2] >= 0 {
			service = text[m[2]:m[3]]
			continue
		}
		if service != "" {
			l := grpcLink(Declares, service, text[m[4]:m[5]])
			l.Line, l.Rule = 1+strings.Count(text[:m[4]], "\n"), "proto"
			out = append(out, l)
		}
	}
	return out
}
