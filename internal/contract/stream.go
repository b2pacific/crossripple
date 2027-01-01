package contract

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/b2pacific/crossripple/internal/source"
)

// Spring Cloud Stream has a name for each place where a program reads or writes,
// and the settings say which topic that is. So a topic is known only with both
// files. These are the methods of such links, whose kind is Stream and whose role is
// IsType. Key has the name.
const (
	Stream  = "stream"
	Binding = "binding" // in the settings; To has the topics
	Alias   = "alias"   // in the settings; To is another name for it
	Reads   = "reads"   // a function that gets the messages
	Writes  = "writes"  // a function that sends one
	ToRead  = "in"      // a method that gives the channel
	ToWrite = "out"
)

// Streamed is the rule of the links that are made of them.
const Streamed = "spring-stream"

var (
	streamTopic = regexp.MustCompile(`^spring\.cloud\.stream\.bindings\.(.+)\.destination$`)
	streamAlias = regexp.MustCompile(`^spring\.cloud\.stream\.function\.bindings\.(.+)$`)
	bridgeOf    = regexp.MustCompile(`\bStreamBridge\s+(\w+)`)
	bridge      = regexp.MustCompile(`(?i)bridge$`)
	ofFunction  = regexp.MustCompile(`^(\w+)-(in|out)-\d+$`)
)

// streamBindings reads the topics in the settings of a program.
func streamBindings(path, text string) []Link {
	if !strings.Contains(text, "stream") || !strings.Contains(text, "bindings") {
		return nil
	}
	var docs []*yaml.Node
	switch strings.ToLower(filepath.Ext(path)) {
	case ".properties":
		docs = properties(text)
	case ".yml", ".yaml":
		docs = documents(text)
	}
	var out []Link
	for _, d := range docs {
		flat(d, "", 0, func(key string, v *yaml.Node) {
			if m := streamAlias.FindStringSubmatch(key); m != nil && v.Value != "" {
				out = append(out, Link{Kind: Stream, Role: IsType, Key: m[1], Method: Alias, To: v.Value, Line: v.Line, Rule: "stream-binding"})
			}
			m := streamTopic.FindStringSubmatch(key)
			if m == nil {
				return
			}
			var topics []string
			for s := range strings.SplitSeq(usual(strings.TrimSpace(v.Value)), ",") {
				if l, ok := topicLink(Uses, strings.TrimSpace(s)); ok {
					topics = append(topics, l.Key)
				}
			}
			out = append(out, Link{Kind: Stream, Role: IsType, Key: m[1], Method: Binding, To: strings.Join(topics, ","), Line: v.Line, Rule: "stream-binding"})
		})
	}
	slices.SortStableFunc(out, func(a, b Link) int { return a.Line - b.Line })
	return out
}

// flat gives each value with its whole name, as keys can be together in YAML:
// "cloud.stream.bindings: …".
func flat(n *yaml.Node, key string, depth int, add func(string, *yaml.Node)) {
	if depth > 20 {
		return
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			flat(c, key, depth+1, add)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if key != "" {
				k = key + "." + k
			}
			flat(n.Content[i+1], k, depth+1, add)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			flat(c, key+"["+strconv.Itoa(i)+"]", depth+1, add)
		}
	case yaml.ScalarNode:
		add(key, n)
	}
}

// OfFunction gives the function that a name such as orders-in-0 stands for, and
// whether it reads or writes. Spring itself has the names input and output.
func OfFunction(binding string) (function string, role Role) {
	if m := ofFunction.FindStringSubmatch(binding); m != nil {
		if m[2] == ToRead {
			return m[1], Uses
		}
		return m[1], Provides
	}
	switch binding {
	case "input":
		return binding, Uses
	case "output":
		return binding, Provides
	}
	return "", ""
}

// streamCode finds where a program reads and writes with Spring Cloud Stream.
func streamCode(f *source.File) []Link {
	if f.Lang != "java" || !strings.Contains(f.Text, "springframework.cloud.stream") {
		return nil
	}
	var out []Link
	add := func(method string, v source.Value, symbol, at, line int) {
		name := ""
		if x := resolver(f, symbol, at)(v); x.Known {
			name = x.Text
		} else if owner, last := cut(v.Ident); last == "INPUT" || last == "OUTPUT" { // of Spring
			if _, owner = cut(owner); owner == "Sink" || owner == "Source" || owner == "Processor" {
				name = strings.ToLower(last)
			}
		}
		if name == "" || strings.Contains(name, "{}") {
			return
		}
		l := Link{Kind: Stream, Role: IsType, Key: name, Method: method, Line: line, Rule: "stream-code"}
		if symbol >= 0 {
			l.Symbol = f.Symbols[symbol].Full
		}
		out = append(out, l)
	}
	for i, s := range f.Symbols {
		if s.Kind == source.Class {
			continue
		}
		for _, a := range s.Annotations {
			_, name := cut(a.Name)
			method, where := "", []string{"0", "value"}
			switch name {
			case "StreamListener":
				method, where = Reads, []string{"0", "value", "target"}
			case "ServiceActivator":
				method, where = Reads, []string{"inputChannel"}
			case "SendTo":
				method = Writes
			case "InboundChannelAdapter":
				method, where = Writes, []string{"0", "value", "channel"}
			case "Input":
				method = ToRead
			case "Output":
				method = ToWrite
			default:
				continue
			}
			found := false
			for _, w := range where {
				v, ok := a.Args.Named[w]
				if w == "0" && len(a.Args.List) > 0 {
					v, ok = a.Args.List[0], true
				}
				if !ok {
					continue
				}
				found = true
				for _, x := range append(slices.Clone(v.List), v) {
					add(method, x, i, s.From, s.Start)
				}
			}
			if !found && (method == ToRead || method == ToWrite) {
				add(method, source.Value{Text: s.Name, Known: true}, i, s.From, s.Start)
			}
		}
	}
	ours := strings.Contains(f.Text, "stream.messaging.Source") || strings.Contains(f.Text, "stream.messaging.Processor") || strings.Contains(f.Text, "stream.messaging.*")
	bridges := map[string]bool{}
	for _, m := range bridgeOf.FindAllStringSubmatch(f.Text, -1) {
		bridges[m[1]] = true
	}
	for _, c := range f.Calls {
		switch {
		case c.Name == "send" && len(c.Args.List) > 1 && (bridge.MatchString(c.Receiver) || bridges[strings.TrimPrefix(c.Receiver, "this.")]):
			add(Writes, c.Args.List[0], c.Symbol, c.At(), c.Line)
		case c.Name == "output" && len(c.Args.List) == 0 && ours && ofSpring(f, c): // source.output().send(…)
			add(Writes, source.Value{Text: "output", Known: true}, c.Symbol, c.At(), c.Line)
		}
	}
	return out
}

// ofSpring tells if something is called on a Source or a Processor.
func ofSpring(f *source.File, c source.Call) bool {
	name := strings.TrimPrefix(c.Receiver, "this.")
	if name == "" {
		return false
	}
	if c.Symbol >= 0 {
		if t := Parameter(f.Symbols[c.Symbol].Signature, name); t != "" {
			return t == "Source" || t == "Processor"
		}
	}
	return regexp.MustCompile(`\b(?:Source|Processor)\s+` + regexp.QuoteMeta(name) + `\b`).MatchString(f.Text)
}

// Parameter gives the type that a function has for one of its parameters.
func Parameter(signature, name string) string {
	if name == "" {
		return ""
	}
	m := regexp.MustCompile(`([\w.]+)(?:<[^()]*>)?\s+` + regexp.QuoteMeta(name) + `\s*[,)]`).FindStringSubmatch(signature)
	if m == nil {
		return ""
	}
	return m[1]
}
