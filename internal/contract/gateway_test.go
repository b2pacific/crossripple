package contract

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

// The same settings can be written in many ways.
func TestGatewaySettings(t *testing.T) {
	const route = "    - uri: lb://orders\n      predicates:\n        - Path=/o/**\n      filters:\n        - StripPrefix=1\n"
	for what, tc := range map[string]struct{ path, src, want string }{
		"all in one key":     {"a.yml", "spring.cloud.gateway.routes:\n" + route, "4 routes ANY /o @orders"},
		"two keys":           {"a.yml", "spring.cloud.gateway:\n  routes:\n" + route, "5 routes ANY /o @orders"},
		"in the middle":      {"a.yml", "spring:\n  cloud.gateway:\n   routes:\n" + route, "6 routes ANY /o @orders"},
		"two beginnings":     {"a.yml", "spring.application.name: x\nspring:\n  cloud.config.uri: y\n  cloud:\n   gateway:\n    routes:\n" + route, "9 routes ANY /o @orders"},
		"mvc":                {"a.yml", "spring.cloud.gateway.mvc:\n  routes:\n" + route, "5 routes ANY /o @orders"},
		"mvc in properties":  {"a.properties", "spring.cloud.gateway.mvc.routes[0].uri=lb://CLIENT\nspring.cloud.gateway.mvc.routes[0].predicates[0]=Path=/c/**\n", "2 routes ANY /c @CLIENT ->/c"},
		"webmvc":             {"a.yml", "spring.cloud.gateway.server.webmvc:\n  routes:\n" + route, "5 routes ANY /o @orders"},
		"long form":          {"a.yml", "spring.cloud.gateway.routes:\n  - uri: lb://orders\n    predicates:\n      - name: Path\n        args:\n          patterns: [/o/**, /p/**]\n          matchTrailingSlash: true\n    filters:\n      - name: RewritePath\n        args:\n          replacement: /api/$\\{rest}\n          regexp: /o/(?<rest>.*)\n", "4 routes ANY /o @orders ->/api\n4 routes ANY /p @orders ->/p"},
		"long, generated":    {"a.yml", "spring.cloud.gateway.routes:\n  - uri: lb://orders\n    predicates:\n      - name: Path\n        args:\n          _genkey_0: /o/**\n    filters:\n      - name: StripPrefix\n        args:\n          parts: 1\n", "4 routes ANY /o @orders"},
		"a prefix":           {"a.yml", "spring.cloud.gateway.routes:\n  - uri: lb://orders\n    predicates: [Path=/o/**]\n    filters: [StripPrefix=1, PrefixPath=/api]\n", "3 routes ANY /o @orders ->/api"},
		"Zuul":               {"a.yml", "zuul.routes:\n  orders: /o/**\n", "2 routes ANY /o @orders"},
		"Zuul, whole":        {"a.yml", "zuul.routes.orders: /o/**\nzuul.routes.users: /u/**\nzuul.routes.pay.path: /p/**\n", "1 routes ANY /o @orders\n2 routes ANY /u @users\n3 routes ANY /p @pay"},
		"other dotted names": {"a.yml", "zuul:\n  routes:\n    spring.orders: /o/**\n", "3 routes ANY /o @spring.orders"},
		"wrong":              {"a.yml", "spring.cloud.gateway.routes:\n  - predicates: [[a], {name: [x]}]\n  - uri: [b]\nspring: 1\n", ""},
	} {
		if got := links(spec(tc.path, tc.src)); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, tc.want)
		}
	}
}

func TestGatewayCode(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	f := source.Parse("a.java", []byte(`import org.springframework.cloud.gateway.route.builder.RouteLocatorBuilder;
class Gate {
  static final String USERS = "lb://users";
  RouteLocator routes(RouteLocatorBuilder builder) {
    return builder.routes()
      .route("orders", r -> r.path("/orders/**", "/old/**")
        .filters(f -> f.addRequestHeader("a", "/b").stripPrefix(1).prefixPath("/api"))
        .uri("lb://orders"))
      .route(r -> r.method(HttpMethod.GET).and().path("/users/**").uri(USERS))
      .route(r -> r
        .path("/pay/**")
        .filters(f -> f.rewritePath("/pay/(?<rest>.*)", "/v1/${rest}"))
        .uri("http://pay:80"))
      .route(r -> r.host("x").uri("lb://host"))
      .build();
  }
  void other() { client.get().uri("/a"); }
}
`))
	var got []Link
	for _, l := range rules.Extract(f, Consts{}) {
		if l.Role == Routes {
			got = append(got, l)
		}
	}
	want := `6 routes ANY /orders @orders ->/api in Gate.routes
6 routes ANY /old @orders ->/api in Gate.routes
9 routes ANY /users @users ->/users in Gate.routes
10 routes ANY /pay @pay ->/v1 in Gate.routes`
	if g := links(got); g != want {
		t.Errorf("%s\nwant\n%s", g, want)
	}
}
