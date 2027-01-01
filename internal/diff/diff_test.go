package diff_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/diff"
	"github.com/b2pacific/crossripple/internal/storetest"
)

const stock = `package main

import "net/http"

func main() {
	http.HandleFunc("GET /items/{id}", showItem)
	http.HandleFunc("GET /unused", nobody)
}

func showItem(w http.ResponseWriter, r *http.Request) { quantity(r.PathValue("id")) }

func quantity(id string) int { return 1 }

func nobody(w http.ResponseWriter, r *http.Request) {}
`

const orders = `from fastapi import FastAPI
import httpx
app = FastAPI()

@app.post("/orders")
def create_order(order):
    producer.send("order-created", order) # kafka

def check_stock(item):
    return httpx.get(f"http://stock/items/{item}")

def old():
    return httpx.get("http://stock/was/lost")
`

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

// commit makes a repository with one commit on main.
func commit(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	storetest.Write(t, root, files)
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "one")
	return root
}

func TestRun(t *testing.T) {
	s := storetest.Open(t)
	web := t.TempDir()
	storetest.Write(t, web, map[string]string{
		"package.json": "{}",
		"mail.ts":      "import { Kafka } from 'kafkajs';\nasync function listen() {\n  await consumer.subscribe({ topic: 'order-created' });\n}\n",
	})
	storetest.Index(t, s, "web", web)
	page := t.TempDir()
	storetest.Write(t, page, map[string]string{"requirements.txt": "requests", "page.py": "import requests\ndef show(id):\n    requests.get(f'http://cart/cart/{id}')\ndef add():\n    requests.post('http://cart/cart')\n"})
	storetest.Index(t, s, "page", page)
	at := map[string]string{
		"stock": commit(t, map[string]string{"go.mod": "module stock", "main.go": stock, "README.md": "text"}),
		"cart": commit(t, map[string]string{"package.json": "{}", "app.js": "const app = require('express')();\napp.get('/cart/:id', (req, res) => { res.json(1); });\n" +
			"app.post('/cart', auth, wrap(async (req, res) => { load(); }));\nfunction load() { return 'a'; }\n"}),
		"orders": commit(t, map[string]string{"requirements.txt": "fastapi", "app.py": orders}),
	}
	const dubbo = "package a;\nimport org.apache.dubbo.config.annotation.*;\n"
	at["rates"] = commit(t, map[string]string{"pom.xml": "<a/>", "Rates.java": dubbo + "@DubboService\npublic class RatesImpl implements api.Rates {\n  public int rate() { return 1; }\n  public int old() { return 1; }\n}\n"})
	at["bank"] = commit(t, map[string]string{"pom.xml": "<a/>", "Bank.java": dubbo + "class Bank {\n  @DubboReference api.Rates rates;\n  int pay() { return rates.rate(); }\n}\n"})
	const bindings = "spring.cloud.stream.bindings."
	at["till"] = commit(t, map[string]string{"pom.xml": "<a/>", "application.properties": bindings + "paid-out-0.destination=paid\n",
		"Till.java": "import org.springframework.cloud.stream.function.StreamBridge;\nclass Till {\n  void pay() { streamBridge.send(\"paid-out-0\", x); }\n}\n"})
	at["books"] = commit(t, map[string]string{"pom.xml": "<a/>", "application.properties": bindings + "write-in-0.destination=paid\n",
		"Books.java": "class Books {\n  Consumer<X> write() { return x; }\n}\n"})
	for name, root := range at {
		storetest.Index(t, s, name, root)
	}
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	index := func() (out string) {
		if err := s.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', l.id, l.key, r.root), ',' ORDER BY l.id) FROM link l JOIN repo r ON r.id = l.repo_id`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	whole := index()

	for name, tc := range map[string]struct {
		repo, file string
		change     []string // old and new texts
		want       string
		broken     bool
	}{
		"nothing":                      {"stock", "main.go", nil, "", false},
		"only spaces":                  {"stock", "main.go", []string{"int { return 1 }", "int {\n\treturn 1\n}"}, "", false},
		"a parameter has another name": {"stock", "main.go", []string{"/items/{id}", "/items/{item}"}, "", false},
		"an endpoint has another path": {"stock", "main.go", []string{"/items/{id}", "/goods/{id}"},
			"removed GET /items/{} for check_stock", true},
		"an endpoint has another method": {"stock", "main.go", []string{"GET /items/{id}", "POST /items/{id}"},
			"removed GET /items/{} for check_stock", true},
		"nobody uses it": {"stock", "main.go", []string{"\thttp.HandleFunc(\"GET /unused\", nobody)\n", ""},
			"removed GET /unused for ", false},
		"a function behind an endpoint": {"stock", "main.go", []string{"return 1", "return 2"},
			"changed quantity for check_stock", false},
		"the code of a handler without a name": {"cart", "app.js", []string{"res.json(1)", "res.json(2)"},
			"changed GET /cart/:id for show", false},
		"a function that only such a handler calls": {"cart", "app.js", []string{"return 'a'", "return 'b'"},
			"changed load for add", false},
		"a topic has another name": {"orders", "app.py", []string{"order-created", "order-made"},
			"removed order-created for listen", true},
		"a method of Dubbo has another name": {"rates", "Rates.java", []string{"rate()", "get()"},
			"removed Rates/rate for Bank.pay", true},
		"a method of Dubbo that nobody uses": {"rates", "Rates.java", []string{"  public int old() { return 1; }\n", ""},
			"removed Rates/old for ", false},
		"the code of a method of Dubbo": {"rates", "Rates.java", []string{"return 1", "return 2"},
			"changed RatesImpl.rate for Bank.pay", false},
		"a call of Dubbo to nothing": {"bank", "Bank.java", []string{"rates.rate()", "rates.none()"},
			"lost Rates/none in Bank.pay", true},
		"a topic has another name in the settings": {"till", "application.properties", []string{"=paid", "=settled"},
			"removed paid for Books.write", true},
		"a call to nothing": {"orders", "app.py", []string{"/items/{item}", "/item/{item}"},
			"lost GET /item/{} in check_stock", true},
		"a new file": {"orders", "new.py", []string{"", "import httpx\ndef more():\n    httpx.get('http://stock/more/{}')\n"},
			"lost GET /more/{} in more", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := at[tc.repo]
			file := filepath.Join(root, tc.file)
			before, _ := os.ReadFile(file) //nolint:errcheck // it can be a new one
			after := string(before)
			if len(tc.change) > 0 {
				after = strings.Replace(after, tc.change[0], tc.change[1], 1)
			}
			storetest.Write(t, root, map[string]string{tc.file: after})
			defer func() {
				if before == nil {
					_ = os.Remove(file)
				} else {
					storetest.Write(t, root, map[string]string{tc.file: string(before)})
				}
			}()
			r, err := diff.Run(t.Context(), s, rules, tc.repo, root, "")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range r.Removed {
				var users []string
				for _, u := range x.Users {
					users = append(users, u.Symbol)
				}
				got = append(got, "removed "+x.Key+" for "+strings.Join(users, " "))
			}
			for _, l := range r.Lost {
				got = append(got, "lost "+l.Key+" in "+l.Symbol)
			}
			for _, a := range r.Affected {
				got = append(got, "changed "+a.Changed.Symbol+" for "+a.Symbol)
			}
			if s := strings.Join(got, "\n"); s != tc.want || r.Broken() != tc.broken {
				t.Errorf("%s, broken %v\nwant\n%s", s, r.Broken(), tc.want)
			}
			var text strings.Builder
			r.Write(&text)
			if nothing := strings.Contains(text.String(), "Nothing was found"); nothing != (tc.want == "") {
				t.Error(text.String())
			}
		})
	}
	if index() != whole {
		t.Error("the index must stay as it is")
	}
}

// What was changed on main after a branch began is not a part of the branch.
func TestBase(t *testing.T) {
	s := storetest.Open(t)
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	root := commit(t, map[string]string{"go.mod": "module stock", "main.go": stock})
	git(t, root, "switch", "-q", "-c", "work")
	git(t, root, "switch", "-q", "main")
	storetest.Write(t, root, map[string]string{"main.go": strings.Replace(stock, "/unused", "/other", 1)})
	git(t, root, "commit", "-q", "-a", "-m", "two")
	git(t, root, "switch", "-q", "work")
	// Nothing that the repository names may run.
	ran := filepath.Join(t.TempDir(), "ran")
	storetest.Write(t, root, map[string]string{".git/info/attributes": "* filter=bad\n"})
	git(t, root, "config", "filter.bad.smudge", "touch '"+ran+"'; cat")
	git(t, root, "config", "core.fsmonitor", "touch '"+ran+"'")

	for _, base := range []string{"", "main", "HEAD"} {
		if r, err := diff.Run(t.Context(), s, rules, "stock", root, base); err != nil || len(r.Removed) != 0 {
			t.Errorf("%q: %+v %v", base, r, err)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a program of the repository was run")
	}
	for _, base := range []string{"no-such-branch", "--output=x"} {
		if _, err := diff.Run(t.Context(), s, rules, "stock", root, base); err == nil || !strings.Contains(err.Error(), "does not know") {
			t.Errorf("%s: %v", base, err)
		}
	}
	if _, err := diff.Run(t.Context(), s, rules, "x", t.TempDir(), ""); err == nil {
		t.Error("a folder without git")
	}
}
