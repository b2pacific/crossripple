package index_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// The host of .NET Aspire says which program gets the address of which other.
func TestAspire(t *testing.T) {
	const host = "var builder = DistributedApplication.CreateBuilder(args);\nvar orders = builder.AddProject<Projects.Orders_API>(\"ordering\");\n"
	s := storetest.Open(t)
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"src/Host/Host.csproj": "<a/>", "src/Orders.API/Orders.API.csproj": "<a/>", "src/Web/Web.csproj": "<a/>", "src/page/package.json": "{}",
		"src/Host/Program.cs":       host + "builder.AddProject<Projects.Web>(\"shop\").WithReference(orders);\nbuilder.AddNpmApp(\"ui\", \"../page\").WithReference(orders);\nbuilder.AddProject<Projects.Gone>(\"gone\").WithReference(orders);\n",
		"src/Orders.API/Program.cs": "app.MapGet(\"/Orders/{id}\", F);\n",
		"src/Web/Client.cs":         "class C(HttpClient http) { Task F() { return http.GetAsync(\"http://ordering/orders/1\"); } }\n",
	})
	check := func(what, want string) {
		t.Helper()
		storetest.Index(t, s, "all", root)
		g, err := query.Reader{Store: s}.Graph(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range g.Services() {
			got = append(got, fmt.Sprintf("%s>%s %.1f", e.From, e.To, e.Sure))
		}
		slices.Sort(got)
		if all := strings.Join(got, ", "); all != want {
			t.Errorf("%s:\ngot  %s\nwant %s", what, all, want)
		}
		if len(g.Lost) != 0 {
			t.Errorf("%s: lost %+v", what, g.Lost[0])
		}
	}
	check("first", "Web>Orders.API 1.0, page>Orders.API 0.5")
	storetest.Write(t, root, map[string]string{"src/Web/Other.cs": "class D { }\n"})
	check("another file is new", "Web>Orders.API 1.0, page>Orders.API 0.5")
	storetest.Write(t, root, map[string]string{"src/Host/Program.cs": host + "builder.AddNpmApp(\"ui\", \"../page\");\n"})
	check("no reference any more", "Web>Orders.API 1.0")
}
