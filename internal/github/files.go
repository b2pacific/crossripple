package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// mostFiles is the largest change whose files are kept. One that touches more,
// such as a new format for all code, says nothing about each of them. It is also
// the most that GitHub gives at once.
const mostFiles = 100

const together = 50 // pull requests in one question

// A change is what a pull request does. The name of its branch often has the key
// of an issue.
type change struct {
	Files  []string
	Branch string
}

// changed gets the files that pull requests change. The other interface of
// GitHub would need a request for each of them. With an error, it gives what came
// until then.
func (c *Client) changed(ctx context.Context, repo string, numbers []int) (map[int]change, error) {
	owner, name, _ := strings.Cut(repo, "/")
	out := map[int]change{}
	for part := range slices.Chunk(numbers, together) {
		var q strings.Builder
		q.WriteString("query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {")
		for _, n := range part {
			fmt.Fprintf(&q, " p%d: pullRequest(number: %d) { headRefName files(first: %d) { totalCount nodes { path } } }", n, n, mostFiles)
		}
		q.WriteString(" } }")
		body, err := json.Marshal(map[string]any{"query": q.String(), "variables": map[string]string{"owner": owner, "name": name}})
		if err != nil {
			return nil, err
		}
		var answer struct {
			Data struct {
				Repository map[string]*struct {
					Branch string `json:"headRefName"`
					Files  *struct {
						Total int                     `json:"totalCount"`
						Nodes []struct{ Path string } `json:"nodes"`
					} `json:"files"`
				} `json:"repository"`
			} `json:"data"`
			Errors []struct{ Type, Message string } `json:"errors"`
		}
		if _, err := c.get(ctx, http.MethodPost, c.graph(), body, &answer); err != nil {
			return out, fmt.Errorf("changed files of %s: %w", repo, err)
		}
		for _, e := range answer.Errors {
			if e.Type != "NOT_FOUND" || answer.Data.Repository == nil { // one that was deleted is no reason to stop
				return out, fmt.Errorf("changed files of %s: GitHub answered: %.200s", repo, e.Message)
			}
		}
		if answer.Data.Repository == nil {
			return out, errors.New("changed files of " + repo + ": GitHub gave no answer")
		}
		for _, n := range part {
			var x change
			if p := answer.Data.Repository[fmt.Sprint("p", n)]; p != nil {
				x.Branch = p.Branch
				if p.Files != nil && p.Files.Total <= mostFiles {
					for _, f := range p.Files.Nodes {
						x.Files = append(x.Files, f.Path)
					}
				}
			}
			out[n] = x // also if there is nothing, as it was asked for
		}
	}
	return out, nil
}

// graph is the address for questions. On GitHub Enterprise it is beside the
// other interface: /api/v3 and /api/graphql.
func (c *Client) graph() string { return strings.TrimSuffix(c.URL, "/v3") + "/graphql" }
