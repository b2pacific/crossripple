package document

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// HTML gets the text of a page or a part of one, which is UTF-8.
func HTML(s string) (string, error) {
	text, err := page([]byte("<meta charset=utf-8>" + s))
	return tidy(text), err
}

// page reads HTML.
func page(b []byte) (string, error) {
	r, err := charset.NewReader(bytes.NewReader(b), "text/html")
	if err != nil {
		return "", err
	}
	root, err := html.Parse(r)
	if err != nil {
		return "", err
	}
	out := &strings.Builder{}
	var name string
	var h1, line bool // line: all of it goes on one line
	var visit func(n *html.Node, pre bool)
	inner := func(n *html.Node) string {
		all, was := out, line
		out, line = &strings.Builder{}, true
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, false)
		}
		s := out.String()
		out, line = all, was
		return s
	}
	visit = func(n *html.Node, pre bool) {
		if n.Type == html.TextNode {
			if pre {
				out.WriteString(n.Data)
				return
			}
			text := oneLine(n.Data)
			if text == "" {
				if n.Data != "" && (n.Parent == nil || n.Parent.DataAtom != atom.Li || !first(n)) {
					out.WriteByte(' ')
				}
				return
			}
			if strings.TrimLeft(n.Data, " \t\r\n") != n.Data {
				text = " " + text
			}
			if strings.TrimRight(n.Data, " \t\r\n") != n.Data {
				text += " "
			}
			out.WriteString(text)
			return
		}
		block := false
		switch n.DataAtom {
		case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Nav, atom.Svg, atom.Iframe:
			return
		case atom.Title:
			name = oneLine(inner(n))
			return
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			h1 = h1 || n.DataAtom == atom.H1
			out.WriteString(title(int(n.Data[1]-'0'), inner(n)))
			return
		case atom.Tr:
			var cells []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom == atom.Td || c.DataAtom == atom.Th {
					cells = append(cells, inner(c))
				}
			}
			out.WriteString("\n" + strings.TrimSuffix(row(cells), "\n"))
			return
		case atom.Br:
			out.WriteByte('\n')
		case atom.Li:
			out.WriteString("\n- ")
		case atom.Pre:
			pre, block = true, true
			if code := inner(n); !line && !strings.Contains(code, "```") {
				// Else a comment in a script is taken for a heading.
				out.WriteString("\n```")
				defer out.WriteString("```\n")
			}
		case atom.P, atom.Div, atom.Ul, atom.Ol, atom.Table, atom.Section, atom.Article, atom.Blockquote, atom.Dt, atom.Dd:
			// The first paragraph of a point stands beside its dash.
			block = n.DataAtom != atom.P || n.Parent == nil || n.Parent.DataAtom != atom.Li || !first(n)
		}
		if block {
			out.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, pre)
		}
		if block {
			out.WriteByte('\n')
		}
	}
	visit(root, false)
	text := out.String()
	if !h1 {
		text = title(1, name) + text
	}
	return text, nil
}

// first says whether nothing but space is before n.
func first(n *html.Node) bool {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type != html.TextNode || strings.TrimSpace(p.Data) != "" {
			return false
		}
	}
	return true
}

// letter reads a mail. Its attachments are only named.
func letter(b []byte) (string, error) {
	m, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		return "", errors.New("it is not a mail")
	}
	words := mime.WordDecoder{CharsetReader: func(set string, in io.Reader) (io.Reader, error) { return charset.NewReaderLabel(set, in) }}
	head := func(name string) string {
		s, err := words.DecodeHeader(m.Header.Get(name))
		if err != nil {
			s = m.Header.Get(name)
		}
		return oneLine(s)
	}
	out := title(1, head("Subject"))
	for _, h := range []string{"From", "To", "Cc", "Date"} {
		if s := head(h); s != "" {
			out += h + ": " + s + "\n"
		}
	}
	plain, rich, files, err := body(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body, 0)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(plain) == "" && rich != "" {
		if plain, err = page([]byte(rich)); err != nil {
			return "", err
		}
	}
	out += "\n" + plain
	if len(files) > 0 {
		out += "\n\nAttached: " + strings.Join(files, ", ")
	}
	return out, nil
}

func body(kind, encoding string, r io.Reader, depth int) (plain, rich string, files []string, err error) {
	media, params, err := mime.ParseMediaType(kind)
	if err != nil {
		media = "text/plain"
	}
	if strings.HasPrefix(media, "multipart/") {
		if depth > 10 {
			return "", "", nil, errors.New("it has too many parts in each other")
		}
		parts := multipart.NewReader(r, params["boundary"])
		for {
			p, err := parts.NextRawPart()
			if errors.Is(err, io.EOF) {
				return plain, rich, files, nil
			}
			if err != nil {
				return "", "", nil, err
			}
			if name := p.FileName(); name != "" {
				if d, err := new(mime.WordDecoder).DecodeHeader(name); err == nil {
					name = d
				}
				files = append(files, oneLine(name))
				continue
			}
			a, b, fs, err := body(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p, depth+1)
			if err != nil {
				return "", "", nil, err
			}
			plain, rich, files = plain+a, rich+b, slices.Concat(files, fs)
		}
	}
	if media != "text/plain" && media != "text/html" {
		return "", "", nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	if set := params["charset"]; set != "" {
		if d, err := charset.NewReaderLabel(set, r); err == nil {
			r = d
		}
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return "", "", nil, err
	}
	if media == "text/html" {
		// It is UTF-8 now, whatever it says inside.
		return "", "<meta charset=utf-8>" + string(b), nil, nil
	}
	return string(b), "", nil, nil
}
