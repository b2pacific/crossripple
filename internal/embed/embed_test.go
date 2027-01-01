package embed_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/embed"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// One text that the server refuses must not keep the others from their vectors.
func TestRefused(t *testing.T) {
	s := storetest.Open(t)
	asked, bad := 0, "REFUSED"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		var in struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		var data []map[string]any
		for i, x := range in.Input {
			if strings.Contains(x, bad) {
				http.Error(w, "too long", http.StatusBadRequest)
				return
			}
			data = append(data, map[string]any{"index": i, "embedding": []float32{1}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	files := map[string]string{"bad.md": "# Bad\n\nThis text is REFUSED by the server.\n"}
	for i := range 99 {
		files[fmt.Sprintf("%d.md", i)] = fmt.Sprintf("# Title %d\n\nThis text is number %d of them.\n", i, i)
	}
	root := t.TempDir()
	storetest.Write(t, root, files)
	storetest.Index(t, s, "docs", root)
	c := embed.New(srv.URL, "m", "")
	fill := func(want string, vectors int) {
		t.Helper()
		_, err := embed.Fill(t.Context(), s, c, nil)
		var n int
		if bad := s.QueryRow(t.Context(), `SELECT count(*) FROM vector`).Scan(&n); bad != nil {
			t.Fatal(bad)
		}
		if err == nil || !strings.Contains(err.Error(), want) || n != vectors {
			t.Errorf("%d vectors, %v", n, err)
		}
	}

	bad = "" // it refuses everything, so the texts are not the reason
	fill("400", 0)
	if asked != 2 {
		t.Error("it did not stop", asked)
	}
	bad = "REFUSED"
	fill("1 of 100 pieces were refused, such as one of bad.md: ", 99)
	fill("1 of 1 pieces were refused", 99)
}
