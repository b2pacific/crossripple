package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

// A Client asks one server for JSON.
type Client struct {
	Name   string // of the service, for messages
	URL    string // without a slash at the end
	Header http.Header

	mu    sync.Mutex
	pause time.Time // no request begins before
}

// An Error is an answer that is not a good one.
type Error struct {
	Name    string
	Code    int
	Message string
}

func (e *Error) Error() string {
	return strings.TrimSuffix(fmt.Sprintf("%s answered %d %s: %.300s", e.Name, e.Code, http.StatusText(e.Code), e.Message), ": ")
}

// Is says whether err is an answer with this code.
func Is(err error, code int) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

const (
	tries = 6
	// longest is the longest time that a server can make us wait.
	longest = 5 * time.Minute
)

// Get reads an address, which is a path on the server or begins with its URL.
func (c *Client) Get(ctx context.Context, address string, into any) (http.Header, error) {
	return c.do(ctx, http.MethodGet, address, nil, into)
}

// Ask sends a question that is too long for an address. It must not change
// anything, as it can be sent more than once.
func (c *Client) Ask(ctx context.Context, address string, question, into any) error {
	b, err := json.Marshal(question)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPost, address, b, into)
	return err
}

func (c *Client) do(ctx context.Context, method, address string, body []byte, into any) (http.Header, error) {
	if strings.HasPrefix(address, "/") {
		address = c.URL + address
	}
	if !strings.HasPrefix(address, c.URL+"/") {
		return nil, fmt.Errorf("%s names another server", c.Name) // it must not get the token
	}
	for i := 1; ; i++ {
		if err := c.rest(ctx); err != nil {
			return nil, err
		}
		h, wait, err := c.once(ctx, method, address, body, into)
		if err == nil || i == tries || ctx.Err() != nil || wait < 0 {
			return h, err
		}
		if wait > longest {
			return nil, fmt.Errorf("%w; it asks to wait %s", err, wait)
		}
		if wait == 0 {
			wait = time.Second << (i - 1)
		}
		c.mu.Lock()
		if t := time.Now().Add(wait); t.After(c.pause) {
			c.pause = t
		}
		c.mu.Unlock()
	}
}

func (c *Client) rest(ctx context.Context) error {
	for {
		c.mu.Lock()
		d := time.Until(c.pause)
		c.mu.Unlock()
		if d <= 0 {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
}

// once says how long to wait before the next try: 0 if the server does not say
// it, and less if another try does not help.
func (c *Client) once(ctx context.Context, method, address string, body []byte, into any) (http.Header, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, -1, err
	}
	for k, v := range c.Header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "crossripple")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close() //nolint:errcheck // only read
	if res.StatusCode == http.StatusOK {
		return res.Header, 0, json.NewDecoder(res.Body).Decode(into)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 10_000))
	err = &Error{c.Name, res.StatusCode, message(b)}
	if res.StatusCode != http.StatusTooManyRequests && res.StatusCode < 500 {
		return nil, -1, err
	}
	s, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return nil, time.Duration(max(s, 0)) * time.Second, err
}

// message finds the words in an answer with an error. Each service has its own
// form for them.
func message(b []byte) string {
	var a struct {
		Message  string   `json:"message"`
		Messages []string `json:"errorMessages"`
		Errors   []struct {
			Title string `json:"title"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(b, &a) // what fits is there even with an error
	all := append([]string{a.Message}, a.Messages...)
	for _, e := range a.Errors {
		all = append(all, e.Title)
	}
	return Line(strings.Join(all, " "))
}

// Each does something for all items, n at a time, until one fails.
func Each[T any](ctx context.Context, n int, items []T, do func(context.Context, T) error) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(n)
	for _, i := range items {
		g.Go(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return do(ctx, i)
		})
	}
	return g.Wait()
}

// Server checks the address of a server that gets a token.
func Server(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%q is not the address of a server", address)
	}
	if h := u.Hostname(); u.Scheme != "https" && h != "127.0.0.1" && h != "localhost" {
		return nil, fmt.Errorf("%q must begin with https://", address)
	}
	return &url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host)}, nil
}
