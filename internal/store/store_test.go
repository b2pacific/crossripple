package store_test

import (
	"testing"

	"github.com/b2pacific/crossripple/internal/store"
	"github.com/b2pacific/crossripple/internal/storetest"
)

// Tables of an older program are made new, but an older program must not delete
// the index of a newer one.
func TestVersion(t *testing.T) {
	url, ctx := storetest.URL(t), t.Context()
	for _, tc := range []struct {
		version string
		ok      bool
		repos   int
	}{{"999", false, 1}, {"1", true, 0}} {
		s, err := store.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Exec(ctx, `INSERT INTO repo (name, root) VALUES ('a', '/a')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Exec(ctx, `COMMENT ON SCHEMA crossripple IS '`+tc.version+`'`); err != nil {
			t.Fatal(err)
		}
		again, err := store.Open(ctx, url)
		if (err == nil) != tc.ok {
			t.Errorf("version %s: %v", tc.version, err)
		}
		if err == nil {
			again.Close()
		}
		var n int
		if err := s.QueryRow(ctx, `SELECT count(*) FROM repo`).Scan(&n); err != nil || n != tc.repos {
			t.Errorf("version %s: %d repositories, %v", tc.version, n, err)
		}
		if _, err := s.Exec(ctx, `DROP SCHEMA crossripple CASCADE`); err != nil {
			t.Fatal(err)
		}
	}
}
