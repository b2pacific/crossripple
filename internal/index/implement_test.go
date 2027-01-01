package index_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// The endpoints of a controller can be written at an interface that is in a
// library.
func TestImplemented(t *testing.T) {
	const head = "import org.springframework.web.bind.annotation.*;\n"
	s := storetest.Open(t)
	root := t.TempDir()
	files := map[string]string{
		"lib/pom.xml": "<a/>", "items/pom.xml": "<a/>", "users/pom.xml": "<a/>", "web/package.json": "{}",
		"lib/ItemApi.java": head + "@RequestMapping(\"items\")\npublic interface ItemApi extends Base {\n  @GetMapping(\"{id}\")\n  Item one(int id);\n  @DeleteMapping(\"{id}\")\n  void remove(int id);\n" +
			"  @GetMapping(\"/info\")\n  default String info() { return x; }\n}\n",
		"lib/Base.java":    head + "interface Base {\n  @GetMapping(\"/base\")\n  String base();\n}\n",
		"lib/UserApi.java": head + "@RequestMapping(\"/old\")\ninterface UserApi {\n  @GetMapping(\"/users\")\n  String all();\n}\n",
		"lib/Alone.java":   head + "interface Alone {\n  @GetMapping(\"/alone\")\n  String alone();\n}\n",
		"items/Items.java": head + "@RestController\nclass Items implements ItemApi {\n  public Item one(int id) { return load(id); }\n  @DeleteMapping(\"/gone/{id}\")\n  public void remove(int id) { }\n" +
			"  public String base() { return x; }\n  Item load(int id) { return x; }\n}\n",
		"items/Proxy.java":              head + "class Proxy implements ItemApi {\n  public Item one(int id) { return x; }\n}\n",
		"items/src/test/java/Fake.java": head + "@RestController\nclass Fake implements Alone {\n  public String alone() { return x; }\n}\n",
		"users/Users.java":              head + "@RestController\n@RequestMapping(\"/v2\")\nclass Users implements UserApi {\n  public String all() { return x; }\n}\n",
		"web/a.js":                      "function show(id) { return fetch('http://items/items/' + id); }\n",
	}
	storetest.Write(t, root, files)
	provided := func() string {
		t.Helper()
		storetest.Index(t, s, "shop", root)
		var out string
		if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(concat_ws(' ', f.service, l.key, coalesce(y.full_name, '(' || l.symbol || ')')), E'\n' ORDER BY f.service, l.key), '')
			FROM link l JOIN file f ON f.id = l.file_id LEFT JOIN symbol y ON y.id = l.symbol_id WHERE l.role = 'provides' AND NOT f.test`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	check := func(what, want string) {
		t.Helper()
		if got := provided(); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	const (
		items = "items DELETE /gone/{} Items.remove\nitems GET /base Items.base\nitems GET /items/{} Items.one\nitems GET /items/info (Items.info)\n"
		lib   = "lib GET /alone Alone.alone"
	)
	check("first", items+lib+"\nusers GET /v2/users Users.all")
	check("nothing changed", items+lib+"\nusers GET /v2/users Users.all")

	g, err := query.Reader{Store: s}.Graph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if e := g.Services(); len(e) != 1 || e[0].From != "web" || e[0].To != "items" {
		t.Errorf("%+v", e)
	}
	im, err := query.Reader{Store: s}.Impact(t.Context(), "", "load")
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, x := range im.Steps {
		steps = append(steps, x.Symbol)
	}
	if got := strings.Join(steps, " "); !strings.Contains(got, "Items.one") || !strings.Contains(got, "show") {
		t.Error("impact:", got)
	}

	// Only the file of the interface changes, and then only the one of the class.
	storetest.Write(t, root, map[string]string{"lib/UserApi.java": strings.Replace(files["lib/UserApi.java"], "\"/users\"", "\"/people\"", 1)})
	check("another path", items+lib+"\nusers GET /v2/people Users.all")
	storetest.Write(t, root, map[string]string{"users/Users.java": strings.Replace(files["users/Users.java"], "@RequestMapping(\"/v2\")\n", "", 1)})
	check("no path of its own", items+lib+"\nusers GET /old/people Users.all")
	if err := os.Remove(filepath.Join(root, "users/Users.java")); err != nil {
		t.Fatal(err)
	}
	check("nobody implements it", items+lib+"\nlib GET /old/people UserApi.all")
}
