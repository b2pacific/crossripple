package contract

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

func TestAspire(t *testing.T) {
	const start = "var builder = DistributedApplication.CreateBuilder(args);\nvar db = builder.AddPostgres(\"pg\").AddDatabase(\"db\");\nvar orders = builder.AddProject<Projects.Orders_API>(\"orders\").WithReference(db);\n"
	const orders = "orders resource Orders_API\n"
	for what, tc := range map[string]struct{ src, want string }{
		"a database":      {"", orders},
		"a project":       {"builder.AddProject<Projects.Web>(\"web\")\n  .WithReference(orders)\n  .WaitFor(orders);", orders + "web resource Web\nweb reference orders\n"},
		"only waits":      {"builder.AddProject<Projects.Web>(\"web\").WaitFor(orders);", orders + "web resource Web\n"},
		"a folder":        {"builder.AddViteApp(\"web\", \"../web\").WithReference(orders);", orders + "web resource ../web\nweb reference orders\n"},
		"of Windows":      {"builder.AddProject(\"web\", @\"..\\Web\\Web.csproj\");", orders + "web resource ../Web/Web.csproj\n"},
		"no folder":       {"builder.AddContainer(\"web\", \"nginx\").WithReference(orders);", orders},
		"an address":      {"var at = orders.GetEndpoint(\"http\");\nbuilder.AddProject<Projects.Web>(\"web\").WithEnvironment(\"A\", at);", orders + "web resource Web\nweb reference orders\n"},
		"its own address": {"orders.WithEnvironment(\"Self\", orders.GetEndpoint(\"http\"));", orders},
		"only a text":     {"builder.AddProject<Projects.Web>(\"web\").WithEnvironment(\"A\", \"orders\");", orders + "web resource Web\n"},
		"and back": {"var web = builder.AddProject<Projects.Web>(\"web\")\n  .WithReference(orders);\norders.WithEnvironment(\"Web\", web.GetEndpoint(\"http\"));",
			orders + "web resource Web\nweb reference orders\n"},
		"in a circle": {"orders = orders;\norders.WithReference(orders);", orders},
	} {
		got := ""
		for _, l := range aspireHost(source.Parse("Program.cs", []byte(start+tc.src))) {
			got += l.Key + " " + l.Method + " " + l.To + "\n"
		}
		if got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, tc.want)
		}
	}
	if got := aspireHost(source.Parse("a.cs", []byte("builder.AddProject<Projects.Web>(\"web\");"))); got != nil {
		t.Errorf("not a host: %v", got)
	}
}

// Clients of .NET get their address where they are registered.
func TestDotnetAddresses(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`s.AddHttpClient<Orders>(o => o.BaseAddress = new("https+http://orders"));`:   "orders",
		`s.AddHttpClient<Orders>(o => o.BaseAddress = new Uri("http://orders/"));`:    "orders",
		`s.AddGrpcClient<Cart.CartClient>(o => { o.Address = new("http://cart"); });`: "cart",
		`app.MapForwarder("/p/{id}", "http+https://catalog", "/items/{id}");`:         "catalog",
		`s.AddHttpClient<Orders>(o => o.BaseAddress = new("http://localhost:1"));`:    "localhost:1",
		`s.AddHttpClient<Orders>(o => o.BaseAddress = new(c["Orders"]));`:             "",
		`s.AddHttpClient<Orders>(o => o.BaseAddress = new());`:                        "",
		`s.AddHttpClient<Orders>(o => o.Name = new("orders"));`:                       "",
	} {
		got := ""
		for _, l := range rules.Extract(source.Parse("a.cs", []byte("class A { void F() { "+src+" } }")), nil) {
			if l.Rule == Address {
				got += l.Host
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

func TestDotnetGRPC(t *testing.T) {
	for what, tc := range map[string]struct{ src, want string }{
		"another name":   {"using CartOf = Shop.Grpc.Cart.CartClient;\nclass A(CartOf cart) { void F() { cart.GetAsync(x); } }", "uses Cart/Get"},
		"no client":      {"using CartOf = Shop.Cart.Item;\n// grpc\nclass A(CartOf cart) { void F() { cart.GetAsync(x); } }", ""},
		"only overrides": {"using Grpc.Core;\nclass A : Cart.CartBase { public override Task<R> Get(Q q) { return a; } static R Map(X x) { return b; } }", "provides Cart/Get"},
	} {
		got := ""
		for _, l := range grpcLinks(source.Parse("a.cs", []byte(tc.src))) {
			got += string(l.Role) + " " + l.Key
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", what, got, tc.want)
		}
	}
}

// ASP.NET takes paths in any case, others do not.
func TestAnyCase(t *testing.T) {
	use, _ := httpLink(Uses, "GET", "/api/Orders/{id}")
	for rule, want := range map[string]float64{"aspnet": 1, "aspnet-minimal": 1, "spring": 0} {
		p, _ := httpLink(Provides, "GET", "/API/orders/{id}")
		p.Rule = rule
		if got, _ := Match(use, p); got != want {
			t.Errorf("%s: %v, want %v", rule, got, want)
		}
	}
}
