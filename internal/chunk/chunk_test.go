package chunk

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/b2pacific/crossripple/internal/source"
)

func show(cs []Chunk) string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%d-%d %s: %s", c.Start, c.End, c.Title, strings.Join(strings.Fields(c.Text), " ")))
	}
	return strings.Join(out, "\n")
}

func TestFile(t *testing.T) {
	java := "import java.util.List;\n\nclass Cart {\n  private final Store store;\n\n  /** Adds one.\n   */\n  void add() {\n    a();\n  }\n}\n"
	if got, want := show(File("A.java", java, source.Parse("A.java", []byte(java)))), `6-10 Cart.add: /** Adds one. */ void add() { a(); }
1-1 : import java.util.List;
3-4 Cart: class Cart { private final Store store;`; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	md := "intro\n# A\none\n```\n# no\n```\n## B\ntwo\n# C\nthree"
	if got, want := show(File("a.md", md, nil)), "1-1 : intro\n2-6 A: # A one ``` # no ```\n7-8 A > B: ## B two\n9-10 C: # C three"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	if got := show(File("a.sql", "select 1", nil)); got != "1-1 : select 1" {
		t.Error(got)
	}
}

func TestNoPieceIsTooLarge(t *testing.T) {
	for _, s := range []string{strings.Repeat("“é”", 50000), strings.Repeat("a line of text\n", 5000), strings.Repeat("x", Most), "\n\n" + strings.Repeat("y", 3*Most) + "\nend"} {
		var all strings.Builder
		last := 0
		for _, c := range pieces(s, 1, "", -1) {
			if len(c.Text) > Most || !utf8.ValidString(c.Text) || c.End < c.Start || c.Start < last {
				t.Fatalf("%d bytes, lines %d-%d", len(c.Text), c.Start, c.End)
			}
			last = c.Start
			all.WriteString(c.Text)
		}
		if strings.ReplaceAll(all.String(), "\n", "") != strings.ReplaceAll(s, "\n", "") {
			t.Error("something is lost")
		}
	}
}

func TestWords(t *testing.T) {
	if got := strings.Join(Words("getUserByID(HTTPServer, order_id) 42"), " "); got != "getuserbyid get user by id httpserver http server order id 42" {
		t.Error(got)
	}
	if !Noise(strings.Repeat("QUJD", 100)) || Noise(strings.Repeat("some words ", 100)) {
		t.Error("noise")
	}
}
