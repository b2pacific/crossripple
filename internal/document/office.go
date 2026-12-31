package document

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// unpacked is the most that a part of an Office file can have. A small file can
// be made to unpack into many gigabytes.
const unpacked = 100 << 20

var errOffice = errors.New("it is damaged, or it needs a password")

type archive map[string]*zip.File

func unzip(b []byte) (archive, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errOffice // with a password, it is no zip file
	}
	a := archive{}
	for _, f := range z.File {
		a[f.Name] = f
	}
	return a, nil
}

// walk reads the XML of a part. Parts that are not there are empty.
func (a archive) walk(name string, start func(xml.StartElement), end, text func(string)) error {
	f := a[name]
	if f == nil {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close() //nolint:errcheck // only read
	limited := &io.LimitedReader{R: r, N: unpacked}
	d := xml.NewDecoder(limited)
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if limited.N <= 0 {
			return errors.New("it is too large when unpacked")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		switch t := t.(type) {
		case xml.StartElement:
			// The same content for old programs, a second time.
			if t.Name.Local == "Fallback" {
				if err := d.Skip(); err != nil {
					return err
				}
				continue
			}
			start(t)
		case xml.EndElement:
			end(t.Name.Local)
		case xml.CharData:
			text(string(t))
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func nothing(string) {}

// word reads a .docx file.
func word(b []byte) (string, error) {
	a, err := unzip(b)
	if err != nil {
		return "", err
	}
	if a["word/document.xml"] == nil {
		return "", errOffice
	}
	// The name of a style is English in every language, but its id is not.
	levels := map[string]int{}
	id := ""
	if err := a.walk("word/styles.xml", func(e xml.StartElement) {
		switch e.Name.Local {
		case "style":
			id = attr(e, "styleId")
		case "name":
			name := strings.ToLower(attr(e, "val"))
			if name == "title" {
				levels[id] = 1
			} else if n, err := strconv.Atoi(strings.TrimPrefix(name, "heading ")); err == nil && strings.HasPrefix(name, "heading ") {
				levels[id] = n
			}
		}
	}, nothing, nothing); err != nil {
		return "", err
	}
	var out, p strings.Builder
	var cells []string
	level, item, tables, inText := 0, false, 0, false
	// A box with text is inside of a paragraph, and has paragraphs of its own.
	type paragraph struct {
		text  string
		level int
		item  bool
	}
	var around []paragraph
	err = a.walk("word/document.xml", func(e xml.StartElement) {
		switch e.Name.Local {
		case "tbl":
			tables++
		case "tr":
			if tables == 1 {
				cells = nil
			}
		case "tc":
			if tables == 1 {
				cells = append(cells, "")
			}
		case "txbxContent":
			around = append(around, paragraph{p.String(), level, item})
		case "p":
			p.Reset()
			level, item = 0, false
		case "pStyle":
			level = levels[attr(e, "val")]
		case "numPr":
			item = true
		case "t":
			inText = true
		case "tab":
			p.WriteByte('\t')
		case "br", "cr":
			p.WriteByte('\n')
		}
	}, func(name string) {
		switch name {
		case "tbl":
			if tables--; tables == 0 {
				out.WriteByte('\n')
			}
		case "tr":
			if tables == 1 {
				out.WriteString(row(cells))
			}
		case "t":
			inText = false
		case "txbxContent":
			out := around[len(around)-1]
			around = around[:len(around)-1]
			p.Reset()
			p.WriteString(out.text)
			level, item = out.level, out.item
		case "p":
			text := strings.TrimSpace(p.String())
			p.Reset()
			switch {
			case text == "":
			case tables > 0 && len(cells) > 0:
				cells[len(cells)-1] += " " + text
			case level > 0:
				out.WriteString(title(level, text))
			case item:
				out.WriteString("- " + text + "\n")
			default:
				out.WriteString(text + "\n\n")
			}
		}
	}, func(s string) {
		if inText {
			p.WriteString(s)
		}
	})
	return out.String(), err
}

// parts reads which other parts a part names.
func (a archive) parts(name string) (map[string]string, map[string]string, error) {
	byID, byType := map[string]string{}, map[string]string{}
	err := a.walk(path.Join(path.Dir(name), "_rels", path.Base(name)+".rels"), func(e xml.StartElement) {
		if e.Name.Local != "Relationship" || attr(e, "TargetMode") == "External" {
			return
		}
		to := attr(e, "Target")
		if strings.HasPrefix(to, "/") {
			to = to[1:]
		} else {
			to = path.Join(path.Dir(name), to)
		}
		byID[attr(e, "Id")] = to
		byType[path.Base(attr(e, "Type"))] = to
	}, nothing, nothing)
	return byID, byType, err
}

// slides reads a .pptx file, with the notes of the speaker.
func slides(b []byte) (string, error) {
	a, err := unzip(b)
	if err != nil {
		return "", err
	}
	const main = "ppt/presentation.xml"
	if a[main] == nil {
		return "", errOffice
	}
	parts, _, err := a.parts(main)
	if err != nil {
		return "", err
	}
	var order []string
	if err := a.walk(main, func(e xml.StartElement) {
		if e.Name.Local != "sldId" {
			return
		}
		for _, x := range e.Attr { // it has an id of its own too
			if x.Name.Local == "id" && parts[x.Value] != "" {
				order = append(order, parts[x.Value])
			}
		}
	}, nothing, nothing); err != nil {
		return "", err
	}
	var out strings.Builder
	for i, s := range order {
		head, body, err := a.slide(s)
		if err != nil {
			return "", err
		}
		_, more, err := a.parts(s)
		if err != nil {
			return "", err
		}
		out.WriteString(title(1, strings.TrimSuffix(fmt.Sprintf("Slide %d: %s", i+1, oneLine(head)), ": ")) + body)
		if notes := more["notesSlide"]; notes != "" {
			if _, body, err = a.slide(notes); err != nil {
				return "", err
			}
			if strings.TrimSpace(body) != "" {
				out.WriteString("\nNotes: " + body)
			}
		}
	}
	return out.String(), nil
}

func (a archive) slide(name string) (head, body string, err error) {
	var out, p strings.Builder
	var cells []string
	kind, inText, table := "", false, false
	err = a.walk(name, func(e xml.StartElement) {
		switch e.Name.Local {
		case "sp":
			kind = ""
		case "ph":
			kind = attr(e, "type")
		case "tbl":
			table = true
		case "tr":
			cells = nil
		case "tc":
			cells = append(cells, "")
		case "t":
			inText = true
		case "br":
			p.WriteByte('\n')
		}
	}, func(end string) {
		switch end {
		case "t":
			inText = false
		case "sp":
			kind = ""
		case "tbl":
			table = false
		case "tr":
			out.WriteString(row(cells))
		case "p":
			text := strings.TrimSpace(p.String())
			p.Reset()
			switch {
			case text == "" || kind == "sldNum" || kind == "dt" || kind == "ftr":
			case table && len(cells) > 0:
				cells[len(cells)-1] += " " + text
			case kind == "title" || kind == "ctrTitle":
				head += " " + text
			default:
				out.WriteString(text + "\n")
			}
		}
	}, func(s string) {
		if inText {
			p.WriteString(s)
		}
	})
	return head, out.String(), err
}

// sheets reads an .xlsx file. The cells are as Excel shows them.
func sheets(b []byte) (string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(b), excelize.Options{UnzipSizeLimit: 4 * unpacked, UnzipXMLSizeLimit: 16 << 20})
	if err != nil {
		return "", fmt.Errorf("%w: %w", errOffice, err)
	}
	defer f.Close() //nolint:errcheck // only read
	var out strings.Builder
	for _, name := range f.GetSheetList() {
		rows, err := f.Rows(name)
		if err != nil {
			continue // a sheet with a chart only
		}
		var body strings.Builder
		for rows.Next() && out.Len()+body.Len() <= Most {
			cells, err := rows.Columns()
			if err != nil {
				_ = rows.Close()
				return "", err
			}
			body.WriteString(row(cells))
		}
		err = errors.Join(rows.Error(), rows.Close())
		if err != nil {
			return "", err
		}
		if body.Len() > 0 {
			out.WriteString(title(1, name) + body.String())
		}
	}
	return out.String(), nil
}
