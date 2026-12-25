// Package storetest gives each test a database of its own.
package storetest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/contract"
	"github.com/b2pacific/crossripple/internal/index"
	"github.com/b2pacific/crossripple/internal/store"
)

// URL makes an empty database that is dropped after the test. The test is
// skipped if TEST_DATABASE_URL is not set.
func URL(t testing.TB) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	name := fmt.Sprintf("crossripple_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	exec := func(sql string) {
		ctx := context.Background()
		c, err := pgx.Connect(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx) //nolint:errcheck // a test
		if _, err := c.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE DATABASE " + name)
	t.Cleanup(func() { exec("DROP DATABASE " + name + " WITH (FORCE)") })
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// Open opens a store in a new database.
func Open(t testing.TB) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// Write makes files in a folder.
func Write(t testing.TB, root string, files map[string]string) {
	t.Helper()
	for p, text := range files {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Index reads a folder.
func Index(t testing.TB, s *store.Store, name, root string) *index.Result {
	t.Helper()
	rules, err := contract.Load("")
	if err != nil {
		t.Fatal(err)
	}
	res, err := index.Run(t.Context(), s, rules, name, root)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Shop indexes three small repositories that depend on each other.
func Shop(t testing.TB, s *store.Store) {
	t.Helper()
	for name, files := range map[string]map[string]string{
		"stock": {"go.mod": "module stock", "main.go": `package main

import "net/http"

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", showItem)
	mux.HandleFunc("GET /unused", nobody)
}

func showItem(w http.ResponseWriter, r *http.Request) { loadItem(r.PathValue("id")) }

// loadItem reads the quantity in the warehouse.
func loadItem(id string) int { return quantity(id) }

func quantity(id string) int { return 1 }

func nobody(w http.ResponseWriter, r *http.Request) {}
`},
		"orders": {"requirements.txt": "fastapi", "app.py": `from fastapi import FastAPI
import httpx
from kafka import KafkaProducer
app = FastAPI()

@app.post("/orders")
def create_order(order):
    check_stock(order.item)
    producer.send("order-created", order)

def check_stock(item):
    return httpx.get(f"http://stock:8080/items/{item}")

def lost():
    return httpx.get("http://orders/nothing/here")
`},
		"web": {"package.json": "{}", "src/api.ts": "export async function placeOrder(o: Order) {\n  return fetch(`${API}/orders`, { method: 'POST', body: o });\n}\n\nexport function checkout() { return placeOrder(cart); }\n",
			"src/mail.ts": "import { Kafka } from 'kafkajs';\nasync function listen() {\n  await consumer.subscribe({ topic: 'order-created' });\n}\n"},
	} {
		root := t.TempDir()
		Write(t, root, files)
		Index(t, s, name, root)
	}
}
