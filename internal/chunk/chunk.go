// Package chunk cuts files into the pieces that a search returns.
package chunk

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/b2pacific/crossripple/internal/source"
)

// Most is the largest size of a piece in bytes. No piece is larger, however
// long the lines are: files made by other programs can have one line of
// hundreds of kilobytes.
const Most = 6000

// A Chunk is a piece of a file.
type Chunk struct {
	Symbol     int // or -1
	Title      string
	Start, End int
	Text       string
}

// File cuts a file. Code is cut at its symbols, and text at its headings.
func File(path, text string, f *source.File) []Chunk {
	switch {
	case f != nil && len(f.Symbols) > 0:
		return code(text, f)
	case Prose(path):
		return Document(text)
	}
	return pieces(text, 1, "", -1)
}

// Prose says whether a file is written for people.
func Prose(path string) bool {
	switch filepath.Base(path) {
	case "requirements.txt", "CMakeLists.txt", "robots.txt":
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".mdx", ".rst", ".adoc", ".txt":
		return true
	}
	return false
}

func code(text string, f *source.File) []Chunk {
	var out []Chunk
	// Lines that are in no function: imports, fields, constants. They belong to
	// the class around them.
	covered := make([]int, strings.Count(text, "\n")+2)
	for i := range covered {
		covered[i] = -1
	}
	leaf := func(i int) bool {
		if f.Symbols[i].Kind != source.Class {
			// A function in a function is a part of it.
			p := f.Symbols[i].Parent
			return p < 0 || f.Symbols[p].Kind == source.Class
		}
		return false
	}
	for i, s := range f.Symbols {
		if s.Kind == source.Class {
			for l := s.Start; l <= s.End && l < len(covered); l++ {
				covered[l] = i
			}
		}
	}
	lines := strings.Split(text, "\n")
	for i, s := range f.Symbols {
		if leaf(i) {
			for l := s.Start; l <= s.End && l < len(covered); l++ {
				covered[l] = -2 - i
			}
			// The comment above says in words what the function does.
			first := s.Start
			for first > 1 && covered[first-1] >= -1 && comment(lines[first-2]) {
				first--
				covered[first] = -2 - i
			}
			body := text[s.From:s.To]
			if first < s.Start {
				body = strings.Join(lines[first-1:s.Start-1], "\n") + "\n" + body
			}
			out = append(out, pieces(body, first, s.Full, i)...)
		}
	}
	for l := 1; l <= len(lines); {
		who := covered[l]
		end := l
		for end < len(lines) && covered[end+1] == who {
			end++
		}
		if who >= -1 {
			title := ""
			if who >= 0 {
				title = f.Symbols[who].Full
			}
			if part := strings.Join(lines[l-1:end], "\n"); worth(part) {
				out = append(out, pieces(part, l, title, who)...)
			}
		}
		l = end + 1
	}
	return out
}

func comment(line string) bool {
	line = strings.TrimSpace(line)
	for _, p := range []string{"//", "/*", "*", "# "} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// worth says whether a part has more than brackets.
func worth(s string) bool {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n >= 12
}

var heading = regexp.MustCompile(`^(#{1,6})\s+(\S.*)$`)

// Document cuts a text at its headings.
func Document(text string) []Chunk {
	var out []Chunk
	var path []string
	lines := strings.Split(text, "\n")
	start, fence := 0, false
	flush := func(end int) {
		if part := strings.Join(lines[start:end], "\n"); strings.TrimSpace(part) != "" {
			out = append(out, pieces(part, start+1, strings.Join(path, " > "), -1)...)
		}
		start = end
	}
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		m := heading.FindStringSubmatch(l)
		if m == nil || fence {
			continue
		}
		flush(i)
		path = append(path[:min(len(path), len(m[1])-1)], strings.TrimSpace(m[2]))
	}
	flush(len(lines))
	return out
}

// pieces cuts a text at the ends of lines if it is too long, and inside of a
// line if there is no other way.
func pieces(text string, start int, title string, symbol int) []Chunk {
	var out []Chunk
	at := start
	for text != "" {
		n := len(text)
		if n > Most {
			n = Most
			if i := strings.LastIndexByte(text[:n], '\n'); i > 0 {
				n = i + 1
			} else {
				for n > 0 && !utf8.RuneStart(text[n]) {
					n--
				}
			}
		}
		part := text[:n]
		text = text[n:]
		c := Chunk{Symbol: symbol, Title: title, Start: at, Text: strings.TrimRight(part, "\n")}
		c.End = at + strings.Count(c.Text, "\n")
		at += strings.Count(part, "\n")
		if strings.TrimSpace(c.Text) != "" {
			out = append(out, c)
		}
	}
	return out
}

// Noise says whether a text has no words that an embedding could use, such as
// an image in base64. A model needs very long for these.
func Noise(s string) bool {
	run := 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			run = 0
		} else if run++; run > 300 {
			return true
		}
	}
	return false
}

var word = regexp.MustCompile(`[\p{L}\p{N}]+`)

// Words are the words of a text, for a search. Names are there as a whole and
// in parts: getUserById is also get, user, by and id.
func Words(s string) []string {
	var out []string
	for _, w := range word.FindAllString(s, -1) {
		if len(w) > 60 {
			continue
		}
		parts := split(w)
		if len(parts) > 1 {
			out = append(out, strings.ToLower(w))
		}
		for _, p := range parts {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
}

func split(w string) []string {
	rs := []rune(w)
	var out []string
	start := 0
	for i := 1; i < len(rs); i++ {
		lower := unicode.IsLower(rs[i-1]) && unicode.IsUpper(rs[i])
		upper := unicode.IsUpper(rs[i-1]) && unicode.IsUpper(rs[i]) && i+1 < len(rs) && unicode.IsLower(rs[i+1])
		if lower || upper {
			out = append(out, string(rs[start:i]))
			start = i
		}
	}
	return append(out, string(rs[start:]))
}
