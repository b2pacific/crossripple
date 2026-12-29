package document

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/b2pacific/crossripple/internal/contract"
)

// A Mention is a place where a text names something that code can have.
type Mention struct {
	// Kind is contract.HTTP, or Name for a function, a topic or a gRPC method.
	Kind   string
	Key    string // of a Name in small letters
	Method string
	Path   string
	Line   int
}

// Name is the kind of a mention that is only a name.
const Name = "name"

var (
	endpoint = regexp.MustCompile("\\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)[ \t`*|:]+((?:https?://[^\\s/`|]+)?/[^\\s`|\"'<>,;]*(?:<[^<>\\s]*>[^\\s`|\"'<>,;]*)*)")
	quoted   = regexp.MustCompile("`([^`\n]+)`")
	token    = regexp.MustCompile(`[\p{L}_][\p{L}\p{N}_]*(?:[./:-]+[\p{L}\p{N}_]+)*`)
)

// Mentions finds what a text names. Most of it exists nowhere, which shows only
// when it is compared with the code.
func Mentions(text string) []Mention {
	var out []Mention
	type key struct{ kind, key string }
	seen := map[key]bool{}
	add := func(m Mention) {
		if k := (key{m.Kind, m.Key}); !seen[k] && len(m.Key) < 200 {
			seen[k] = true
			out = append(out, m)
		}
	}
	address := func(method, raw string, line int) {
		path, _, _, ok := contract.Path(strings.TrimRight(raw, ".:)*_"))
		if ok && path != "/" {
			add(Mention{Kind: contract.HTTP, Key: method + " " + path, Method: method, Path: path, Line: line})
		}
	}
	i := 0
	for l := range strings.SplitSeq(text, "\n") {
		i++
		for _, m := range endpoint.FindAllStringSubmatch(l, -1) {
			address(m[1], m[2], i)
		}
		l = endpoint.ReplaceAllString(l, " ") // {orderId} is not a name
		for _, m := range quoted.FindAllStringSubmatch(l, -1) {
			s := strings.TrimSpace(m[1])
			if strings.HasPrefix(s, "/") && !strings.Contains(s, " ") {
				address("ANY", s, i)
				l = strings.ReplaceAll(l, m[0], " ")
				continue
			}
			s, _, _ = strings.Cut(s, "(")
			if token.FindString(s) == s && len(s) > 2 {
				add(Mention{Kind: Name, Key: strings.ToLower(s), Line: i})
			}
		}
		for _, s := range token.FindAllString(l, -1) {
			if special(s) && !strings.Contains(s, "://") {
				add(Mention{Kind: Name, Key: strings.ToLower(s), Line: i})
			}
		}
	}
	return out
}

// special says whether a word looks like a name in code: createOrder,
// check_stock, order-paid, Cart/GetCart. Office files do not mark these.
func special(s string) bool {
	if strings.ContainsAny(strings.Trim(s, "_"), "_./:-") {
		return true
	}
	small := false
	for _, r := range s {
		if small && unicode.IsUpper(r) {
			return true
		}
		small = unicode.IsLower(r)
	}
	return false
}
