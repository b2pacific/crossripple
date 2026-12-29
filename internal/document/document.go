// Package document gets the text out of files that people write: PDF, Word,
// PowerPoint, Excel, HTML and mail. The text has headings as in Markdown, so it
// can be cut and shown like any other.
package document

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Large is the size from which documents are left out.
const Large = 50 << 20

// Most is the largest text that is taken from a document, in bytes.
const Most = 4 << 20

// ErrCut says that a document has more text than Most. The beginning is there.
var ErrCut = errors.New("only the beginning was read, as the text is very long")

var readers = map[string]func([]byte) (string, error){
	".pdf": pdf, ".docx": word, ".pptx": slides, ".xlsx": sheets, ".eml": letter,
}

func ext(p string) string { return strings.ToLower(path.Ext(p)) }

// Is says whether a file is a document that has to be converted.
func Is(p string) bool {
	return readers[ext(p)] != nil && !strings.HasPrefix(path.Base(p), "~$") // what Office has open
}

// IsPage says whether a file is HTML. In a repository that is a part of the
// program, and elsewhere it is a document.
func IsPage(p string) bool { return ext(p) == ".html" || ext(p) == ".htm" }

// Text converts a document. With ErrCut there is a text too.
func Text(p string, b []byte) (text string, err error) {
	// The files can come from anywhere. One that makes a library fail must not
	// stop the others.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("it is damaged: %v", r)
		}
	}()
	read := readers[ext(p)]
	if IsPage(p) {
		read = page
	}
	if read == nil {
		return "", errors.New("there is no reader for it")
	}
	if text, err = read(b); err != nil && !errors.Is(err, ErrCut) {
		return "", err
	}
	if text = tidy(text); text == "" {
		return "", errors.New("it has no text")
	}
	if len(text) > Most {
		n := Most
		for !utf8.RuneStart(text[n]) {
			n--
		}
		return text[:n], ErrCut
	}
	return text, err
}

var gaps = regexp.MustCompile(`\n{3,}`)

func tidy(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "", "\u00a0", " ", "\u00ad", "").Replace(strings.ToValidUTF8(s, ""))
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(gaps.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// oneLine is for headings and for the cells of tables.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func title(level int, s string) string {
	if s = oneLine(s); s == "" {
		return ""
	}
	return "\n\n" + strings.Repeat("#", min(max(level, 1), 6)) + " " + s + "\n\n"
}

// row writes the cells of a table. Empty ones at the end say nothing.
func row(cells []string) string {
	for i := range cells {
		cells[i] = oneLine(cells[i])
	}
	for len(cells) > 0 && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	if len(cells) == 0 {
		return ""
	}
	return strings.Join(cells, " | ") + "\n"
}
