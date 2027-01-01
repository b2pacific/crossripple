package index_test

import (
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/query"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// The server and the callers of Dubbo can be in other repositories, as both name
// the interface. Another interface can have the same name.
func TestDubbo(t *testing.T) {
	const (
		server = "import org.apache.dubbo.config.annotation.DubboService;\n"
		client = "import org.apache.dubbo.config.annotation.DubboReference;\n"
	)
	s := storetest.Open(t)
	for name, files := range map[string]map[string]string{
		"carts": {"Carts.java": server + "import api.Carts;\n@DubboService\nclass CartsImpl extends Base implements Carts {\n  public int count() { return load(); }\n  private int load() { return 1; }\n}\n"},
		"other": {"Carts.java": server + "import old.Carts;\n@DubboService\nclass CartsImpl implements Carts {\n  public int count() { return 2; }\n}\n"},
		"web":   {"Page.java": client + "import api.*;\nclass Page {\n  @DubboReference Carts carts;\n  int show() { return carts.count(); }\n  int save() { return carts.saveAll(); }\n}\n"},
	} {
		root := t.TempDir()
		storetest.Write(t, root, files)
		storetest.Index(t, s, name, root)
	}
	g, err := query.Reader{Store: s}.Graph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if e := g.Services(); len(e) != 1 || e[0].From != "web" || e[0].To != "carts" || strings.Join(e[0].Keys, " ") != "Carts/* Carts/count" {
		t.Errorf("%+v", e)
	}
	im, err := query.Reader{Store: s}.Impact(t.Context(), "", "CartsImpl.load")
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, x := range im.Steps {
		steps = append(steps, x.Repo+":"+x.Symbol)
	}
	if got := strings.Join(steps, " "); got != "carts:CartsImpl.load carts:CartsImpl.count web:Page.show" {
		t.Error("impact:", got)
	}
}
