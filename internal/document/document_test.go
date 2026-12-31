package document

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func pack(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// PDF makes a file with a line of text on each page.
func makePDF(pages ...string) []byte {
	var b bytes.Buffer
	var at []int
	obj := func(s string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), s)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	var kids string
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
	}
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, p := range pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		s := ""
		if p != "" {
			s = "BT /F1 12 Tf 50 700 Td (" + p + ") Tj ET"
		}
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s))
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes()
}

const (
	ns    = ` xmlns:w="w" xmlns:a="a" xmlns:p="p" xmlns:r="r" xmlns:mc="mc"`
	wordP = `<w:p><w:r><w:t>%s</w:t></w:r></w:p>`
)

func TestText(t *testing.T) {
	x := excelize.NewFile()
	for c, v := range map[string]any{"A1": "Tier", "B1": "Limit", "A2": "Gold", "B2": 0.25} {
		if err := x.SetCellValue("Sheet1", c, v); err != nil {
			t.Fatal(err)
		}
	}
	percent, err := x.NewStyle(&excelize.Style{NumFmt: 9})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.SetCellStyle("Sheet1", "B2", "B2", percent); err != nil {
		t.Fatal(err)
	}
	xlsx, err := x.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		file []byte
		want string
	}{
		{"a.pdf", makePDF("Refunds take 14 days.", "", "The end."), "# Page 1\n\nRefunds take 14 days.\n\n# Page 3\n\nThe end."},
		{"a.xlsx", xlsx.Bytes(), "# Sheet1\n\nTier | Limit\nGold | 25%"},
		{"a.DOCX", pack(t, map[string]string{
			"word/styles.xml": `<w:styles` + ns + `><w:style w:styleId="berschrift2"><w:name w:val="heading 2"/></w:style></w:styles>`,
			"word/document.xml": `<w:document` + ns + `><w:body><w:p><w:pPr><w:pStyle w:val="berschrift2"/></w:pPr><w:r><w:t>Refund </w:t></w:r><w:r><w:t>policy</w:t></w:r></w:p>` +
				fmt.Sprintf(wordP, "Within 14 days.") + `<w:p><w:r><w:delText>old</w:delText></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr/></w:pPr><w:r><w:t>One</w:t></w:r></w:p>` +
				`<mc:AlternateContent><mc:Choice>` + fmt.Sprintf(wordP, "Box") + `</mc:Choice><mc:Fallback>` + fmt.Sprintf(wordP, "Box") + `</mc:Fallback></mc:AlternateContent>` +
				`<w:tbl><w:tr><w:tc>` + fmt.Sprintf(wordP, "a") + fmt.Sprintf(wordP, "b") + `</w:tc><w:tc>` + fmt.Sprintf(wordP, "c") + `</w:tc></w:tr></w:tbl></w:body></w:document>`,
		}), "## Refund policy\n\nWithin 14 days.\n\n- One\nBox\n\na b | c"},
		{"a.pptx", pack(t, map[string]string{
			"ppt/presentation.xml":             `<p:presentation` + ns + `><p:sldIdLst><p:sldId id="256" r:id="r2"/><p:sldId id="257" r:id="r1"/></p:sldIdLst></p:presentation>`,
			"ppt/_rels/presentation.xml.rels":  `<R><Relationship Id="r1" Type="x/slide" Target="slides/slide1.xml"/><Relationship Id="r2" Type="x/slide" Target="/ppt/slides/slide2.xml"/></R>`,
			"ppt/slides/slide1.xml":            `<p:sld` + ns + `><p:sp><a:p><a:r><a:t>Last</a:t></a:r></a:p></p:sp></p:sld>`,
			"ppt/slides/slide2.xml":            `<p:sld` + ns + `><p:sp><p:ph type="title"/><a:p><a:r><a:t>Plan</a:t></a:r></a:p></p:sp><p:sp><a:p><a:r><a:t>Ship it</a:t></a:r></a:p></p:sp></p:sld>`,
			"ppt/slides/_rels/slide2.xml.rels": `<R><Relationship Id="r1" Type="x/notesSlide" Target="../notesSlides/n.xml"/></R>`,
			"ppt/notesSlides/n.xml":            `<p:notes` + ns + `><p:sp><a:p><a:r><a:t>Say why</a:t></a:r></a:p></p:sp><p:sp><p:ph type="sldNum"/><a:p><a:t>1</a:t></a:p></p:sp></p:notes>`,
		}), "# Slide 1: Plan\n\nShip it\n\nNotes: Say why\n\n# Slide 2\n\nLast"},
		{"a.html", []byte("<title>Runbook</title><nav>menu</nav><script>x()</script><p>Call\n <b>POST</b> <code>/refunds</code>.</p><ul><li>one<li>two</ul><table><tr><th>a<th>b<tr><td>1<td>2</table><pre>x\n  y</pre>"),
			"# Runbook\n\nCall POST /refunds.\n\n- one\n- two\n\na | b\n1 | 2\n\n```\nx\n  y\n```"},
		{"a.html", []byte("<ul><li> <p>one</p><p>more</p></li><li><p>two</p></li></ul>"), "- one\nmore\n\n- two"},
		{"a.html", []byte("<meta charset=windows-1252><h2>Caf\xe9</h2>"), "## Café"},
		{"a.eml", []byte("From: Ann <a@example.com>\r\nSubject: =?utf-8?q?Caf=C3=A9_plan?=\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: multipart/alternative; boundary=c\r\n\r\n--c\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nWe go with caf=E9.\r\n--c\r\nContent-Type: text/html\r\n\r\n<p>no</p>\r\n--c--\r\n--b\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=plan.pdf\r\n\r\nx\r\n--b--\r\n"),
			"# Café plan\n\nFrom: Ann <a@example.com>\n\nWe go with café.\n\nAttached: plan.pdf"},
		{"b.eml", []byte("Subject: x\nContent-Type: text/html; charset=utf-8\nContent-Transfer-Encoding: base64\n\nPHA+Y2Fmw6k8L3A+\n"), "# x\n\ncafé"},
	} {
		got, err := Text(tc.name, tc.file)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v\n%s\nwant\n%s", tc.name, err, got, tc.want)
		}
	}
}

func TestBad(t *testing.T) {
	for name, file := range map[string][]byte{
		"scan.pdf":    makePDF(""),
		"no.pdf":      []byte("%PDF-1.4 and nothing"),
		"empty.pdf":   nil,
		"old.docx":    []byte("\xd0\xcf\x11\xe0 this is how a file with a password begins"),
		"other.docx":  pack(t, map[string]string{"x": "y"}),
		"cut.docx":    pack(t, map[string]string{"word/document.xml": "<w:document><w:p>"}),
		"other.pptx":  pack(t, map[string]string{"x": "y"}),
		"no.xlsx":     []byte("no"),
		"no.eml":      []byte("no"),
		"unknown.xyz": []byte("x"),
	} {
		if text, err := Text(name, file); err == nil || text != "" {
			t.Errorf("%s: %q %v", name, text, err)
		}
	}
	if text, err := Text("a.html", []byte("<p>"+strings.Repeat("é", Most))); !errors.Is(err, ErrCut) || len(text) > Most || len(text) < Most-2 {
		t.Error(len(text), err)
	}
	if Is("a/~$open.docx") || !Is("a/b.PDF") || Is("a.html") {
		t.Error("the wrong files are documents")
	}
}

func TestMentions(t *testing.T) {
	var got []string
	for _, m := range Mentions("Use `GET /orders/{orderId}`, or POST https://shop.example/api/refunds?x=1.\nThen createOrder() sends order-paid, and `Paid` too.\nCall Cart/GetCart or `/items/:id`. The Order is a word; check_stock is not.\nGET /orders/<id> again. | DELETE | /carts/{id} |\nget /nothing and GET / and and/or") {
		got = append(got, fmt.Sprint(m.Line, " ", m.Key))
	}
	want := "1 GET /orders/{}, 1 POST /api/refunds, 2 paid, 2 createorder, 2 order-paid, 3 ANY /items/{}, 3 cart/getcart, 3 check_stock, 4 DELETE /carts/{}, 5 and/or"
	if s := strings.Join(got, ", "); s != want {
		t.Errorf("%s\nwant\n%s", s, want)
	}
}

// The text around a box belongs to the paragraph that the box is in.
func TestBox(t *testing.T) {
	doc := `<w:document` + ns + `><w:body><w:p><w:pPr><w:numPr/></w:pPr><w:r><w:t>Refunds take five days.</w:t></w:r><w:r><w:drawing><w:txbxContent>` +
		fmt.Sprintf(wordP, "In the box.") + `</w:txbxContent></w:drawing></w:r><w:r><w:t> Ask finance.</w:t></w:r></w:p></w:body></w:document>`
	got, err := Text("a.docx", pack(t, map[string]string{"word/document.xml": doc}))
	if want := "In the box.\n\n- Refunds take five days. Ask finance."; err != nil || got != want {
		t.Errorf("%q %v", got, err)
	}
}
