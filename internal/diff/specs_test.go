package diff_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/diff"
	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestSpecs(t *testing.T) {
	const (
		proto  = "syntax = \"proto3\";\npackage shop;\nservice Items {\n  rpc GetItem(GetItemRequest) returns (Item);\n}\nmessage GetItemRequest { string item_key = 1; }\nmessage Item {\n  string name = 1;\n  int32 unit_price = 2;\n  Maker maker = 3;\n}\nmessage Maker { string city = 1; }\n"
		server = "import grpc\nimport shop_pb2_grpc\nclass Items(shop_pb2_grpc.ItemsServicer):\n    def GetItem(self, request, context):\n        return load(request)\n"
		client = "import grpc\nimport shop_pb2_grpc\ndef show(channel):\n    stub = shop_pb2_grpc.ItemsStub(channel)\n    item = stub.GetItem(GetItemRequest(item_key='1'))\n    return item.name, item.unit_price, item.maker.city\n"
		open   = "openapi: 3.0.0\nservers: [{url: /api}]\npaths:\n  /things/{id}:\n    get:\n      responses: {'200': {content: {application/json: {schema: {$ref: 'thing.yaml'}}}}}\n  /things:\n    post:\n      requestBody: {content: {application/json: {schema: {properties: {title: {type: string}, colour: {type: string}}}}}}\n      responses: {'201': {description: ok}}\n"
		thing  = "type: object\nproperties:\n  title: {type: string}\n  unitPrice: {type: integer}\n"
		page   = "import requests\n\ndef load(id):\n    x = requests.get(f'http://things/api/things/{id}').json()\n    return x['title'], x['unitPrice']\n\ndef add():\n    requests.post('http://things/api/things', json={'title': 'a'})\n"
	)
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	py := func(name, text string) map[string]string {
		return map[string]string{"requirements.txt": "grpcio", name: text}
	}
	both := py("server.py", server)
	both["shop.proto"] = proto
	copied := py("client.py", client)
	copied["shop.proto"] = proto
	other := map[string]string{"openapi.yaml": open, "thing.yaml": thing}
	flask := map[string]string{"openapi.yaml": open, "thing.yaml": thing, "app.py": "from flask import Flask\napp = Flask(__name__)\n@app.get('/things/<id>')\ndef one(id): return load(id)\n@app.post('/things')\ndef add(): return save()\n"}
	clients := map[string]map[string]string{"client": py("client.py", client), "page": {"requirements.txt": "requests", "page.py": page}}
	// diff leaves the index as it is, so all cases with the same one can share it.
	fill := func(others map[string]map[string]string) *store.Store {
		s := storetest.Open(t)
		for n, files := range others {
			root := t.TempDir()
			storetest.Write(t, root, files)
			storetest.Index(t, s, n, root)
		}
		return s
	}
	users := fill(clients)
	withServer := fill(map[string]map[string]string{"client": clients["client"], "server": py("server.py", server)})
	withCopy := fill(map[string]map[string]string{"client": clients["client"], "server": both})

	for name, tc := range map[string]struct {
		index          *store.Store
		repo           map[string]string
		file, old, new string
		want           string
	}{
		"a field of the server is gone":     {users, both, "shop.proto", "  int32 unit_price = 2;\n", "", "unit_price removed show:6 100"},
		"it has another name":               {users, both, "shop.proto", "unit_price", "price", "unit_price renamed show:6 100"},
		"it has another number":             {users, both, "shop.proto", "unit_price = 2", "unit_price = 7", "unit_price number show:6 100"},
		"it has another type":               {users, both, "shop.proto", "int32 unit_price", "string unit_price", "unit_price type show:6 100"},
		"it has a type like the old one":    {users, both, "shop.proto", "int32 unit_price", "int64 unit_price", ""},
		"a field in a field":                {users, both, "shop.proto", "string city = 1;", "", "maker.city removed show:6 100"},
		"what has more fields is gone":      {users, both, "shop.proto", "  Maker maker = 3;\n", "", "maker removed show:6 100"},
		"a field of a request":              {users, both, "shop.proto", "item_key", "id", "item_key renamed show:5 100"},
		"a new field":                       {users, both, "shop.proto", "string name = 1;", "string name = 1; string more = 9;", ""},
		"a message has another name":        {users, both, "shop.proto", "Item {", "Item {} message Thing {", "name removed show:6 100, unit_price removed show:6 100, maker removed show:6 100"},
		"only the message has another name": {users, both, "shop.proto", "(Item);\n}\nmessage GetItemRequest { string item_key = 1; }\nmessage Item", "(Thing);\n}\nmessage GetItemRequest { string item_key = 1; }\nmessage Thing", ""},
		"a comment":                         {users, both, "shop.proto", "string name = 1;", "string name = 1; // string x = 2;", ""},
		"files that all share":              {withServer, map[string]string{"shop.proto": proto}, "shop.proto", "unit_price", "price", "unit_price renamed show:6 100"},
		"the server has a copy":             {withCopy, map[string]string{"shop.proto": proto}, "shop.proto", "unit_price", "price", "unit_price renamed show:6 60"},
		"nobody has the server":             {users, map[string]string{"shop.proto": proto}, "shop.proto", "unit_price", "price", "unit_price renamed show:6 100"},
		"a copy of a client":                {withServer, copied, "shop.proto", "unit_price", "price", ""},

		"openapi, a field in another file": {users, flask, "thing.yaml", "unitPrice", "price", "unitPrice removed load:5 95"},
		"openapi, another type":            {users, flask, "thing.yaml", "integer", "string", "unitPrice type load:5 95"},
		"openapi, a type like the old one": {users, flask, "thing.yaml", "integer", "number", ""},
		"openapi, needed now":              {users, flask, "openapi.yaml", "schema: {properties: {title", "schema: {required: [title, colour], properties: {title", "colour needed add 95"},
		"openapi, not in requests":         {users, flask, "openapi.yaml", ", colour: {type: string}", "", ""},
		"openapi, nothing is known now":    {users, flask, "openapi.yaml", "thing.yaml", "https://x.example/thing.yaml", ""},
		"openapi, without the server":      {users, other, "thing.yaml", "unitPrice", "price", "unitPrice removed load:5 100"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(tc.repo[tc.file], tc.old) {
				t.Fatal("the text to change is not there")
			}
			root := commit(t, tc.repo)
			storetest.Write(t, root, map[string]string{tc.file: strings.ReplaceAll(tc.repo[tc.file], tc.old, tc.new)})
			r, err := diff.Run(t.Context(), tc.index, rules, "things", root, "")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range r.Fields {
				for _, u := range f.Users {
					x := f.Field + " " + f.Change + " " + u.Symbol
					if u.Seen != nil {
						x += fmt.Sprint(":", u.Seen.Line)
					}
					got = append(got, fmt.Sprintf("%s %.0f", x, 100*u.Sure))
				}
			}
			want := []string{}
			if tc.want != "" {
				want = strings.Split(tc.want, ", ")
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got %q\nwant %q", got, want)
			}
			if r.Broken() != (tc.want != "") {
				t.Error("broken:", r.Broken())
			}
		})
	}
}
