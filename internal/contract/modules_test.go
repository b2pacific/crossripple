package contract

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/source"
)

// repo extracts the links of files that know each other. It shows the file, the
// role, the key and the host.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	consts := Consts{}
	names := slices.Sorted(maps.Keys(files))
	for _, p := range names {
		f := source.Parse(p, []byte(files[p]))
		for _, c := range append(f.Consts(), rules.Shared(f)...) {
			consts[c.Name] = append(consts[c.Name], c)
		}
	}
	var out []string
	for _, p := range names {
		for _, l := range rules.Extract(source.Parse(p, []byte(files[p])), consts) {
			if l.Role == IsType {
				continue // no contract
			}
			s := p + " " + l.Key
			if l.Host != "" {
				s += " @" + l.Host
			}
			if l.Open {
				s += " open"
			}
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func TestMounts(t *testing.T) {
	const router = "const router = require('express').Router();\nrouter.get('/:id', show);\nrouter.route('/').post(add);\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"express in one file": {map[string]string{"a.js": "const express = require('express');\n" + router + "const app = express();\napp.use(express.json());\napp.use('/api/orders', auth, router);\napp.get('/health', ok);\n"},
			"a.js GET /api/orders/{}\na.js GET /health\na.js POST /api/orders"},
		"express with require": {map[string]string{
			"src/app.js":           "const express = require('express');\nconst app = express();\nconst orders = require('./routes/orders');\napp.use('/api/orders', orders);\napp.use('/api/users', require('./routes/users.js'));\n",
			"src/routes/orders.js": router + "module.exports = router;\n",
			"src/routes/users.js":  router + "module.exports = router\n",
			"src/routes/other.js":  router + "module.exports = router;\n",
		}, "src/routes/orders.js GET /api/orders/{}\nsrc/routes/orders.js POST /api/orders\nsrc/routes/other.js GET /{}\nsrc/routes/other.js POST /\nsrc/routes/users.js GET /api/users/{}\nsrc/routes/users.js POST /api/users"},
		"express with import, in more steps": {map[string]string{
			"src/app.ts":          "import express from 'express';\nimport api from '@/api';\nconst app = express();\napp.use(['/v1', '/v2'], api);\n",
			"src/api/index.ts":    "import { Router } from 'express';\nimport { itemRouter as items, makeUsers } from './items';\nconst api = Router();\napi.use('/items', items);\napi.use('/users', makeUsers(db));\nexport default api;\n",
			"src/api/items.ts":    "import { Router } from 'express';\nexport const itemRouter = Router();\nitemRouter.get('/:id', show);\nexport function makeUsers(db) {\n  const router = Router();\n  router.get('/:id', show);\n  return router;\n}\n",
			"other/src/api/it.ts": "import { Router } from 'express';\nexport const itemRouter = Router();\nitemRouter.get('/no', show);\n",
		}, "other/src/api/it.ts GET /no\nsrc/api/items.ts GET /v1/items/{}\nsrc/api/items.ts GET /v1/users/{}\nsrc/api/items.ts GET /v2/items/{}\nsrc/api/items.ts GET /v2/users/{}"},
		"fastapi": {map[string]string{
			"shop/app/main.py":            "from fastapi import FastAPI\nfrom app.config import settings\nfrom app.routers import (\n    orders,  # comment\n    users as people,\n)\nfrom .routers.items import router as items_router\napp = FastAPI()\napp.include_router(orders.router, prefix='/orders')\napp.include_router(people.router, prefix=settings.API_V1)\napp.include_router(items_router)\n",
			"shop/app/config.py":          "class Settings:\n    API_V1: str = '/api/v1'\n",
			"shop/app/routers/orders.py":  "from fastapi import APIRouter\nrouter = APIRouter()\n@router.get('/{id}')\ndef show(id): pass\n",
			"shop/app/routers/users.py":   "from fastapi import APIRouter\nrouter = APIRouter(prefix='/users')\n@router.get('/{id}')\ndef show(id): pass\n",
			"shop/app/routers/items.py":   "from fastapi import APIRouter\nrouter = APIRouter(prefix='/items')\n@router.get('/{id}')\ndef show(id): pass\n",
			"other/app/routers/orders.py": "from fastapi import APIRouter\nrouter = APIRouter()\n@router.get('/other')\ndef show(id): pass\n",
		}, "other/app/routers/orders.py GET /other\nshop/app/routers/items.py GET /items/{}\nshop/app/routers/orders.py GET /orders/{}\nshop/app/routers/users.py GET /api/v1/users/{}"},
		"flask": {map[string]string{
			"app/__init__.py": "from flask import Flask\ndef create_app():\n    app = Flask(__name__)\n    from .orders import bp\n    from . import users\n    app.register_blueprint(bp, url_prefix='/new')\n    app.register_blueprint(users.bp)\n    return app\n",
			"app/orders.py":   "from flask import Blueprint\nbp = Blueprint('orders', __name__, url_prefix='/old')\n@bp.route('/<id>')\ndef show(id): pass\n",
			"app/users.py":    "from flask import Blueprint\nbp = Blueprint('users', __name__, url_prefix='/users')\n@bp.get('/<id>')\ndef show(id): pass\n",
		}, "app/orders.py GET /new/{}\napp/users.py GET /users/{}"},
		"routers in a circle, which only has to end": {map[string]string{"a.js": "const { Router } = require('express');\nconst a = Router(), bRouter = Router();\na.use('/a', bRouter);\nbRouter.use('/b', a);\nbRouter.use('/c', bRouter);\nbRouter.get('/x', f);\n"},
			"a.js GET /b/a/b/a/b/a/x"},
	} {
		if got := repo(t, tc.files); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", name, got, tc.want)
		}
	}
}

func TestClients(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"axios in one file": {map[string]string{"a.ts": "import axios from 'axios';\nconst orders = axios.create({ baseURL: 'http://orders:8080/v1' });\nconst other = axios.create({ baseURL: process.env.OTHER_URL });\nconst plain = axios.create({ timeout: 1 });\nexport const f = () => { orders.get('/items/1'); orders.get('items'); other.get('/x'); orders.get('https://stock/y'); plain.get('/z'); };\n"},
			"a.ts GET /v1/items @orders\na.ts GET /v1/items/{} @orders\na.ts GET /x open\na.ts GET /y @stock"},
		"axios of another file": {map[string]string{
			"src/lib/api.ts":   "import axios from 'axios';\nconst api = axios.create({ baseURL: process.env.API || 'http://orders' });\nexport const stock = axios.create({ baseURL: 'http://stock' });\nexport default api;\n",
			"src/lib/users.ts": "import axios from 'axios';\nexport default axios.create({\n  baseURL: 'http://users',\n});\n",
			"src/pages/a.ts":   "import api, { stock } from '../lib/api';\nimport users from '@/lib/users';\nexport const f = () => { api.get('/a'); stock.post('/b'); users.get('/c'); };\n",
		}, "src/pages/a.ts GET /a @orders\nsrc/pages/a.ts GET /c @users\nsrc/pages/a.ts POST /b @stock"},
		"httpx": {map[string]string{"a.py": "import httpx\nclient = httpx.Client(base_url='http://orders:8080')\nclass A:\n    def __init__(self):\n        self.stock = httpx.Client(base_url=STOCK)\n    def f(self):\n        client.get('/items/1')\n        self.stock.get('/s')\nasync def g():\n    async with httpx.AsyncClient(base_url='http://users') as c:\n        await c.get('/u')\n"},
			"a.py GET /items/{} @orders\na.py GET /s open\na.py GET /u @users"},
		"go with a context": {map[string]string{"a.go": "package a\nfunc f() { client.Get(ctx, \"http://orders/orders/1\") }\n"},
			"a.go GET /orders/{} @orders"},
		"feign below a path": {map[string]string{"A.java": "import org.springframework.cloud.openfeign.FeignClient;\n@FeignClient(\"orders\")\n@RequestMapping(\"/api\")\ninterface A { @GetMapping(\"/x\") X x(); }\n"},
			"A.java GET /api/x @orders"},
		"feign with a path": {map[string]string{"A.java": "import org.springframework.cloud.openfeign.FeignClient;\n@FeignClient(name = \"orders\", path = \"v1/orders\")\ninterface A {\n  @GetMapping(\"list\") X x();\n  @PostMapping X add();\n}\n",
			"B.java": "import org.springframework.cloud.openfeign.FeignClient;\n@FeignClient(\"stock\")\ninterface B {\n  @GetMapping(\"items\") X x();\n  @GetMapping X all();\n}\n"},
			"A.java GET /v1/orders/list @orders\nA.java POST /v1/orders @orders\nB.java GET /items @stock"},
	} {
		if got := repo(t, tc.files); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", name, got, tc.want)
		}
	}
}

func TestRoutesOfMethods(t *testing.T) {
	got := repo(t, map[string]string{"A.cs": `[Route("api/[controller]")]
class OrdersController {
  [HttpGet("/health/{id}")] public X A() {}
  [HttpGet("~/ready")] public X B() {}
  [HttpPost][Route("{id}/pay")] public X C() {}
  [HttpPut] public X D() {}
  [Route("any")] public X E() {}
  [HttpDelete("[action]")] public X Drop() {}
}`})
	want := "A.cs ANY /api/orders/any\nA.cs DELETE /api/orders/drop\nA.cs GET /health/{}\nA.cs GET /ready\nA.cs POST /api/orders/{}/pay\nA.cs PUT /api/orders"
	if got != want {
		t.Errorf("%s\n\nwant:\n%s", got, want)
	}
}

func TestGoKafka(t *testing.T) {
	rules, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ src, want string }{
		"kafka-go": {`import "github.com/segmentio/kafka-go"
const topic = "paid"
func w() { w := &kafka.Writer{Topic: topic}; w.WriteMessages(ctx, []kafka.Message{{Topic: "a"}, {Topic: "b"}}...) }
func r() { kafka.NewReader(kafka.ReaderConfig{Topic: "paid"}); kafka.NewReader(kafka.ReaderConfig{GroupTopics: []string{"c", "d"}}) }`,
			"provides paid in w\nprovides a in w\nprovides b in w\nuses paid in r\nuses c in r\nuses d in r"},
		"sarama": {`import "github.com/IBM/sarama"
func w() { p.SendMessage(&sarama.ProducerMessage{Topic: "paid"}) }
func r() { group.Consume(ctx, []string{"paid"}, h) }`, "provides paid in w\nuses paid in r"},
		"confluent": {`import "github.com/confluentinc/confluent-kafka-go/v2/kafka"
func w() { topic := "paid"; p.Produce(&kafka.Message{TopicPartition: kafka.TopicPartition{Topic: &topic}}, nil) }
func r() { c.SubscribeTopics([]string{"paid"}, nil) }`, "provides paid in w\nuses paid in r"},
	} {
		var out []string
		for _, l := range rules.Extract(source.Parse("a.go", []byte("package a\n"+tc.src)), Consts{}) {
			out = append(out, string(l.Role)+" "+l.Key+" in "+l.Symbol)
		}
		if got := strings.Join(out, "\n"); got != tc.want {
			t.Errorf("%s:\n%s\n\nwant:\n%s", name, got, tc.want)
		}
	}
}
