// Package embed gets vectors for texts from a server that speaks the OpenAI
// protocol, such as Ollama, vLLM or OpenAI itself.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/b2pacific/crossripple/internal/store"
)

// A Client asks one model. A nil Client means that there is none.
type Client struct {
	URL   string // such as http://127.0.0.1:11434/v1
	Model string
	Key   string
	// Texts and questions can need different beginnings.
	TextPrefix, QueryPrefix string
	// Most is the number of bytes that are sent of a text.
	Most int
	// Pause is the time to rest after each batch, so that a model on the same
	// computer does not heat it up.
	Pause time.Duration
	// Wait is the longest time that a search waits for the vector of its
	// question. A model that is loaded first needs some seconds.
	Wait time.Duration
}

// New makes a client with the settings that a known model needs.
func New(url, model, key string) *Client {
	if model == "" {
		return nil
	}
	c := &Client{URL: strings.TrimSuffix(url, "/"), Model: model, Key: key, Most: 6000, Wait: 15 * time.Second}
	c.Pause, _ = time.ParseDuration(os.Getenv("EMBED_PAUSE"))
	switch {
	case strings.Contains(model, "nomic-embed"):
		c.TextPrefix, c.QueryPrefix, c.Most = "search_document: ", "search_query: ", 4000
	case strings.Contains(model, "qwen3-embedding"):
		c.QueryPrefix = "Instruct: Given a question about source code, find the code that answers it\nQuery: "
	}
	return c
}

// A refusal is an answer that can be the fault of one text, such as one that is
// too long for the model.
type refusal struct{ error }

// Vectors embeds texts, in order. Each vector has the length 1.
func (c *Client) Vectors(ctx context.Context, prefix string, texts []string) ([][]float32, error) {
	in := make([]string, len(texts))
	for i, t := range texts {
		if len(t) > c.Most {
			n := c.Most
			for n > 0 && !utf8.RuneStart(t[n]) {
				n--
			}
			t = t[:n]
		}
		in[i] = prefix + t
	}
	body, err := json.Marshal(map[string]any{"model": c.Model, "input": in})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // only read
	b, err := io.ReadAll(io.LimitReader(res.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		err := fmt.Errorf("the embedding server answered %s: %.300s", res.Status, b)
		switch res.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusInternalServerError:
			return nil, refusal{err}
		}
		return nil, err
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("the embedding server: %w", err)
	}
	vs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vs) {
			return nil, fmt.Errorf("the embedding server sent a vector for text %d of %d", d.Index, len(vs))
		}
		var sum float64
		for _, x := range d.Embedding {
			sum += float64(x) * float64(x)
		}
		if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
			return nil, refusal{errors.New("the embedding server sent a vector that cannot be used")}
		}
		for i := range d.Embedding {
			d.Embedding[i] /= float32(math.Sqrt(sum))
		}
		vs[d.Index] = d.Embedding
	}
	for i, v := range vs {
		if v == nil {
			return nil, fmt.Errorf("the embedding server sent no vector for text %d", i)
		}
	}
	return vs, nil
}

// Text writes a vector in the way that Postgres reads it.
func Text(v []float32) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// single embeds texts one by one, after the server refused them together. One
// that it refuses alone too has no vector.
func (c *Client) single(ctx context.Context, texts []string, refused error) ([][]float32, error) {
	// If not even this works, the texts are not the reason.
	if _, err := c.Vectors(ctx, c.TextPrefix, []string{"text"}); err != nil {
		return nil, refused
	}
	vs := make([][]float32, len(texts))
	for i, t := range texts {
		v, err := c.Vectors(ctx, c.TextPrefix, []string{t})
		if err == nil {
			vs[i] = v[0]
		} else if !errors.As(err, new(refusal)) {
			return nil, err
		}
	}
	return vs, nil
}

const batch = 32

// Fill embeds all pieces that have no vector yet, and says how many it went
// through. It can be stopped and goes on from there the next time. Pieces that
// the server refuses are left out, and asked for again the next time.
func Fill(ctx context.Context, s *store.Store, c *Client, progress func(done, all int)) (int, error) {
	rows, err := s.Query(ctx, `SELECT DISTINCT ON (c.hash) c.hash, f.path || E'\n' || c.title || E'\n' || c.text
		FROM chunk c JOIN file f ON f.id = c.file_id
		WHERE c.embed AND NOT EXISTS (SELECT 1 FROM vector v WHERE v.model = $1 AND v.hash = c.hash)`, c.Model)
	if err != nil {
		return 0, err
	}
	type piece struct{ hash, text string }
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (p piece, err error) {
		err = r.Scan(&p.hash, &p.text)
		return p, err
	})
	if err != nil {
		return 0, err
	}
	refused := 0
	var why error
	for i := 0; i < len(all); i += batch {
		part := all[i:min(len(all), i+batch)]
		texts := make([]string, len(part))
		for j, p := range part {
			texts[j] = p.text
		}
		vs, err := c.Vectors(ctx, c.TextPrefix, texts)
		together := err
		if errors.As(err, new(refusal)) {
			vs, err = c.single(ctx, texts, err)
		}
		if err != nil {
			return i, err
		}
		b := &pgx.Batch{}
		for j, p := range part {
			if vs[j] == nil {
				refused++
				path, _, _ := strings.Cut(p.text, "\n")
				why = fmt.Errorf("one of %s: %w", path, together)
				continue
			}
			b.Queue(`INSERT INTO vector (model, hash, vector) VALUES ($1, $2, $3::text::halfvec) ON CONFLICT DO NOTHING`, c.Model, p.hash, Text(vs[j]))
		}
		if err := s.SendBatch(ctx, b).Close(); err != nil {
			return i, err
		}
		if progress != nil {
			progress(i+len(part), len(all))
		}
		if c.Pause > 0 && i+batch < len(all) {
			select {
			case <-ctx.Done():
				return i + len(part), ctx.Err()
			case <-time.After(c.Pause):
			}
		}
	}
	if refused > 0 {
		return len(all), fmt.Errorf("%d of %d pieces were refused, such as %w", refused, len(all), why)
	}
	return len(all), nil
}
