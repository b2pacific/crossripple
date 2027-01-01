package index_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// On the computer of a developer, only the port says which program it is.
func TestPorts(t *testing.T) {
	s := storetest.Open(t)
	launch := func(port string) string {
		return `{"profiles": {"a": {"applicationUrl": "http://localhost:` + port + `"}}}`
	}
	server := func(path string) string { return "app.MapGet(\"" + path + "/{id}\", F);\n" }
	const settings = "Properties/launchSettings.json"
	root := t.TempDir()
	storetest.Write(t, root, map[string]string{
		"Gate/Gate.csproj": "<a/>", "Orders/Orders.csproj": "<a/>", "Users/Users.csproj": "<a/>", "Page/Page.csproj": "<a/>",
		"Gate/" + settings: launch("5000"), "Orders/" + settings: launch("5001"), "Users/" + settings: launch("5002"),
		"Orders/Program.cs": server("/api/orders"), "Users/Program.cs": server("/api/users"),
		"Gate/appsettings.json": `{"ReverseProxy": {"Routes": {"o": {"ClusterId": "o", "Match": {"Path": "/o/{**all}"}, "Transforms": [{"PathPattern": "/api/orders/{**all}"}]},
			"u": {"ClusterId": "u", "Match": {"Path": "/u/{**all}"}}},
			"Clusters": {"o": {"Destinations": {"a": {"Address": "http://localhost:5001"}}}, "u": {"Destinations": {"a": {"Address": "http://localhost:5999"}}}}}}`,
		"Page/Client.cs": "class C { void Set() { http.BaseAddress = new(\"http://localhost:5000\"); } Task F() { return http.GetAsync(\"/o/1\"); } }\n",
	})
	// Another repository can have another program with the same port.
	other := t.TempDir()
	storetest.Write(t, other, map[string]string{"Bill/Bill.csproj": "<a/>", "Bill/" + settings: launch("5999"), "Bill/Program.cs": server("/bill")})
	storetest.Index(t, s, "other", other)
	check := func(what, want string) {
		t.Helper()
		storetest.Index(t, s, "all", root)
		g, err := query.Reader{Store: s}.Graph(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range g.Services() {
			got = append(got, fmt.Sprintf("%s>%s %.2f", e.From, e.To, e.Sure))
		}
		slices.Sort(got)
		if all := strings.Join(got, ", "); all != want {
			t.Errorf("%s:\ngot  %s\nwant %s", what, all, want)
		}
	}
	check("first", "Gate>Orders 1.00, Page>Gate 1.00, Page>Orders 1.00")
	storetest.Write(t, root, map[string]string{"Users/" + settings: launch("5001")})
	check("two have the port", "Page>Gate 1.00, Page>Orders 1.00")
}
