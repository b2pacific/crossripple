package source

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func facts(f *File) (out []string) {
	for _, s := range f.Symbols {
		out = append(out, fmt.Sprintf("%s %s %d-%d", s.Kind, s.Full, s.Start, s.End))
		for _, a := range s.Annotations {
			out = append(out, fmt.Sprintf("  @%s%s", a.Name, show(a.Args)))
		}
	}
	for _, c := range f.Calls {
		in := "-"
		if c.Symbol >= 0 {
			in = f.Symbols[c.Symbol].Full
		}
		out = append(out, fmt.Sprintf("%s: %s . %s%s", in, c.Receiver, c.Name, show(c.Args)))
	}
	return out
}

func show(a Args) string {
	var s []string
	for _, v := range a.List {
		s = append(s, val(v))
	}
	var keys []string
	for k := range a.Named {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		s = append(s, k+"="+val(a.Named[k]))
	}
	return "(" + strings.Join(s, ", ") + ")"
}

func val(v Value) string {
	switch {
	case v.Known:
		return v.Text
	case v.Ident != "":
		return "~" + v.Ident
	case v.List != nil:
		return "[" + strings.Trim(show(Args{List: v.List}), "()") + "]"
	case v.Field != nil:
		return "{" + strings.Trim(show(Args{Named: v.Field}), "()") + "}"
	}
	return "?"
}

func TestParse(t *testing.T) {
	for _, tc := range []struct{ path, src, want string }{
		{"A.java", `
@RestController
@RequestMapping(value = "/orders")
class Orders {
  static final String BASE = "http://stock";
  @GetMapping("/{id}")
  @Cached(ttl = 5, names = {"a", "b"})
  Order get(String id) {
    return rest.getForObject(BASE + "/items/" + id, Order.class);
  }
  void f() { client.get().uri("/a/{x}", 1).retrieve(); new Url("u"); String.format("/b/%s", 1); }
}`, `class Orders 2-12
  @RestController()
  @RequestMapping(value=/orders)
method Orders.get 6-10
  @GetMapping(/{id})
  @Cached(names=[a, b], ttl=5)
method Orders.f 11-11
Orders.get: rest . getForObject(http://stock/items/{}, ?)
Orders.f: client.get().uri("/a/{x}", 1) . retrieve()
Orders.f: client.get() . uri(/a/{x}, 1)
Orders.f: client . get()
Orders.f:  . Url(u)
Orders.f: String . format(/b/%s, 1)`},
		{"a.py", `
URL = os.getenv("STOCK", "http://stock")
class Shop:
    @app.get("/x/{id}", tags=["a"])
    async def show(self, id):
        r = await client.get(f"{URL}/items/{id}")
        requests.post("%s/y" % URL, json={"a": 1})
        requests.put("{}/z/{}".format(URL, id))
def top(): pass
`, `class Shop 3-8
method Shop.show 4-8
  @app.get(/x/{id}, tags=[a])
function top 9-9
-: os . getenv(STOCK, http://stock)
Shop.show: client . get(http://stock/items/{})
Shop.show: requests . post({}/y, json={a=1})
Shop.show: requests . put(http://stock/z/{})
Shop.show: "{}/z/{}" . format(~URL, ~id)`},
		{"a.go", `package a
const base = "http://stock"
type Server struct{}
func (s *Server) Routes(r chi.Router) {
	v1 := r.Group("/v1")
	v1.GET("/x/:id", s.show)
	http.HandleFunc("GET /y", func(w http.ResponseWriter, r *http.Request) { s.show() })
}
func call(id string) {
	url := fmt.Sprintf("%s/items/%s", base, id)
	req, err := http.NewRequest("GET", base+"/a/"+id, nil)
}`, `class Server 3-3
method Server.Routes 4-8
function Server.Routes.GET /y 7-7
function call 9-12
Server.Routes: r . Group(/v1)
Server.Routes: v1 . GET(/x/:id, ~s.show)
Server.Routes: http . HandleFunc(GET /y, ?)
Server.Routes.GET /y: s . show()
call: fmt . Sprintf(%s/items/%s, ~base, ~id)
call: http . NewRequest(GET, http://stock/a/{}, ?)`},
		{"a.ts", "const API = process.env.API || 'http://stock';\n@Controller('cats')\nexport class Cats {\n  @Get(':id')\n  find(id: string) { return this.http.get<Cat>(`${API}/items/${id}?a=1`); }\n}\nexport const load = async (id) => { await fetch('/x/' + id, { method: 'POST', body }); };\nrouter.route('/z').get(load);\napp.get('/w', (req, res) => { load(1); });\n", `class Cats 2-6
  @Controller(cats)
method Cats.find 4-5
  @Get(:id)
function load 7-7
function GET /w 9-9
Cats.find: this.http . get(http://stock/items/{}?a=1)
load:  . fetch(/x/{}, {body=~body, method=POST})
-: router.route('/z') . get(~load)
-: router . route(/z)
-: app . get(/w, ?)
GET /w:  . load(1)`},
		{"a.cs", `
[ApiController, Route("api/[controller]")]
public class CartController : Base {
  const string Host = "http://stock";
  [HttpGet("{id}")]
  public async Task<Cart> Get(string id) {
    var x = await _http.GetFromJsonAsync<Item>($"{Host}/items/{id}");
    return new Cart(Name: "a");
  }
}`, `class CartController 2-10
  @ApiController()
  @Route(api/[controller])
method CartController.Get 5-9
  @HttpGet({id})
CartController.Get: _http . GetFromJsonAsync(http://stock/items/{})
CartController.Get:  . Cart(Name=a)`},
	} {
		f := Parse(tc.path, []byte(tc.src))
		if got := strings.Join(facts(f), "\n"); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", tc.path, got, tc.want)
		}
		if f.Broken {
			t.Errorf("%s has errors", tc.path)
		}
	}
	if Parse("a.txt", nil) != nil {
		t.Error("text is not a language")
	}
}

func TestValuesOfNames(t *testing.T) {
	f := Parse("a.py", []byte("url = 'top'\ndef a():\n    url = 'one'\n    f(url)\n    url = 'two'\n    g(url)\ndef b():\n    h(url)\n"))
	want := map[string]string{"f": "one", "g": "two", "h": "top"}
	for _, c := range f.Calls {
		if v, ok := f.Lookup("url", c.Symbol, c.At()); !ok || v.Text != want[c.Name] {
			t.Errorf("%s: %q, want %q", c.Name, v.Text, want[c.Name])
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("a.go", "package a\nfunc f() { g(`x`, a+\"b\") }")
	f.Add("a.ts", "class A { @B(`${x}`) c = () => 1 }")
	f.Fuzz(func(_ *testing.T, path, src string) {
		for _, ext := range []string{"a.go", "a.java", "a.py", "a.ts", "a.cs", path} {
			Parse(ext, []byte(src))
		}
	})
}

// Functions without a name that answer an endpoint are symbols, and others not.
func TestHandlers(t *testing.T) {
	for _, tc := range []struct{ path, src, want string }{
		{"a.js", "app.get('/a', (req, res) => {});", "GET /a"},
		{"a.js", "app.get('/a.json', auth, wrap(async function (req, res) { list.map(x => x); }));", "GET /a.json"},
		{"a.js", "app.all('/a', check(() => 1), (req, res) => {} /* last */);", "ANY /a"},
		{"A.java", "class A { void f() { api.get(x -> x); } }", "A, f"},
		{"a.js", "app.get(PATH, () => {});", "GET"},
		{"a.js", "users.router.get('/', () => {}); ordersRouter.get('/', () => {}); itemsRouter.get('/', () => {});", "GET /, GET / #2, GET / #3"},
		{"a.ts", "router.route('/a/:id').get((req, res) => {}).delete((req, res) => {});", "DELETE /a/:id, GET /a/:id"},
		{"a.ts", "export default (app) => { const h = () => {}; app.post('/a', h); app.post('/b', () => {}); };", "POST /b, h"},
		{"a.js", "axios.get('/a', () => {}); $.get('/b', () => {}); http.get('/c', () => {}); list.any(() => {}); it('/x', () => {});", ""},
		{"a.go", "package a\nfunc f() { r.Route(\"/a\", func(r R) { r.Get(\"/b\", func(w W, q *Q) {}) }); http.HandleFunc(\"POST /c\", func(w W, q *Q) {}) }", "GET /b, POST /c, f"},
		{"a.cs", "class P { void M() { app.MapGet(\"/a/{id}\", async (int id) => { }); list.Any(x => x); } }", "GET /a/{id}, M, P"},
	} {
		var got []string
		for _, s := range Parse(tc.path, []byte(tc.src)).Symbols {
			got = append(got, s.Name)
		}
		slices.Sort(got)
		if s := strings.Join(got, ", "); s != tc.want {
			t.Errorf("%s\n%s, want %s", tc.src, s, tc.want)
		}
	}
}
