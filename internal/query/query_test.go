package query_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func steps(im *query.Impact) string {
	var out []string
	for _, s := range im.Steps {
		out = append(out, fmt.Sprintf("%d %s/%s", s.Depth, s.Repo, s.Symbol))
	}
	return strings.Join(out, ", ") + " | " + strings.Join(im.Services, " ")
}

func TestShop(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	all := query.Reader{Store: s}
	ctx := t.Context()

	for what, want := range map[string]string{
		"quantity":        "0 stock/quantity, 1 stock/loadItem, 2 stock/showItem, 3 orders/check_stock, 4 orders/create_order, 5 web/placeOrder, 5 web/listen, 6 web/checkout | orders web",
		"GET /items/{id}": "0 stock/showItem, 1 orders/check_stock, 2 orders/create_order, 3 web/placeOrder, 3 web/listen, 4 web/checkout | orders web",
		"/items/42":       "0 stock/showItem, 1 orders/check_stock, 2 orders/create_order, 3 web/placeOrder, 3 web/listen, 4 web/checkout | orders web",
		"order-created":   "0 orders/create_order, 1 web/listen | web",
		"nobody":          "0 stock/nobody | ",
	} {
		im, err := all.Impact(ctx, "", what)
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if got := steps(im); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	if _, err := all.Impact(ctx, "", "noSuchThing"); !errors.Is(err, store.ErrNotFound) {
		t.Error(err)
	}
	g, err := all.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Lost) != 1 || g.Lost[0].Symbol != "lost" {
		t.Errorf("lost: %+v", g.Lost)
	}
	if len(g.Unused) != 1 || g.Unused[0].Key != "GET /unused" {
		t.Errorf("unused: %+v", g.Unused)
	}
	if e, _ := json.Marshal(g.Services()); !strings.HasPrefix(string(e), `[{"from":"orders","from_repo":"orders","to":"stock","to_repo":"stock","kind":"http","keys":["GET /items/{}"],"sure":1},{"from":"web","from_repo":"web","to":"orders","to_repo":"orders","kind":"http"`) {
		t.Errorf("%s", e)
	}

	for q, want := range map[string]string{
		"where do we read the quantity in the warehouse?": "loadItem",
		"checkStock":   "check_stock",
		"check_stock":  "check_stock",
		"place order":  "placeOrder",
		"web checkout": "checkout",
	} {
		hits, semantic, err := all.Search(ctx, q, 3)
		if err != nil || semantic || len(hits) == 0 || hits[0].Title != want {
			t.Errorf("%s: %+v %v", q, hits, err)
		}
	}
	for _, q := range []string{"the of", "'); --", "a:* & !b | <->", "\\"} {
		if _, _, err := all.Search(ctx, q, 3); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
}

// Who may see one repository must not learn anything about another.
func TestAccess(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	ctx := t.Context()
	web := query.Reader{Store: s, Repos: []string{"web"}}
	for name, q := range map[string]query.Reader{"web": web, "web and orders": web.Within([]string{"web", "orders"}), "only orders": web.Within([]string{"orders"}), "none": {Store: s, Repos: []string{}}} {
		hits, _, err := q.Search(ctx, "check_stock order create stock items", 50)
		if err != nil {
			t.Fatal(err)
		}
		g, err := q.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		repos, err := s.Repos(ctx, q.Repos)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal([]any{hits, g, repos})
		if strings.Contains(string(b), `"orders"`) || strings.Contains(string(b), `"stock"`) {
			t.Errorf("%s sees too much: %s", name, b)
		}
		if ss, err := q.Symbols(ctx, "", "check_stock"); err != nil || len(ss) > 0 {
			t.Errorf("%s: %v %v", name, ss, err)
		}
		if _, err := q.Impact(ctx, "", "check_stock"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
		if _, _, _, _, err := q.Read(ctx, "orders", "app.py", 0, 0); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRead(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	q := query.Reader{Store: s}
	text, from, to, all, err := q.Read(t.Context(), "orders", "app.py", 2, 4)
	if err != nil || text != "import httpx\nfrom kafka import KafkaProducer\napp = FastAPI()" || from != 2 || to != 4 || all != 15 {
		t.Errorf("%q %d %d %d %v", text, from, to, all, err)
	}
	for _, p := range []string{"../app.py", "/etc/passwd", "../../../../etc/passwd", "no.py"} {
		if _, _, _, _, err := q.Read(t.Context(), "orders", p, 0, 0); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, _, _, _, err := q.Read(t.Context(), "orders", "app.py", 100, 200); err == nil {
		t.Error("lines that are not there")
	}
}

func TestVectors(t *testing.T) {
	s := storetest.Open(t)
	storetest.Shop(t, s)
	asked := 0
	down := false
	// A model for which only the word "nobody" and the question are alike.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		var in struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		var data []map[string]any
		for i := len(in.Input) - 1; i >= 0; i-- { // the order must not matter
			asked++
			v := []float32{0, 2, 0}
			if strings.Contains(in.Input[i], "nobody(") || strings.Contains(in.Input[i], "zzz") {
				v = []float32{3, 0, 0}
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	c := embed.New(srv.URL, "m", "")
	n, err := embed.Fill(t.Context(), s, c, nil)
	if err != nil || n == 0 || n != asked {
		t.Fatal(n, asked, err)
	}
	if n, err := embed.Fill(t.Context(), s, c, nil); n != 0 || err != nil {
		t.Error("all are done", n, err)
	}
	q := query.Reader{Store: s, Embed: c}
	hits, semantic, err := q.Search(t.Context(), "zzz", 1)
	if err != nil || !semantic || len(hits) != 1 || hits[0].Title != "nobody" {
		t.Errorf("%+v %v %v", hits, semantic, err)
	}
	q.Repos = []string{"web"}
	hits, _, err = q.Search(t.Context(), "zzz", 50)
	if err != nil {
		t.Error(err)
	}
	for _, h := range hits {
		if h.Repo != "web" {
			t.Errorf("%+v", h)
		}
	}
	down = true
	if hits, semantic, err := q.Search(t.Context(), "checkout", 1); err != nil || semantic || len(hits) != 1 {
		t.Error("the words are enough", hits, err)
	}
}
