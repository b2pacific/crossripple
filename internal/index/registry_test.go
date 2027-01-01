package index_test

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// A gateway without routes sends requests to all programs that it finds in a
// registry.
func TestRegistry(t *testing.T) {
	const (
		proxy  = "import org.springframework.cloud.netflix.zuul.EnableZuulProxy;\n@EnableZuulProxy\nclass Gate { }\n"
		server = "import org.springframework.web.bind.annotation.*;\n@RestController\nclass C {\n  @GetMapping(\"/items/{id}\")\n  Item one() { return x; }\n}\n"
		conf   = "src/main/resources/application.properties"
		name   = "spring.application.name="
	)
	base := map[string]string{
		"gate/pom.xml": "<a/>", "stock/pom.xml": "<a/>", "bill/pom.xml": "<a/>", "eureka/pom.xml": "<a/>", "page/package.json": "{}",
		"gate/Gate.java": proxy, "gate/" + conf: name + "gate\n",
		"stock/C.java": server, "stock/" + conf: name + "stock-service\n",
		"bill/C.java": server, "bill/" + conf: name + "bill-service\n",
		"eureka/" + conf: name + "eureka\n", // has no endpoint
		"page/a.js":      "export function show() { return fetch('/STOCK-SERVICE/items/1') }\n",
	}
	const both = "gate /bill-service>bill-service, gate /stock-service>stock-service"
	for what, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"Zuul":                {nil, both},
		"with a prefix":       {map[string]string{"gate/" + conf: "zuul.prefix=/api\n"}, "gate /api/bill-service>bill-service, gate /api/stock-service>stock-service"},
		"that stays":          {map[string]string{"gate/" + conf: "zuul.prefix=/api\nzuul.strip-prefix=false\n"}, "gate /api/bill-service/api>bill-service, gate /api/stock-service/api>stock-service"},
		"one is ignored":      {map[string]string{"gate/" + conf: "zuul.ignored-services=other, bill-*\n"}, "gate /stock-service>stock-service"},
		"a list":              {map[string]string{"gate/src/main/resources/application.yml": "zuul:\n  ignoredServices:\n    - stock-service\n"}, "gate /bill-service>bill-service"},
		"all are ignored":     {map[string]string{"gate/src/main/resources/application.yml": "zuul:\n  ignoredServices: '*'\n"}, ""},
		"written routes":      {map[string]string{"gate/" + conf: "zuul.routes.stock-service=/s/**\n"}, "gate /s>stock-service"},
		"Spring":              {map[string]string{"gate/Gate.java": "", "gate/src/main/resources/application.yml": "spring.cloud.gateway.discovery.locator:\n  enabled: true\n"}, both},
		"Spring, newer":       {map[string]string{"gate/Gate.java": "", "gate/" + conf: "spring.cloud.gateway.server.webflux.discovery.locator.enabled=true\n"}, both},
		"Spring, not enabled": {map[string]string{"gate/Gate.java": "", "gate/" + conf: "spring.cloud.gateway.discovery.locator.enabled=false\n"}, ""},
		"all have it":         {map[string]string{"stock/Gate.java": proxy}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			s := storetest.Open(t)
			root := t.TempDir()
			storetest.Write(t, root, base)
			storetest.Write(t, root, tc.files)
			check := func(want string) {
				t.Helper()
				storetest.Index(t, s, "all", root)
				var got string
				if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(f.service || ' ' || l.path || l.target || '>' || l.host, ', ' ORDER BY l.path), '')
					FROM link l JOIN file f ON f.id = l.file_id WHERE l.role = 'routes'`).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Errorf("got  %s\nwant %s", got, want)
				}
			}
			check(tc.want)
			if what != "Zuul" {
				return
			}
			g, err := query.Reader{Store: s}.Graph(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(g.Matches) != 1 || g.Matches[0].Provider.Service != "stock" || g.Matches[0].Sure > 0.9 {
				t.Errorf("matches: %+v", g.Matches)
			}
			for _, e := range g.Services() {
				if e.From == "gate" && e.Sure != 0.5 {
					t.Errorf("edge: %+v", e)
				}
			}
			// Another program changes, and the gateway does not.
			storetest.Write(t, root, map[string]string{"bill/" + conf: name + "bills\n"})
			check("gate /bills>bills, gate /stock-service>stock-service")
		})
	}
}
