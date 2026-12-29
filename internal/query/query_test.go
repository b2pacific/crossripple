package query_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	down, slow := false, false
	// A model for which only the word "nobody" and the question are alike.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if slow {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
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
	down, slow, c.Wait = false, true, 50*time.Millisecond
	if hits, semantic, err := q.Search(t.Context(), "checkout", 1); err != nil || semantic || len(hits) != 1 {
		t.Error("a server that never answers must not stop the search", hits, err)
	}
}

// indexed reads repositories that are given by their files.
func indexed(t *testing.T, repos map[string]map[string]string) query.Reader {
	t.Helper()
	s := storetest.Open(t)
	for name, files := range repos {
		root := t.TempDir()
		storetest.Write(t, root, files)
		storetest.Index(t, s, name, root)
	}
	return query.Reader{Store: s}
}

func impact(t *testing.T, q query.Reader, what string) *query.Impact {
	t.Helper()
	im, err := q.Impact(t.Context(), "", what)
	if err != nil {
		t.Fatal(what, err)
	}
	return im
}

// goServer has endpoints, each with the name of its handler.
func goServer(routes ...string) string {
	out := "package main\n\nimport \"net/http\"\n\nfunc main() {\n"
	for i := 0; i < len(routes); i += 2 {
		out += fmt.Sprintf("\thttp.HandleFunc(%q, %s)\n", routes[i], routes[i+1])
	}
	return out + "}\n"
}

const handler = "\nfunc %s(w http.ResponseWriter, r *http.Request) { %s }\n"

// One function can answer more endpoints, and each of them has callers.
func TestOneHandler(t *testing.T) {
	q := indexed(t, map[string]map[string]string{
		"orders": {"main.go": goServer("GET /orders", "orders", "POST /orders", "orders") + fmt.Sprintf(handler, "orders", "")},
		"shop":   {"app.py": "import requests\n\ndef show():\n    requests.get('http://orders/orders')\n\ndef buy():\n    requests.post('http://orders/orders')\n"},
	})
	for what, want := range map[string]string{
		"/orders":      "0 orders/orders, 0 orders/orders, 1 shop/show, 1 shop/buy | shop",
		"POST /orders": "0 orders/orders, 1 shop/buy | shop",
	} {
		if got := steps(impact(t, q, what)); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
}

// A public address can look like the name of a service.
func TestPublicAddress(t *testing.T) {
	q := indexed(t, map[string]map[string]string{
		"crm": {"api/go.mod": "module api", "api/main.go": goServer("GET /v1/customers/{id}", "customer") + fmt.Sprintf(handler, "customer", "")},
		"bill": {"app.py": "import requests\n\ndef public(id):\n    requests.get(f'https://api.stripe.com/v1/customers/{id}')\n\ndef other():\n    requests.get('https://api.stripe.com/v1/refunds')\n\n" +
			"def ours(id):\n    requests.get(f'http://api.prod.svc.cluster.local/v1/customers/{id}')\n"},
	})
	g, err := q.Graph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, m := range g.Matches {
		got[m.Use.Symbol] = m.Sure
	}
	if len(got) != 2 || got["public"] != 0.6 || got["ours"] != 1 {
		t.Errorf("%v", got)
	}
	// It can be our own address with a wrong path, so it is not left out.
	if len(g.Outside) != 0 || len(g.Lost) != 1 || g.Lost[0].Symbol != "other" {
		t.Errorf("lost %+v, outside %+v", g.Lost, g.Outside)
	}
}

// Folders with the same name are different services.
func TestSameFolderName(t *testing.T) {
	q := indexed(t, map[string]map[string]string{"mono": {
		"orders/api/go.mod":             "module orders",
		"orders/api/main.go":            goServer("GET /orders/{id}", "order") + fmt.Sprintf(handler, "order", ""),
		"payments/api/requirements.txt": "requests",
		"payments/api/app.py":           "import requests\n\ndef pay(id):\n    requests.get(f'http://orders-api/orders/{id}')\n",
		"mail/server/go.mod":            "module mail",
		"mail/package.json":             "{}",
		"mail/server/main.go":           goServer("GET /mail", "mails") + fmt.Sprintf(handler, "mails", ""),
	}})
	if got := steps(impact(t, q, "GET /orders/{id}")); got != "0 mono/order, 1 mono/pay | payments/api" {
		t.Error(got)
	}
	if s := impact(t, q, "GET /mail").Steps[0].Service; s != "mail" {
		t.Errorf("one program with two manifests is %q", s)
	}
}

// An answer that is not complete has to say so.
func TestCut(t *testing.T) {
	deep := goServer("GET /deep", "step9") + fmt.Sprintf(handler, "step9", "step8()") + "\nfunc step0() {}\n"
	for i := 8; i > 0; i-- {
		deep += fmt.Sprintf("\nfunc step%d() { step%d() }\n", i, i-1)
	}
	many := "def first(d):\n    return d.get('x')\n"
	for i := range 600 {
		many += fmt.Sprintf("\ndef f%d(d):\n    return d.get('x')\n", i)
	}
	q := indexed(t, map[string]map[string]string{
		"deep":   {"main.go": deep},
		"caller": {"app.py": "import requests\n\ndef use():\n    requests.get('http://deep/deep')\n"},
		"cache":  {"cache.py": "class Cache:\n    def get(self, k):\n        return 1\n", "many.py": many, "z.py": "def real(cache):\n    return cache.get('x')\n"},
	})
	for what, want := range map[string]struct {
		last string
		cut  bool
	}{
		"step0":     {"8 deep/step8 | ", true},
		"step1":     {"8 deep/step9 | ", true},
		"step2":     {"8 caller/use | caller", false},
		"Cache.get": {"1 cache/real | ", false},
	} {
		im := impact(t, q, what)
		if got := steps(im); !strings.HasSuffix(got, want.last) || im.Cut != want.cut {
			t.Errorf("%s: %s, cut %v", what, got, im.Cut)
		}
	}
}

// A topic can have readers while its writer is not in the index.
func TestNoProvider(t *testing.T) {
	q := indexed(t, map[string]map[string]string{
		"mail": {"package.json": "{}", "mail.ts": "import { Kafka } from 'kafkajs';\nasync function listen() {\n  await consumer.subscribe({ topic: 'order-paid' });\n}\nfunction start() { listen(); }\n"},
		"bill": {"app.py": "import requests\n\ndef refund():\n    requests.post('https://api.stripe.com/v1/refunds')\n"},
	})
	for what, want := range map[string]string{
		"order-paid":       "1 mail/listen, 2 mail/start | mail",
		"POST /v1/refunds": "1 bill/refund | bill",
	} {
		im := impact(t, q, what)
		if got := steps(im); got != want || !strings.Contains(im.Steps[0].Why, "no provider was found") {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	// The topic changes, and not the function that reads it.
	wiki := t.TempDir()
	storetest.Write(t, wiki, map[string]string{"topic.md": "# Events\n\nWe send order-paid.\n", "reader.md": "# Mail\n\nstartListen and `listen` are ours.\n"})
	storetest.Index(t, q.Store, "wiki", wiki)
	if ds := impact(t, q, "order-paid").Documents; len(ds) != 1 || ds[0].Path != "topic.md" {
		t.Errorf("%+v", ds)
	}
	if _, err := q.Impact(t.Context(), "mail", "order-paid"); !errors.Is(err, store.ErrNotFound) {
		t.Error("mail does not write to this topic", err)
	}
}

// Python names a variable order_cache and its class OrderCache. What is in
// super(BigHead, self) is not the class that is called.
func TestReceivers(t *testing.T) {
	q := indexed(t, map[string]map[string]string{"shop": {
		"cache.py": "class OrderCache:\n    def get(self, k):\n        return 1\n\nclass old_store:\n    def get(self, k):\n        return 2\n",
		"app.py":   "def paid(order_cache):\n    return order_cache.get('x')\n\ndef mine(self):\n    return self._order_cache.get('x')\n\ndef old(old_store):\n    return old_store.get('x')\n\ndef other(settings):\n    return settings.get('x')\n",
		"head.py":  "class Head:\n    def __init__(self):\n        self.a = 1\n\nclass BigHead(Layer):\n    def __init__(self):\n        super(BigHead, self).__init__()\n\ndef again(head):\n    head.__init__()\n",
	}})
	for what, want := range map[string]string{
		"OrderCache.get": "0 shop/OrderCache.get, 1 shop/paid, 1 shop/mine | ",
		"old_store.get":  "0 shop/old_store.get, 1 shop/old | ",
		"Head.__init__":  "0 shop/Head.__init__, 1 shop/again | ",
	} {
		if got := steps(impact(t, q, what)); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
}
