package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/b2pacific/crossripple/internal/contract"
)

// Providers are looked up by their ends, so none that fits may be left out.
func TestEnds(t *testing.T) {
	paths := []string{"/"}
	for last := paths; len(last[0]) < 8; { // up to four parts
		var next []string
		for _, p := range last {
			for _, s := range []string{"a", "b", "{}"} {
				next = append(next, strings.TrimSuffix(p, "/")+"/"+s)
			}
		}
		paths, last = append(paths, next...), next
	}
	fits := 0
	for _, a := range paths {
		for _, b := range paths {
			// A provider with a fixed end does not fit to a use that ends with a parameter.
			if strings.HasSuffix(a, "{}") && !strings.HasSuffix(b, "{}") && b != "/" {
				continue
			}
			for _, open := range []bool{false, true} {
				use, provider := contract.Link{Kind: contract.HTTP, Method: "GET", Path: a, Open: open}, contract.Link{Kind: contract.HTTP, Method: "GET", Path: b}
				x, _ := contract.Match(use, provider)
				y, _ := contract.MatchBelow(use, provider)
				if x == 0 && y == 0 {
					continue
				}
				fits++
				e := end(provider)
				if all := ends(use); !slices.Contains(all, e) && (!slices.Contains(all, anyEnd) || !strings.HasSuffix(e, "/{}")) {
					t.Errorf("%s (open %v) fits to %s, but %q is not in %q", a, open, b, e, all)
				}
			}
		}
	}
	if fits < 1000 {
		t.Errorf("only %d fit", fits)
	}
}
