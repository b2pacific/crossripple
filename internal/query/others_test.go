package query

import (
	"strings"
	"testing"
)

// Two repositories can have a program with the same name.
func TestOthers(t *testing.T) {
	step := func(repo, service string, depth int) Step {
		return Step{Place: Place{Repo: repo, Service: service}, Depth: depth}
	}
	im := &Impact{Steps: []Step{step("orders", "api", 0), step("users", "api", 1), step("orders", "api", 1), step("shop", "web", 1), step("users", "api", 2)}}
	if got := strings.Join(im.others(), " "); got != "users/api web" {
		t.Error(got)
	}
}
