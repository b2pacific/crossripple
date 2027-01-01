package contract

import (
	"fmt"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

func TestPath(t *testing.T) {
	for in, want := range map[string]string{
		"/orders/{id}/items/": "/orders/{}/items true",
		"/orders/:id":         "/orders/{} true",
		"/orders/<int:id>":    "/orders/{} true",
		"/orders/$id/x":       "/orders/{}/x true",
		"/orders/42?full=1":   "/orders/{} true",
		"//orders//7f0c1f5e-1111-2222-3333-444455556666#x": "/orders/{} true",
		"http://stock:8080/items/{}":                       "stock /items/{} true",
		"https://{}/items":                                 "/items open true",
		"{}/items":                                         "/items open true",
		"{}items/{}":                                       "/items/{} open true",
		"{}":                                               " open false",
		"/{}/{}":                                           "/{}/{} false",
		"/":                                                "/ true",
		"/files/{$}":                                       "/files true",
		"/123/456/checkout":                                "/{}/{}/checkout true",
		"/orders/{}.json":                                  "/orders/{}.json true",
		"/orders/{id:[0-9]{8}}/items":                      "/orders/{}/items true",
		"/orders/{id:[0-9]+?}/items?x=1":                   "/orders/{}/items true",
		`/orders/{id:regex(^\d{{3}}$)}`:                    "/orders/{} true",
		"/orders/{id?}?full=1":                             "/orders/{} true",
		"/orders{?page}":                                   "/orders true",
		"/orders/{id/items?x=1":                            "/orders/{id/items true",
		"/a/:id?/:part?/b":                                 "/a/{}/{}/b true",
		"/a/:id?":                                          "/a/{} true",
	} {
		path, host, open, ok := Path(in)
		got := strings.TrimSpace(host + " " + path)
		if host == "" {
			got = path
		}
		if open {
			got += " open"
		}
		got += fmt.Sprint(" ", ok)
		if got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatch(t *testing.T) {
	link := func(s string) Link {
		open := strings.HasPrefix(s, "~")
		m, p, _ := strings.Cut(strings.TrimPrefix(s, "~"), " ")
		return Link{Kind: HTTP, Method: m, Path: p, Open: open}
	}
	for _, tc := range []struct {
		use, provider string
		want          float64
	}{
		{"GET /a/{}", "GET /a/{}", 1},
		{"GET /a/new", "GET /a/{}", 1},
		{"GET /a/{}", "GET /a/new", 0},
		{"POST /a", "GET /a", 0},
		{"ANY /a", "GET /a", 0.9},
		{"GET /a", "ANY /a", 0.9},
		{"GET /gate/a/{}", "GET /a/{}", 0.7},
		{"GET /a/{}", "GET /v1/a/{}", 0},
		{"~GET /a/{}", "GET /v1/a/{}", 0.6},
		{"GET /x/{}", "GET /{}", 0},
		{"GET /x/y", "GET /{}/{}", 0},
		{"GET /", "GET /", 0.3},
	} {
		if got, _ := Match(link(tc.use), link(tc.provider)); got != tc.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tc.use, tc.provider, got, tc.want)
		}
	}
	if got, _ := MatchBelow(link("PUT /statistics/{}"), link("PUT /{}")); got != 0.5 {
		t.Error("a base path")
	}
	if got, _ := Match(Link{Kind: GRPC, Key: "Cart/Get"}, Link{Kind: GRPC, Key: "Cart/*"}); got != 1 {
		t.Error("a server that is known as a whole")
	}
}

func links(ls []Link) string {
	var out []string
	for _, l := range ls {
		if l.Role == IsType {
			continue // no contract
		}
		s := fmt.Sprintf("%d %s %s", l.Line, l.Role, l.Key)
		if l.Host != "" {
			s += " @" + l.Host
		}
		if l.Open {
			s += " open"
		}
		if l.To != "" {
			s += " ->" + l.To
		}
		if l.Symbol != "" {
			s += " in " + l.Symbol
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

func TestExtract(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	consts := Consts{"PAID": {{Owner: "Topics", Name: "PAID", Value: "order-paid"}, {Owner: "States", Name: "PAID", Value: "paid"}}}
	for name, tc := range map[string]struct{ path, src, want string }{
		"constant of another file": {"A.java", `import org.springframework.kafka.annotation.KafkaListener;
class A { @KafkaListener(topics = Topics.PAID) void a() {}
  @KafkaListener(topics = PAID) void b() {} }`, "2 uses order-paid in A.a"},
		"next pages": {"web/pages/api/items/[id]/index.ts", `const handler = async (req, res) => { switch (req.method) { case 'GET': return; case 'POST': return; } };
export default wrap(handler);`, "1 provides GET /api/items/{} in handler\n1 provides POST /api/items/{} in handler"},
		"next app": {"src/app/(shop)/api/items/[...all]/route.ts", "export async function GET() {}\nfunction help() {}", "1 provides GET /api/items/{} in GET"},
		"grpc fields go": {"a.go", `package a
import "google.golang.org/grpc"
type S struct { cart pb.CartClient; stock pb.StockClient }
func main() { svc.money = pb.NewMoneyClient(c) }
func (s *S) f() { s.cart.GetCart(ctx, nil); s.money.Convert(ctx, nil) }`, "5 uses Cart/GetCart in S.f\n5 uses Money/Convert in S.f"},
		"grpc fields java": {"A.java", `import io.grpc.Channel;
class A { private final CartGrpc.CartBlockingStub carts; void f() { carts.getCart(r); } }`, "2 uses Cart/GetCart in A.f"},
		"grpc short stub java": {"A.java", `import io.grpc.Channel;
class A { private final CartServiceBlockingStub carts; void f() { carts.getCart(r); } }`, "2 uses CartService/GetCart in A.f"},
		"settings": {"A.java", `import org.springframework.web.client.RestTemplate;
class A {
  A(@Value("http://${BALANCES}/balances") String balancesUri, @Value("${stock.host:stock}") String stock) { this.balancesUri = balancesUri; }
  void f() { String u = balancesUri + "/" + id; restTemplate.getForObject(u, X.class); restTemplate.getForObject("http://" + stock + "/items", X.class); }
  void g() { restTemplate.getForObject(catalogURL() + id, X.class); }
  private String catalogURL() { String url = String.format("http://%s:%s/catalog/", stock, port); return url; }
}`, "4 uses GET /balances/{} open in A.f\n4 uses GET /items @stock in A.f\n5 uses GET /catalog/{} @stock in A.g"},
		"flask config": {"a.py", `import requests
def show(): requests.get(f'{app.config["BALANCES_URI"]}/{account}')
app.config["BALANCES_URI"] = 'http://{}/balances'.format(os.environ.get('BALANCES'))
`, "2 uses GET /balances/{} open in show"},
		"address": {"a.py", `CART = os.getenv('CART_HOST', 'cart')
helper = Helper('http://{}:8080/x'.format(CART), "http://stock/items")
ask(ApiRequest(url=f"{BASE}/contacts/{user}", title=f"{a}/b"))
`, "2 uses ANY /x @cart\n2 uses ANY /items @stock\n3 uses ANY /contacts/{} open"},
		"vue": {"A.vue", "<template>é</template>\n<script setup lang=\"ts\">\nconst load = async () => {\n  await fetch(`/api/items/${id}`)\n}\n</script>\n<style>a { b: c }</style>", "4 uses GET /api/items/{} in load"},
		"generated ts": {"a.ts", `class OrdersApi { create() { return this.execute<Order>({ method: 'POST', uri: this.basePath + '/orders' }, 'Order'); } }
fastify.route({ method: 'GET', url: '/x', handler });`, "1 uses POST /orders open in OrdersApi.create"},
		"generated java": {"A.java", `class ItemsRequestBuilder { ItemsRequestBuilder(R a) { super(a, "{+baseurl}/carts/{customerId}/items{?page,size}", p); }
  void get() { new RequestInformation(HttpMethod.GET, urlTemplate); } }`, "1 uses GET /carts/{}/items open in ItemsRequestBuilder"},
		"grpc with java": {"A.java", `import io.grpc.Channel;
class A { private final CartServiceBlockingStub carts; void f() { carts.withDeadlineAfter(1, S).getCart(r); } }`, "2 uses CartService/GetCart in A.f"},
		"dubbo server": {"A.java", `package shop;
import org.apache.dubbo.config.annotation.DubboService;
import org.springframework.stereotype.Service;
@DubboService(version = "1.0")
public class CartsImpl implements api.Carts, Other {
  public CartsImpl() {}
  @Override public Cart get(int id) { return load(id); }
  public static void main(String[] a) {}
  private Cart load(int id) { return null; }
}
@Service class B implements Plain { public void no() {} }
@DubboService(interfaceClass = Users.class) class C extends Base<X> implements Plain, Users { public void all() {} }
@DubboService(interfaceName = "x.Stock") class D { public void take() {} }
@DubboService class E { public void no() {} }
`, `7 provides Carts/get in CartsImpl.get
12 provides Users/all in C.all
12 provides Users/* in C
13 provides Stock/take in D.take`},
		"old dubbo": {"A.java", `import com.alibaba.dubbo.config.annotation.Reference;
import com.alibaba.dubbo.config.annotation.Service;
import api.*;
@Service class A implements Carts {
  @Reference(version = "${v}", check = false)
  private Users users;
  // @Reference private Gone gone;
  @Autowired @Reference protected Stock<Item> stock;
  @com.alibaba.dubbo.config.annotation.Reference Pay pay;
  Plain plain;
  public void f() { users.one(1); this.pay.pay(); plain.no(); list.forEach(x -> users.two(x)); }
}
`, `11 provides Carts/f in A.f
11 uses Users/one in A.f
11 uses Users/two in A.f
8 uses Stock/*
11 uses Pay/pay in A.f`},
		"a reference of others": {"A.java", "import org.osgi.Reference;\nimport org.apache.dubbo.config.annotation.DubboReference;\nclass A { @Reference X x; void f() { x.y(); } }", ""},
		"grpc ts": {"a.ts", `import { ChannelCredentials } from '@grpc/grpc-js';
const client = new CartServiceClient(ADDR, ChannelCredentials.createInsecure());
const f = () => client.getCart({}, cb);`, "3 uses CartService/GetCart in f"},
		"spring": {"A.java", `import org.springframework.web.client.RestTemplate; import org.springframework.web.reactive.function.client.WebClient;
@RestController
@RequestMapping({"/orders", "/v2/orders"})
class OrderController {
  @GetMapping
  List<Order> all() {}
  @RequestMapping(path = "/{id}/cancel", method = {RequestMethod.POST, RequestMethod.PUT})
  void cancel() {
    restTemplate.exchange("http://stock/items/" + id, HttpMethod.DELETE, null, Void.class);
    webClient.get().uri("http://users/users/{id}", id).retrieve();
    kafkaTemplate.send(TOPIC, x);
  }
  @KafkaListener(topics = {"paid", "${topics.refunds}"})
  void paid() {}
  static final String TOPIC = "cancelled";
}`, `9 uses DELETE /items/{} @stock in OrderController.cancel
10 uses GET /users/{} @users in OrderController.cancel
5 provides GET /orders in OrderController.all
5 provides GET /v2/orders in OrderController.all
7 provides POST /orders/{}/cancel in OrderController.cancel
7 provides POST /v2/orders/{}/cancel in OrderController.cancel
7 provides PUT /orders/{}/cancel in OrderController.cancel
7 provides PUT /v2/orders/{}/cancel in OrderController.cancel
13 uses paid in OrderController.paid
11 provides cancelled in OrderController.cancel`},
		"feign": {"A.java", `import org.springframework.cloud.openfeign.FeignClient;
@FeignClient(name = "stock-service")
interface Stock {
  @GetMapping("/items/{id}")
  Item item(String id);
}`, `4 uses GET /items/{} @stock-service in Stock.item`},
		"a controller with a client of Feign": {"A.java", `import org.springframework.cloud.openfeign.EnableFeignClients;
@EnableFeignClients @RestController @RequestMapping("/shop")
class Shop {
  private StockFeignClient client;
  @GetMapping("/items/{id}")
  Item item(String id) { return client.item(id); }
  @FeignClient(name = "stock")
  interface StockFeignClient {
    @GetMapping("/stock/{id}")
    Item item(String id);
  }
}`, `9 uses GET /stock/{} @stock in Shop.StockFeignClient.item
5 provides GET /shop/items/{} in Shop.item`},
		"an interface for HTTP": {"A.java", `import org.springframework.web.service.annotation.*;
@HttpExchange("/items")
interface Stock {
  @GetExchange("/{id}")
  Item item(String id);
}`, `4 uses GET /items/{} in Stock.item`},
		"retrofit": {"A.java", `import retrofit2.http.*;
interface Stock {
  @GET("items/{id}")
  Call<Item> item(String id);
}`, `3 uses GET /items/{} in Stock.item`},
		"fastapi": {"a.py", `from fastapi import APIRouter
router = APIRouter(prefix="/orders")
@router.get("/{order_id}")
async def show(order_id):
    async with httpx.AsyncClient() as client:
        r = await client.get(f"{STOCK_URL}/items/{order_id}")
    producer.send("kafka", 1)
    cache.get("a/b")
@app.route("/health", methods=["GET", "POST"])
def health(): requests.request("PATCH", "http://stock/items")
`, `6 uses GET /items/{} open in show
10 uses PATCH /items @stock in health
3 provides GET /orders/{} in show
9 provides GET /health in health
9 provides POST /health in health
7 provides kafka in show`},
		"go": {"a.go", `package a
import ("github.com/go-chi/chi/v5"; "net/http")
func (s *S) routes() {
	r := chi.NewRouter()
	r.Route("/orders", func(r chi.Router) {
		r.Get("/{id}", s.show)
		r.With(auth).Post("/", wrap(s.create))
	})
	v1 := r.Group("/v1")
	users := v1.Group("/users")
	users.GET("/:id", s.user)
	mux.HandleFunc("DELETE /files/{name...}", s.drop)
	mux.Handle("/static/", files)
}
func (s *S) show() {
	http.Get("http://stock/items")
	http.NewRequestWithContext(ctx, http.MethodPut, s.base+"/items/"+id, nil)
	m.Get("a/b")
}`, `16 uses GET /items @stock in S.show
17 uses PUT /items/{} open in S.show
12 provides DELETE /files/{} in drop
13 provides ANY /static in files
6 provides GET /orders/{} in S.show
7 provides POST /orders in create
11 provides GET /v1/users/{} in user`},
		"express": {"a.js", `const express = require('express');
const router = express.Router();
router.route('/orders/:id').get(show).delete(auth, drop);
app.post('/orders', (req, res) => {
  axios.post(` + "`${process.env.STOCK}/items/${id}/reserve`" + `);
  axios({ url: '/users', method: 'put' });
  fetch('/ping'); fetch('/pong', options('POST'));
  producer.send({ topic: 'kafka-orders', messages });
  map.get('x/y');
});
function show() {}`, `7 uses GET /ping in POST /orders
7 uses ANY /pong in POST /orders
5 uses POST /items/{}/reserve open in POST /orders
6 uses PUT /users in POST /orders
3 provides DELETE /orders/{} in drop
3 provides GET /orders/{} in show
4 provides POST /orders in POST /orders
8 provides kafka-orders in POST /orders`},
		"nest": {"a.ts", `import { Controller, Get } from '@nestjs/common';
@Controller('cats')
export class Cats {
  @Get(':id')
  one() { return this.http.get<Toy[]>('http://toys/toys'); }
}`, `5 uses GET /toys @toys in Cats.one
4 provides GET /cats/{} in Cats.one`},
		"aspnet": {"a.cs", `[Route("api/[controller]")]
class CartController {
  [HttpGet("{id}")]
  public Cart Get(string id) { return _http.GetFromJsonAsync<X>($"http://stock/items/{id}"); }
}
class P { void M() { var g = app.MapGroup("/v1"); g.MapPost("/pay", Pay); } }`, `4 uses GET /items/{} @stock in CartController.Get
3 provides GET /api/cart/{} in CartController.Get
6 provides POST /v1/pay in Pay`},
		"grpc go": {"a.go", `package a
import "google.golang.org/grpc"
func main() { pb.RegisterCheckoutServer(srv, svc) }
func f() {
	pb.NewCartClient(conn).GetCart(ctx, nil)
	c := pb.NewStockClient(conn)
	c.Reserve(ctx, nil)
}`, `3 provides Checkout/* in main
5 uses Cart/GetCart in f
7 uses Stock/Reserve in f`},
		"grpc java": {"A.java", `import io.grpc.stub.StreamObserver;
class A { static class AdsImpl extends AdsGrpc.AdsImplBase { public void getAds() {} }
  void f() { stub = CartGrpc.newBlockingStub(ch); stub.withDeadlineAfter(1).getCart(r); } }`, `3 uses Cart/GetCart in A.f
2 provides Ads/GetAds in A.AdsImpl.getAds`},
		"grpc python": {"a.py", `import grpc
class Mail(demo_pb2_grpc.MailServicer):
    def Send(self, r, c): pass
stub = demo_pb2_grpc.CartStub(channel)
def f(): stub.GetCart(1)
`, `5 uses Cart/GetCart in f
3 provides Mail/Send in Mail.Send`},
		"grpc js": {"a.js", `const grpc = require('@grpc/grpc-js');
server.addService(shop.Money.service, {convert});
const client = new shop.Cart(addr, grpc.credentials.createInsecure());
client.getCart({}, cb);`, `2 provides Money/Convert
4 uses Cart/GetCart`},
	} {
		if got := links(rules.Extract(source.Parse(tc.path, []byte(tc.src)), consts)); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", name, got, tc.want)
		}
	}
}

func TestSpec(t *testing.T) {
	for name, tc := range map[string]struct{ path, src, want string }{
		"proto":   {"a.proto", "package shop;\n/* service Old {\n} */\nservice Cart {\n  // rpc No(\n  rpc GetCart(A) returns (B) {}\n  rpc AddItem (A) returns (B);\n}\n", "6 declares Cart/GetCart\n7 declares Cart/AddItem"},
		"openapi": {"api.yaml", "openapi: 3.0.0\nservers:\n  - url: https://x.example/api\npaths:\n  /orders/{id}:\n    parameters: []\n    get: {}\n    delete: {}\n", "7 declares GET /api/orders/{}\n8 declares DELETE /api/orders/{}"},
		"kong":    {"kong.yml", "_format_version: \"3.0\"\nservices:\n  - name: orders\n    url: http://orders:8080/internal\n    routes:\n      - paths: [/shop/orders]\n      - paths: [/keep]\n        strip_path: false\n", "6 routes ANY /shop/orders @orders ->/internal\n7 routes ANY /keep @orders ->/internal/keep"},
		"spring": {"a.yml", "spring:\n  cloud:\n    gateway:\n      routes:\n        - uri: lb://orders\n          predicates:\n            - Path=/shop/orders/**\n          filters:\n            - RewritePath=/shop/orders/(?<path>.*), /$\\{path}\n" +
			"        - uri: http://users:80\n          predicates:\n            - Path=/u/**\n          filters:\n            - RewritePath=/u(?<rest>/?.*), /api/v1$\\{rest}\n" +
			"        - uri: lb://red\n          predicates:\n            - Path=/red/**\n          filters:\n            - RewritePath=/red/?(?<segment>.*), /blue/$\\{segment}\n" +
			"        - uri: lb://docs\n          predicates:\n            - Path=/docs/**\n          filters:\n            - RewritePath=/docs/(?<path>.*), /$\\{path}/docs\n",
			"7 routes ANY /shop/orders @orders\n12 routes ANY /u @users ->/api/v1\n17 routes ANY /red @red ->/blue\n22 routes ANY /docs @docs ->/docs"},
		"zuul": {"a.yml", "zuul:\n  routes:\n    orders: /o/**\n    users:\n      stripPrefix: false\n    pay:\n      path: /pay/**\n      url: http://Payment:5000/api\n    legacy:\n      path: /**\n      serviceId: old\n",
			"3 routes ANY /o @orders\n5 routes ANY /users @users ->/users\n7 routes ANY /pay @payment ->/api\n10 routes ANY / @old"},
		"zuul with other names": {"a.yml", "zuul:\n  routes:\n    a:\n      path: /a/**\n      service-id: orders\n      strip-prefix: false\n    b:\n      url: ${B_URL:http://users:80/v1}\n",
			"4 routes ANY /a @orders ->/a\n8 routes ANY /b @users ->/v1"},
		"spring in properties": {"application.properties", "# spring.cloud.gateway.routes[9].uri=lb://no\nserver.port=80\nspring.cloud.gateway.routes[10].uri = lb://last\nspring.cloud.gateway.routes[10].predicates=Path=/last/**, Method=GET\n" +
			"spring.cloud.gateway.routes[0].id=a\nspring.cloud.gateway.routes[0].uri: ${ORDERS:lb://orders}\nspring.cloud.gateway.routes[0].predicates[0]=Path=/shop/orders/**,\\\n   /old/**\nspring.cloud.gateway.routes[0].filters[0]=StripPrefix=1\n" +
			"spring.cloud.gateway.routes[1].uri=http\\://users:80\r\nspring.cloud.gateway.routes[1].predicates[0]=Path=/u/**\r\nspring.cloud.gateway.routes[1].filters[0]=RewritePath=/u/(?<rest>.*), /api/$\\{rest}\r\n" +
			"#---\nspring.cloud.gateway.server.webflux.routes[0].uri=lb://pay\nspring.cloud.gateway.server.webflux.routes[0].predicates[0]=Path=/pay/**\n",
			"7 routes ANY /shop/orders @orders ->/orders\n7 routes ANY /old @orders\n11 routes ANY /u @users ->/api\n4 routes ANY /last @last ->/last\n15 routes ANY /pay @pay ->/pay"},
		"zuul in properties": {"api-gateway.properties", "zuul.prefix=/api\nzuul.routes.orders=/o/**\nzuul.routes.user-service.path=/u/**\nzuul.routes.user-service.service-id=users\nzuul.routes.user-service.stripPrefix=false\nzuul.host.connect-timeout-millis=1\n",
			"2 routes ANY /api/o @orders\n3 routes ANY /api/u @users ->/u"},
		"no routes in properties": {"a.properties", "zuul.\nzuul.routes\nzuul.routes[x=1\nspring.cloud.gateway.routes=x\nzuul.routes.a[0]=1\n=\n\\", ""},
		"zuul, all below a prefix": {"a.yml", "zuul:\n  prefix: /api\n  routes:\n    orders:\n      path: /o/**\n      stripPrefix: false\n---\nzuul:\n  prefix: /api\n  stripPrefix: false\n  routes:\n    users: /u/**\n",
			"5 routes ANY /api/o @orders ->/o\n12 routes ANY /api/u @users ->/api"},
		"other": {"a.yaml", "a: 1", ""},
	} {
		if got := links(Spec(tc.path, tc.src)); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", name, got, tc.want)
		}
	}
	route := Link{Role: Routes, Path: "/shop/orders", To: "/internal"}
	if l, ok := Through(Link{Kind: HTTP, Method: "GET", Path: "/shop/orders/{}"}, route); !ok || l.Key != "GET /internal/{}" {
		t.Errorf("%+v %v", l, ok)
	}
	if _, ok := Through(Link{Kind: HTTP, Path: "/shop/orders-old"}, route); ok {
		t.Error("only whole parts of a path count")
	}
}

// A client can have a method for which nothing is left without its ending.
func TestAsyncOnly(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	f := source.Parse("a.cs", []byte("using Grpc.Core;\nclass A { Cart.CartClient client; void F() { client.Async(); client.GetCartAsync(); } }"))
	if got := rules.Extract(f, Consts{}); len(got) != 1 || got[0].Key != "Cart/GetCart" {
		t.Error(got)
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct{ path, src, want string }{
		{"a/bootstrap.yml", "spring:\n  application:\n    name: orders\n", "orders"},
		{"a/bootstrap.yml", "spring:\n  application.name: orders\n", "orders"},
		{"application-docker.yaml", "spring.application.name: 'orders'\n", "orders"},
		{"application.yml", "spring:\n  application:\n    name: ${APP_NAME:orders}\n---\nspring:\n  application:\n    name: orders-eu\n---\nspring:\n  application:\n    name: orders\n", "orders orders-eu"},
		{"application.yml", "spring:\n  application:\n    name: ${APP_NAME}\n", ""},
		{"application.yml", "application:\n  name: x\nspring:\n  name: y\n", ""},
		{"application.properties", "a=1\r\nspring.application.name = orders\r\n#spring.application.name=old\r\n", "orders"},
		{"orders.yml", "spring:\n  application:\n    name: orders\n", ""},
		{"application.yml", "spring: [\n name", ""},
	} {
		if got := strings.Join(Names(tc.path, tc.src), " "); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.path, tc.src, got, tc.want)
		}
	}
}

// Many addresses in one function are many programs.
func TestAddresses(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	f := source.Parse("a.java", []byte("class A {\n  void all() {\n    health(\"http://orders\");\n    health(\"http://users\");\n    health(\"http://users\");\n  }\n}\n"))
	if got, want := links(rules.Extract(f, Consts{})), "3 uses ANY / @orders in A.all\n4 uses ANY / @users in A.all"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

func TestSpringTypes(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	const head = "import org.springframework.web.bind.annotation.*;\n"
	for src, want := range map[string]string{
		"@RestController\n@RequestMapping({\"/v1\"})\npublic class A extends com.x.Base<Map<K, V>> implements Api<Item>, com.x.Other {\n}": "A controller /v1 true Base,Api,Other",
		"@RestController class A implements Api { @GetMapping(\"/x\") int x() { return 1; } }":                                             "A controller  false Api",
		"@RequestMapping(produces = \"a/b\") @Controller class A implements Api {}":                                                        "A controller  true Api",
		"@Service class A implements Api {}":                                                             "",
		"@RestController class A {}":                                                                     "",
		"@RequestMapping(\"items\") public interface Api extends One, Two<X> {}":                         "Api interface /items true One,Two",
		"@RestController record A(Service implementsIt, int b) implements Api {}":                        "A controller  false Api",
		"/** class A { */ sealed interface Api permits B {}":                                             "Api interface  false ",
		"@FeignClient(value = \"a\", path = \"x\") @RequestMapping(\"/y\") interface Api extends One {}": "Api interface /y true One; Api client /x false One",
		"import a.b.Api;\nimport a.c.*;\nimport java.util.*;\nimport org.slf4j.Logger;\nclass A { Api api; Logger log; Repo<X> repo; int f(String s, Api unused) { log.info(s.trim()); repo.one(); return this.api.one(); } }": "Api variable a/b/Api.java false api; Repo variable Repo.java,a/c/Repo.java false repo",
	} {
		var got []string
		for _, l := range rules.Extract(source.Parse("a.java", []byte(head+src)), Consts{}) {
			if l.Role == IsType {
				got = append(got, fmt.Sprintf("%s %s %s %v %s", l.Key, l.Method, l.Path, l.Open, l.To))
			}
		}
		if g := strings.Join(got, "; "); g != want {
			t.Errorf("%s\n got %q\nwant %q", src, g, want)
		}
	}
}

// Java can put an address together with functions.
func TestJoined(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	f := source.Parse("a.java", []byte(`import org.springframework.web.reactive.function.client.WebClient;
class A {
  private final String base;
  private final String Q = "?id=";
  A(String host) { base = "http://".concat(host); }
  void a(int id) { var url = base.concat("/orders").concat(Q).concat(valueOf(id)); client.get().uri(url).retrieve(); }
  void b(int id) { var url = UriComponentsBuilder.fromUriString(base.concat("/users/").concat("{id}?all={all}")).build(id, true); client.get().uri(url).retrieve(); }
  void c(int id) { client.post().uri(UriComponentsBuilder.fromHttpUrl("http://pay/v1").path("/bills/{id}").queryParam("x", 1).buildAndExpand(id).toUri()).retrieve(); }
  void d(String s) { client.get().uri(other.concat(s)).retrieve(); }
}
`))
	want := "6 uses GET /orders open in A.a\n7 uses GET /users/{} open in A.b\n8 uses POST /v1/bills/{} @pay in A.c"
	if got := links(rules.Extract(f, Consts{})); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

func FuzzProperties(f *testing.F) {
	f.Add("zuul.routes.a=/a/**\nspring.cloud.gateway.routes[0].uri=lb://a\\\n b\n#---\n")
	f.Fuzz(func(_ *testing.T, text string) { Spec("application.properties", text) })
}
