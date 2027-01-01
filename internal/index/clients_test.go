package index_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// A client of Feign can be in a library. Its requests count for the functions that
// make them.
func TestSharedClients(t *testing.T) {
	const (
		web   = "import org.springframework.web.bind.annotation.*;\n"
		feign = web + "import org.springframework.cloud.openfeign.FeignClient;\n"
	)
	s := storetest.Open(t)
	root := t.TempDir()
	files := map[string]string{
		"lib/pom.xml": "<a/>", "items/pom.xml": "<a/>", "shop/pom.xml": "<a/>", "admin/pom.xml": "<a/>",
		// The server implements the client, and both inherit from Base.
		"lib/src/lib/ItemApi.java": "package lib;\n" + feign + "@FeignClient(value = \"items\", path = \"item\")\npublic interface ItemApi extends Base<Item> {\n  @GetMapping(\"{id}\")\n  Item one(int id);\n  @GetMapping(\"never\")\n  Item never();\n}\n",
		"lib/src/lib/Base.java":    "package lib;\n" + web + "public interface Base<T> {\n  @PostMapping(\"/find\")\n  T find(T t);\n}\n",
		"items/Items.java":         web + "import lib.ItemApi;\n@RestController\n@RequestMapping(\"/item\")\nclass Items implements ItemApi {\n  public Item one(int id) { return x; }\n  public Item never() { return x; }\n  public Item find(Item i) { return x; }\n}\n",
		// The library uses this one itself, and nobody uses the next.
		"lib/src/lib/OwnApi.java":   "package lib;\n" + feign + "@FeignClient(\"own\")\ninterface OwnApi {\n  @GetMapping(\"/own\")\n  String own();\n}\n",
		"lib/src/lib/Own.java":      "package lib;\nclass Own {\n  OwnApi api;\n  String f() { return api.own(); }\n}\n",
		"lib/src/lib/AloneApi.java": "package lib;\n" + feign + "@FeignClient(\"alone\")\ninterface AloneApi {\n  @GetMapping(\"/alone\")\n  String alone();\n}\n",
		// Two names for clients in one function, and a class with the same name.
		"shop/src/shop/Cart.java":    "package shop;\nimport lib.*;\nclass Cart {\n  private final ItemApi items;\n  Cart(ItemApi items) { this.items = items; }\n  Item add(int id) { return this.items.one(id); }\n  Item both(Repo repo) { repo.find(1); return items.find(null); }\n}\n",
		"admin/src/admin/Page.java":  "package admin;\nclass Page {\n  ItemApi items;\n  Item show() { return items.one(1); }\n}\n",
		"admin/src/admin/Users.java": "package admin;\nclass Users {\n  UserClient users;\n  String all() { return users.all(); }\n  String own() { return users.me(); }\n}\n",
		// The client of a program extends an interface that the server has too.
		"admin/src/admin/UserClient.java": "package admin;\n" + feign + "@FeignClient(\"users\")\ninterface UserClient extends lib.UserApi {\n  @GetMapping(\"/me\")\n  String me();\n}\n",
		"lib/src/lib/UserApi.java":        "package lib;\n" + web + "@RequestMapping(\"/users\")\npublic interface UserApi {\n  @GetMapping\n  String all();\n}\n",
	}
	storetest.Write(t, root, files)
	check := func(what string, want ...string) {
		t.Helper()
		storetest.Index(t, s, "shop", root)
		var got string
		if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(concat_ws(' ', f.service, l.role, l.key, l.host, l.symbol, l.line::text, CASE WHEN l.symbol_id IS NULL THEN 'no symbol' END), E'\n' ORDER BY l.role DESC, f.service, l.key COLLATE "C", l.symbol), '')
			FROM link l JOIN file f ON f.id = l.file_id WHERE l.role IN ('provides', 'uses')`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if want := strings.Join(want, "\n"); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	admin := "admin uses GET /me users UserClient.me 6\nadmin uses GET /users users Users.all 4"
	lib := "lib uses GET /alone alone AloneApi.alone 6\nlib uses GET /own own OwnApi.own 6"
	shop := "shop uses GET /item/{} items Cart.add 6\nshop uses POST /item/find items Cart.both 7"
	items := "items provides GET /item/never  Items.never 7\nitems provides GET /item/{}  Items.one 6\nitems provides POST /item/find  Items.find 8"
	users := "lib provides GET /users  UserApi.all 5"
	check("first", admin, lib, shop, items, users)
	check("nothing changed", admin, lib, shop, items, users)

	im, err := query.Reader{Store: s}.Impact(t.Context(), "", "Items.one")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(im.Services, " "); !strings.Contains(got, "shop") {
		t.Errorf("impact: %q", got)
	}

	// Only the file of the client changes, and then only the one of its user.
	storetest.Write(t, root, map[string]string{"lib/src/lib/ItemApi.java": strings.Replace(files["lib/src/lib/ItemApi.java"], "path = \"item\"", "path = \"v2\"", 1)})
	check("another path", admin, lib, strings.ReplaceAll(shop, "/item/", "/v2/"), items, users)
	storetest.Write(t, root, map[string]string{"lib/src/lib/ItemApi.java": files["lib/src/lib/ItemApi.java"]})
	if err := os.Remove(filepath.Join(root, "items/Items.java")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "shop/src/shop/Cart.java")); err != nil {
		t.Fatal(err)
	}
	check("nobody uses it", admin, "lib uses GET /alone alone AloneApi.alone 6\nlib uses GET /item/never items ItemApi.never 8\nlib uses GET /item/{} items ItemApi.one 6\nlib uses GET /own own OwnApi.own 6\nlib uses POST /item/find items ItemApi.find 4 no symbol",
		"lib provides GET /users  UserApi.all 5\nlib provides POST /find  Base.find 4")
}
