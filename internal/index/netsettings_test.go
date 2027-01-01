package index_test

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"

	"github.com/b2pacific/crossripple/internal/storetest"
)

// Code gets an address by its key. If it is in a library, the programs that use
// it have the setting.
func TestNetSettings(t *testing.T) {
	s := storetest.Open(t)
	root := t.TempDir()
	wide := "\xff\xfe"
	for _, u := range utf16.Encode([]rune("class C { void F() { http.BaseAddress = new Uri(settings.Value.CartUrl); } }\r\n")) {
		wide += string(binary.LittleEndian.AppendUint16(nil, u))
	}
	storetest.Write(t, root, map[string]string{
		"Web/Web.csproj": "<a/>", "Shop/Shop.csproj": "<a/>", "Lib/Lib.csproj": "<a/>", "Login/Login.csproj": "<a/>",
		"Web/Program.cs":                  "c.BaseAddress = new Uri(builder.Configuration[\"Urls:Orders\"]);\n",
		"Web/Cart.cs":                     wide,
		"Web/appsettings.json":            `{"Urls": {"Orders": "http://localhost:5001", "Unused": "http://unused"}, "CartUrl": "http://cart"}`,
		"Web/appsettings.Production.json": `{"Urls": {"Orders": "http://orders"}}`,
		"Lib/Login.cs":                    "class L { void F() { o.Authority = jwt.Authority; } }\n",
		"Shop/appsettings.json":           `{"Jwt": {"Authority": "http://login"}}`,
		"Login/appsettings.json":          `{"A": {"Authority": "http://a"}, "B": {"Authority": "http://b"}}`, // it is not clear which
		"Web/Other.cs":                    "class O { void F() { o.Authority = jwt.Authority; } }\n",          // not in its own settings
	})
	check := func(what, want string) {
		t.Helper()
		storetest.Index(t, s, "all", root)
		var got string
		if err := s.QueryRow(t.Context(), `SELECT coalesce(string_agg(f.path || ' ' || l.host, ', ' ORDER BY f.path, l.host), '')
			FROM link l JOIN file f ON f.id = l.file_id WHERE l.rule = 'address-setting'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s:\ngot  %s\nwant %s", what, got, want)
		}
	}
	check("first", "Shop/appsettings.json login, Web/Cart.cs cart, Web/Program.cs localhost:5001, Web/Program.cs orders")
	storetest.Write(t, root, map[string]string{"Web/appsettings.Production.json": `{}`, "Shop/appsettings.json": `{"Jwt": {"Authority": "http://login2"}}`})
	check("other settings", "Shop/appsettings.json login2, Web/Cart.cs cart, Web/Program.cs localhost:5001")
}
