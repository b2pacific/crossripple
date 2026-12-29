package document

import (
	"regexp"
	"strings"
)

// Ref is the kind of a mention that names an issue, a pull request or a page.
// Its key is one of these, in small letters: pay-12, acme/orders#12,
// confluence:123, notion:0123456789abcdef0123456789abcdef, drive:ID for a file in
// Google Drive, slack:c123:1700000000.000100 for a thread in Slack, or commit:
// with its whole number.
const Ref = "ref"

var (
	ticket   = regexp.MustCompile(`\b([A-Z][A-Z0-9_]+)-[1-9][0-9]*\b`)
	numbered = regexp.MustCompile(`(?:^|[\s(\[,;:])#([1-9][0-9]*)\b`)
	foreign  = regexp.MustCompile(`\b([\w-]+/[\w.-]+)#([1-9][0-9]*)\b`)
	onGitHub = regexp.MustCompile(`//[^/\s]+/([\w-]+/[\w.-]+)/(?:issues|pull)/([1-9][0-9]*)\b`)
	inWiki   = regexp.MustCompile(`/wiki/(?:spaces/[^/\s]+/(?:pages|blog/\d{4}/\d\d/\d\d)/(?:edit-v2/)?|pages/viewpage\.action\?pageId=)([0-9]+)\b`)
	changed  = regexp.MustCompile(`/commit/([0-9a-f]{40})\b`)
	inSlack  = regexp.MustCompile(`/archives/([A-Z0-9]+)/p(\d{10})(\d{6})\b(?:\?thread_ts=(\d{10}\.\d{6})\b)?`)
	inDrive  = regexp.MustCompile(`\b(?:docs|drive)\.google\.com/(?:[^\s"'<>()]*?/d/|open\?id=)([A-Za-z0-9_-]{20,})`)
	inNotion = regexp.MustCompile(`\bnotion\.(?:so|site|com)/[^\s"'<>()\[\]]*?([0-9a-f]{32})\b`)
)

// standards look like the key of an issue in Jira, and are everywhere.
var standards = map[string]bool{"UTF": true, "SHA": true, "ISO": true, "RFC": true, "AES": true, "MD": true, "CVE": true, "HTTP": true, "TLS": true, "RSA": true, "HMAC": true, "UCS": true}

// mostRefs keeps a file with data from filling the index.
const mostRefs = 300

// Refs finds the issues, pull requests and pages that a text names. A number
// such as #12 is one of the repository home, which is OWNER/NAME or "".
func Refs(text, home string) []Mention {
	var out []Mention
	seen := map[string]bool{}
	i := 0
	add := func(key string) {
		if key = strings.ToLower(key); !seen[key] && len(key) < 200 && len(out) < mostRefs {
			seen[key] = true
			out = append(out, Mention{Kind: Ref, Key: key, Line: i})
		}
	}
	for l := range strings.SplitSeq(text, "\n") {
		i++
		for _, m := range ticket.FindAllStringSubmatch(l, -1) {
			if !standards[m[1]] {
				add(m[0])
			}
		}
		if strings.Contains(l, "#") {
			for _, m := range foreign.FindAllStringSubmatch(l, -1) {
				add(m[1] + "#" + m[2])
			}
			if home != "" {
				for _, m := range numbered.FindAllStringSubmatch(l, -1) {
					add(home + "#" + m[1])
				}
			}
		}
		if !strings.Contains(l, "/") {
			continue
		}
		for _, m := range onGitHub.FindAllStringSubmatch(l, -1) {
			add(m[1] + "#" + m[2])
		}
		for _, m := range inWiki.FindAllStringSubmatch(l, -1) {
			add("confluence:" + m[1])
		}
		for _, m := range changed.FindAllStringSubmatch(l, -1) {
			add("commit:" + m[1])
		}
		for _, m := range inSlack.FindAllStringSubmatch(l, -1) {
			at := m[2] + "." + m[3]
			if m[4] != "" { // a reply, and the thread is what we know
				at = m[4]
			}
			add("slack:" + m[1] + ":" + at)
		}
		for _, m := range inDrive.FindAllStringSubmatch(l, -1) {
			add("drive:" + m[1])
		}
		for _, m := range inNotion.FindAllStringSubmatch(l, -1) {
			add("notion:" + m[1])
		}
	}
	return out
}
