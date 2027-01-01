package diff_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/diff"
	"github.com/b2pacific/crossripple/internal/storetest"
)

func TestFields(t *testing.T) {
	const (
		spring = "import org.springframework.web.bind.annotation.*;\nclass Items {\n  @GetMapping(\"/items/{id}\")\n  public ResponseEntity<List<Item>> one(@PathVariable String id) { return x; }\n  @PostMapping(\"/items\")\n  public void add(@RequestBody NewItem item) { }\n}\n"
		item   = "class Item extends Base {\n  private String name;\n  private int unitPrice;\n  @JsonIgnore private String secret;\n  private Maker maker;\n}\nclass Base { private Long id; }\nrecord Maker(String city) {}\nclass NewItem {\n  @NotNull private String name;\n  private String color;\n}\n"
		fast   = "from fastapi import FastAPI\nfrom pydantic import BaseModel, Field\napp = FastAPI()\nclass Item(BaseModel):\n    name: str\n    unitPrice: int\nclass NewItem(BaseModel):\n    name: str\n    color: str = 'red'\n@app.get('/items/{id}', response_model=Item)\ndef one(id): return load(id)\n@app.post('/items')\ndef add(item: NewItem, db: Session = Depends(db)): pass\n"
		goSrc  = "package main\nimport \"net/http\"\ntype Item struct {\n\tName string `json:\"name\"`\n\tPrice int `json:\"unitPrice\"`\n\tsecret int\n}\ntype NewItem struct {\n\tName string `json:\"name\" validate:\"required\"`\n}\nfunc main() {\n\thttp.HandleFunc(\"GET /items/{id}\", one)\n\thttp.HandleFunc(\"POST /items\", add)\n}\nfunc one(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(load()) }\nfunc load() (*Item, error) { return nil, nil }\nfunc add(w http.ResponseWriter, r *http.Request) {\n\tvar in NewItem\n\tjson.NewDecoder(r.Body).Decode(&in)\n}\n"
		js     = "const app = require('express')();\napp.get('/items/:id', (req, res) => {\n  res.json({ name: 'a', unitPrice: 1, maker: { city: 'x' } });\n});\n"
		net    = "[Route(\"items\")]\nclass ItemsController {\n  [HttpGet(\"{id}\")]\n  public ActionResult<Item> One(int id) { return x; }\n  [HttpPost]\n  public void Add([FromBody] NewItem item) { }\n}\nrecord Item(string Name, int UnitPrice);\nclass NewItem { public required string Name { get; set; }\n public string Color { get; set; } }\n"
		nest   = "import { Controller, Get } from '@nestjs/common';\ninterface Item { name: string; unitPrice: number; maker?: { city: string }[] }\n@Controller('items')\nexport class Items {\n  @Get(':id')\n  one(): Promise<Item> { return this.load(); }\n}\n"
		row    = "from fastapi import FastAPI\nfrom pydantic import BaseModel\napp = FastAPI()\nclass Item(BaseModel):\n    name: str\n    unitPrice: int\nclass Row(BaseModel):\n    unitPrice: int\n@app.get('/items/{id}')\ndef one(id: str) -> Item:\n    row: Row = load(id)\n    return convert(row)\n"
	)
	s := storetest.Open(t)
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	web := t.TempDir()
	storetest.Write(t, web, map[string]string{"requirements.txt": "requests",
		"web.py":  "import requests\n\ndef show(id):\n    item = requests.get(f'http://items/items/{id}').json()\n    return item['name'], item['unitPrice'], item['maker']['city']\n\ndef add():\n    requests.post('http://items/items', json={'name': 'a'})\n",
		"else.py": "def other(x):\n    return x['identity']\n"})
	reader := t.TempDir()
	storetest.Write(t, reader, map[string]string{"package.json": "{}", "read.ts": "import { Kafka } from 'kafkajs';\nasync function read() {\n  await consumer.subscribe({ topic: 'item-made' });\n  const { id, total } = JSON.parse(m); use(m.id);\n}\n"})
	storetest.Index(t, s, "reader", reader)
	storetest.Index(t, s, "web", web)

	for i, tc := range []struct {
		file, src, old, new, want string
	}{
		{"Items.java", spring + item, "private int unitPrice;", "private int cost;", "unitPrice removed show:5"},
		{"Items.java", spring + item, "private int unitPrice;", "private String unitPrice;", "unitPrice type show:5"},
		{"Items.java", spring + item, "private int unitPrice;", "private long unitPrice;", ""},
		{"Items.java", spring + item, "private int unitPrice;", "@JsonProperty(\"unitPrice\") private int cost;", ""},
		{"Items.java", spring + item, "String secret;", "String hidden;", ""},
		{"Items.java", spring + item, "record Maker(String city)", "record Maker(String town)", "maker.city removed show:5"},
		{"Items.java", spring + item, "private Maker maker;", "", "maker removed show:5"},
		{"Items.java", spring + item, "private Long id;", "", ""},
		{"Items.java", spring + item, "private String color;", "@NotNull private String color;", "color needed add"},
		{"Items.java", spring + item, "private String color;", "", ""},
		{"Items.java", spring + strings.ReplaceAll(item, "Item", "Item"), "List<Item>> one", "Set<Item>> one", ""},
		{"app.py", fast, "    unitPrice: int\n", "", "unitPrice removed show:5"},
		{"app.py", fast, "    unitPrice: int\n", "    cost: int = Field(alias='unitPrice')\n", ""},
		{"app.py", fast, "    unitPrice: int\n", "    unitPrice: Optional[str]\n", "unitPrice type show:5"},
		{"app.py", fast, "color: str = 'red'", "color: str", "color needed add"},
		{"app.py", fast, "color: str = 'red'", "color: str = 'red'\n    size: int = 1", ""},
		{"app.py", strings.ReplaceAll(row, "\n", "\r\n"), "    unitPrice: int\r\n", "", "unitPrice removed show:5"}, // as on Windows
		{"main.go", goSrc, "json:\"unitPrice\"", "json:\"cost\"", "unitPrice removed show:5"},
		{"main.go", goSrc, "secret int", "hidden int", ""},
		{"main.go", goSrc, "validate:\"required\"`\n", "validate:\"required\"`\n\tColor string `json:\"color\" validate:\"required\"`\n", "color needed add"},
		{"send.py", "from kafka import KafkaProducer\nclass Made:\n    id: str\n    total: int\ndef made(x):\n    producer.send('item-made', Made(x))\n", "total: int", "sum: int", "total removed read:4"},
		{"send.py", "from kafka import KafkaProducer\nclass Made:\n    id: str\n    total: int\ndef made(x):\n    producer.send('item-made', Made(x))\n", "id: str", "", "id removed read:4"},
		{"app.js", js, "unitPrice: 1", "cost: 1", "unitPrice removed show:5"},
		{"app.js", js, "unitPrice: 1", "unitPrice: '1'", "unitPrice type show:5"},
		{"app.js", js, "city: 'x'", "town: 'x'", "maker.city removed show:5"},
		{"app.js", js, "unitPrice: 1", "...more", ""},
		{"app.js", js, "{ name: 'a', unitPrice: 1, maker: { city: 'x' } }", "load()", ""},
		{"Items.cs", net, "int UnitPrice", "int Cost", "unitPrice removed show:5"},
		{"Items.cs", net, "public string Color", "public required string Color", "color needed add"},
		{"items.ts", nest, "unitPrice: number", "cost: number", "unitPrice removed show:5"},
		{"items.ts", nest, "{ city: string }", "{ town: string }", "maker.city removed show:5"},
	} {
		t.Run(fmt.Sprint(i, " ", tc.file), func(t *testing.T) {
			if !strings.Contains(tc.src, tc.old) {
				t.Fatal("the text to change is not there")
			}
			root := commit(t, map[string]string{tc.file: tc.src})
			storetest.Write(t, root, map[string]string{tc.file: strings.Replace(tc.src, tc.old, tc.new, 1)})
			r, err := diff.Run(t.Context(), s, rules, "items", root, "")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range r.Fields {
				for _, u := range f.Users {
					s := f.Field + " " + f.Change + " " + u.Symbol
					if u.Seen != nil {
						s += fmt.Sprint(":", u.Seen.Line)
					}
					got = append(got, s)
				}
			}
			if g := strings.Join(got, ", "); g != tc.want {
				t.Errorf("%q -> %q: %s, want %s", tc.old, tc.new, g, tc.want)
			}
			if r.Broken() != (tc.want != "") {
				t.Error("broken:", r.Broken())
			}
		})
	}
}
