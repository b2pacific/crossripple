package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Access says who may see what. The key is the SHA-256 of a token, so the file
// has no secrets in it.
type Access map[string][]string

// LoadAccess reads a file such as
//
//   - name: web team
//     sha256: 9f86d081884c7d65…
//     repos: [web, orders]   # or ["*"]
func LoadAccess(path string) (Access, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the user names the file
	if err != nil {
		return nil, err
	}
	var list []struct {
		Name   string   `yaml:"name"`
		SHA256 string   `yaml:"sha256"`
		Repos  []string `yaml:"repos"`
	}
	if err := yaml.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	a := Access{}
	for _, t := range list {
		if h, err := hex.DecodeString(t.SHA256); err != nil || len(h) != sha256.Size {
			return nil, fmt.Errorf("%s: the sha256 of %q is not one", path, t.Name)
		}
		if len(t.Repos) == 0 {
			return nil, fmt.Errorf("%s: %q has no repos", path, t.Name)
		}
		a[strings.ToLower(t.SHA256)] = t.Repos
	}
	if len(a) == 0 {
		return nil, fmt.Errorf("%s has no tokens", path)
	}
	return a, nil
}

// repos are the repositories for a request. nil means all.
func (a Access) repos(r *http.Request) ([]string, bool) {
	if a == nil {
		return nil, true
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return nil, false
	}
	// The hash is looked up, so the time says nothing about the token.
	h := sha256.Sum256([]byte(strings.TrimSpace(token)))
	repos, ok := a[hex.EncodeToString(h[:])]
	if ok && len(repos) == 1 && repos[0] == "*" {
		return nil, true
	}
	return repos, ok
}

func local(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// Check refuses to show code to a whole network without tokens.
func Check(addr string, a Access) error {
	if a == nil && !local(addr) {
		return errors.New("tokens are needed to listen on an address that others can reach; set TOKENS_FILE")
	}
	return nil
}
