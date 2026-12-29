package query_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestDocuments(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"api.md":     "# API\n## Items\nAsk `GET /api/items/{itemId}` for one.\n",
		"events.eml": "Subject: Events\n\nEach purchase sends order-created to the web team.\n",
		"stock.html": "<h1>Stock</h1><p>The number comes from loadItem.</p>",
		"other.md":   "# Other\nPOST /items/{id} and `GET /items` and quantities and `quantity-of-all`.\n",
	})
	storetest.Index(t, s, "wiki", root)
	shelf := t.TempDir()
	storetest.Write(t, shelf, map[string]string{
		"s.go":      "package s\n\ntype Shelf struct{}\n\nfunc (s *Shelf) Search() {}\n\nfunc (s *Shelf) FindBook() {}\n",
		"README.md": "Use `search` first.\nOr FindBook.\n",
		"more.md":   "Shelf.Search is slow.\n",
	})
	storetest.Index(t, s, "shelf", shelf)
	all := query.Reader{Store: s}
	for what, want := range map[string]string{
		"GET /items/{id}": "wiki/api.md:3 API > Items: GET /items/{}",
		"order-created":   "wiki/events.eml:3 Events: order-created",
		// The endpoint that shows the function is spoken of too.
		"loadItem": "wiki/stock.html:3 Stock: loadItem, wiki/api.md:3 API > Items: GET /items/{}",
		"nobody":   "",
		// One word can mean anything, but not with its type.
		"Shelf.Search":   "shelf/more.md:1 : Shelf.Search",
		"Shelf.FindBook": "shelf/README.md:2 : Shelf.FindBook",
	} {
		im, err := all.Impact(t.Context(), "", what)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range im.Documents {
			got = append(got, fmt.Sprintf("%s/%s:%d %s: %s", d.Repo, d.Path, d.Line, d.Title, d.About))
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("%s: %s", what, s)
		}
	}
	// Who may not see the folder does not learn of it.
	im, err := all.Within([]string{"stock", "orders", "web"}).Impact(t.Context(), "", "GET /items/{id}")
	if err != nil || len(im.Documents) != 0 {
		t.Errorf("%+v %v", im, err)
	}
}
