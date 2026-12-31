package contract

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func describe(c Content) string {
	var out []string
	for _, f := range c.Fields {
		s := f.Name + " " + f.Kind
		if f.Number > 0 {
			s += fmt.Sprint(" ", f.Number)
		}
		if f.Needed {
			s += " needed"
		}
		out = append(out, fmt.Sprintf("%s %s:%d", s, f.File, f.Line))
	}
	if len(c.Open) > 0 {
		out = append(out, fmt.Sprintf("open %q", c.Open))
	}
	return strings.Join(out, ", ")
}

func TestOperations(t *testing.T) {
	files := map[string]string{
		"api/shop.proto": `syntax = "proto3";
package shop.v1;
import "common/money.proto"; // and not the other copy
import "google/protobuf/timestamp.proto";
option (x) = { url: "https://a.example/;" };
/* message Old {
} */
service Items {
  rpc Get(GetRequest) returns (stream .shop.v1.Item) { option (google.api.http) = { get: "/items/{id}" }; }
  rpc Odd(other.Thing) returns (Item);
}
message GetRequest { string id = 1 [(rule) = "a;b}"]; reserved 2, 3; }
message Item {
  enum Size { SMALL = 0; }
  message Part { string name = 1; Item in = 2; }
  oneof price { Money money = 1; int64 cents = 2; }
  repeated Part parts = 3; map<string, int32> stock = 4;
  Size size = 5; google.protobuf.Timestamp made = 6;
}
`,
		"api/common/money.proto":   "package shop;\nmessage Money { string unit = 1; }\n",
		"old/common/money.proto":   "package shop;\nmessage Money { string wrong = 1; }\n",
		"broken.proto":             "service A { rpc B(C) returns (C); } message C { string = ; } } message {{ enum",
		"spec/schemas/common.yaml": "Maker:\n  type: object\n  properties:\n    city: {type: string}\n",
		"spec/openapi.yaml": `openapi: 3.1.0
servers: [{url: https://x.example/v1}]
paths:
  /items/{id}:
    parameters: [{name: id, in: path, required: true}, {name: lang, in: query, required: true, schema: {type: string}}]
    get:
      responses:
        "200": {$ref: '#/components/responses/One'}
        "404": {content: {application/json: {schema: {type: object, properties: {error: {type: string}}}}}}
    post:
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Item'}}}}
      responses: {default: {description: nothing}}
components:
  responses:
    One: {content: {text/plain: {schema: {type: string}}, application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Item'}}}}}
  schemas:
    Base: {type: object, properties: {id: {type: integer, readOnly: true}, secret: {type: string, writeOnly: true}}}
    Item:
      allOf: [{$ref: '#/components/schemas/Base'}, {required: [name, id]}]
      properties:
        name: {type: [string, 'null']}
        maker: {$ref: 'schemas/common.yaml#/Maker'}
        next: {$ref: '#/components/schemas/Item'}
        more: {$ref: 'https://x.example/more.json'}
`,
		"old.json": `{"swagger": "2.0", "basePath": "/v1", "paths": {"/a": {"post": {
"parameters": [{"in": "body", "name": "x", "schema": {"$ref": "#/definitions/A"}}, {"in": "query", "name": "q", "type": "integer"}],
"responses": {"201": {"schema": {"$ref": "#/definitions/A"}}}}}},
"definitions": {"A": {"required": ["b"], "properties": {"b": {"type": "boolean"}}}}}`,
		"none.yaml": "a: 1\n",
	}
	protos := []string{"api/shop.proto", "old/common/money.proto", "api/common/money.proto", "broken.proto"}
	got := map[string]string{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		all, whole := Operations(p, protos, func(p string) string { return files[p] })
		if !whole {
			t.Error(p, "is whole")
		}
		for _, o := range all {
			got[o.Key+" <"] = describe(o.Request)
			got[o.Key+" >"] = describe(o.Answer)
		}
	}
	p, y := "api/shop.proto", "spec/openapi.yaml"
	item := "money message 1 " + p + ":16, money.unit text 1 api/common/money.proto:2, cents varint 2 " + p + ":16, parts repeated message 3 " + p + ":17, parts.name text 1 " + p + ":15, parts.in message 2 " + p + ":15, " +
		"stock map varint 4 " + p + ":17, size varint 5 " + p + ":18, made message 6 " + p + `:18, open ["parts.in."]`
	want := map[string]string{
		"Items/Get <":        "id text 1 " + p + ":12",
		"Items/Get >":        item,
		"Items/Odd <":        `open [""]`,
		"Items/Odd >":        item,
		"A/B <":              "",
		"A/B >":              "",
		"GET /v1/items/{} <": "lang text needed " + y + ":5",
		"GET /v1/items/{} >": "id number " + y + ":17, name text " + y + ":21, maker object " + y + ":22, maker.city text spec/schemas/common.yaml:4, next object " + y + ":23, more  " + y + `:24, open ["next." "more."]`,
		"POST /v1/items/{} <": "lang text needed " + y + ":5, secret text " + y + ":17, name text needed " + y + ":21, maker object " + y + ":22, maker.city text spec/schemas/common.yaml:4, next object " + y + ":23, more  " + y +
			`:24, open ["next." "more."]`,
		"POST /v1/items/{} >": `open [""]`,
		"POST /v1/a <":        "b bool needed old.json:4, q number old.json:2",
		"POST /v1/a >":        "b bool old.json:4",
	}
	for k := range want {
		if got[k] != want[k] {
			t.Errorf("%s\n got %s\nwant %s", k, got[k], want[k])
		}
	}
	if len(got) != len(want) {
		t.Error(slices.Sorted(maps.Keys(got)))
	}
}

// Text that is broken, or that refers to itself in many ways, must not take long.
func TestOperationsEnd(t *testing.T) {
	var schemas, messages strings.Builder
	for i := range 14 {
		fmt.Fprintf(&schemas, "    S%d: {allOf: [", i)
		fmt.Fprintf(&messages, "message M%d {", i)
		for j := range 14 {
			fmt.Fprintf(&schemas, "{$ref: '#/components/schemas/S%d'},", j)
			fmt.Fprintf(&messages, "M%d f%d = %d;", j, j, j+1)
		}
		schemas.WriteString("]}\n")
		messages.WriteString("}\n")
	}
	for name, tc := range map[string]struct{ file, text string }{
		"a bracket too much":            {"a.proto", "] message A { string a = 1; }"},
		"a bracket too much in service": {"a.proto", "service A { ] rpc B(C) returns (C); }"},
		"a bracket too much in message": {"a.proto", "message A { ] string a = 1; }"},
		"messages in each other":        {"a.proto", "service A { rpc B(M0) returns (M1); }\n" + messages.String()},
		"schemas in each other":         {"a.yaml", "openapi: 3.0.0\npaths: {/a: {get: {responses: {'200': {content: {application/json: {schema: {$ref: '#/components/schemas/S0'}}}}}}}}\ncomponents:\n  schemas:\n" + schemas.String()},
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				Operations(tc.file, []string{"a.proto"}, func(string) string { return tc.text })
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("it does not end")
			}
		})
	}
}

func TestWhole(t *testing.T) {
	for text, want := range map[string]string{
		"openapi: 3.0.0\npaths: {/a: {get: {}}}":                                         "GET /a true",
		"openapi: 3.0.0\npaths: {/a: {$ref: 'b.yaml#/a'}}":                               "POST /a true",
		"openapi: 3.0.0\npaths: {/a: {$ref: 'https://x.example/b.yaml'}, /b: {get: {}}}": "GET /b false",
		"openapi: 3.0.0\npaths: {$ref: 'none.yaml'}":                                     " false",
		"openapi: 3.0.0\npaths: {/a: {get: {}}":                                          " false",
	} {
		all, whole := Operations("a.yaml", nil, func(p string) string {
			return map[string]string{"a.yaml": text, "b.yaml": "a: {post: {}}"}[p]
		})
		key := ""
		for _, o := range all {
			key += o.Key
		}
		if got := fmt.Sprint(key, " ", whole); got != want {
			t.Errorf("%s\n got %q, want %q", text, got, want)
		}
	}
}

func FuzzOperations(f *testing.F) {
	f.Add("syntax = \"proto3\"; import \"a.proto\"; service A { rpc B(C) returns (stream C) {} } message C { map<string, C> c = 1; oneof x { int32 y = 2; } }")
	f.Add("openapi: 3.0.0\npaths:\n  /a: {get: {responses: {200: {content: {json: {schema: &a {properties: {b: {$ref: '#/paths'}}, items: *a}}}}}}}\n")
	f.Add("] service A { ] rpc B(C) returns (C); } message C { ] C c = 1; }")
	f.Fuzz(func(_ *testing.T, text string) {
		for _, p := range []string{"a.proto", "a.yaml"} {
			Operations(p, []string{"a.proto"}, func(string) string { return text })
		}
	})
}
