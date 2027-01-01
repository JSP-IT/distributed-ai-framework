// Package client talks to the controller's REST API. The whole contract is in api/openapi.json; this package has what
// programs need most: submitting jobs, following them and reading the results.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is one connection to a controller. Give either Token (for programs) or sign in with Login (for people).
type Client struct {
	URL    string // https://ai.example.com
	Token  string
	HTTP   *http.Client
	cookie *http.Cookie
}

// Error is an answer that says no (RFC 9457).
type Error struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%d %s)", e.Detail, e.Status, e.Code) }

// Login signs in with a password.
func (c *Client) Login(ctx context.Context, email, password string) error {
	_, err := c.do(ctx, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": password}, nil, nil)
	return err
}

// Do calls an operation of the API. The path starts with /api/v1; in and out can be nil.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	_, err := c.do(ctx, method, path, in, out, nil)
	return err
}

func (c *Client) do(ctx context.Context, method, path string, in, out any, header map[string]string) (int, error) {
	res, err := c.send(ctx, method, path, in, header)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if out != nil {
		return res.StatusCode, json.NewDecoder(res.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, err
}

func (c *Client) send(ctx context.Context, method, path string, in any, header map[string]string) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		// Marshal would write every < and & of a document as six characters.
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if err := e.Encode(in); err != nil {
			return nil, err
		}
		body = &b
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	} else if c.cookie != nil {
		req.AddCookie(c.cookie)
		req.Header.Set("X-Requested-With", "dafctl")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	h := c.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	res, err := h.Do(req)
	if err != nil {
		return nil, err
	}
	for _, k := range res.Cookies() {
		if k.Name == "daf_session" {
			c.cookie = k
		}
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		e := &Error{Status: res.StatusCode, Detail: res.Status}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		_ = json.Unmarshal(raw, e)
		return nil, e
	}
	return res, nil
}

// Job is the state of a job.
type Job struct {
	ID         string                    `json:"id"`
	Name       string                    `json:"name"`
	Status     string                    `json:"status"` // queued, running, succeeded, partial, failed or cancelled
	ItemCount  int                       `json:"itemCount"`
	CreatedAt  time.Time                 `json:"createdAt"`
	StartedAt  *time.Time                `json:"startedAt"`
	FinishedAt *time.Time                `json:"finishedAt"`
	Counts     map[string]map[string]int `json:"counts"` // by stage and status
	Summary    *Summary                  `json:"summary"`
}

// Summary is there when the job has ended.
type Summary struct {
	Tasks    map[string]int `json:"tasks"`
	Attempts int            `json:"attempts"`
	Lost     int            `json:"lost"`
	ByNode   map[string]int `json:"byNode"`
	WorkMS   float64        `json:"workMs"`
	Mock     bool           `json:"mock"`
}

// Ended tells whether the job has reached its last state.
func (j *Job) Ended() bool { return j.Status != "queued" && j.Status != "running" }

// Submit sends a job, any value that becomes the NewJob object of the contract. With a key, sending the same job again
// (after a cut connection, for example) gives the first job and makes no other.
func (c *Client) Submit(ctx context.Context, job any, key string) (string, error) {
	var out struct{ ID string }
	header := map[string]string{}
	if key != "" {
		header["Idempotency-Key"] = key
	}
	_, err := c.do(ctx, http.MethodPost, "/api/v1/jobs", job, &out, header)
	return out.ID, err
}

// Job reads a job.
func (c *Client) Job(ctx context.Context, id string) (*Job, error) {
	j := &Job{}
	return j, c.Do(ctx, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(id), nil, j)
}

// Wait returns when the job has ended. It survives a restart of the controller. seen, if given, gets every state.
func (c *Client) Wait(ctx context.Context, id string, seen func(*Job)) (*Job, error) {
	for {
		j, err := c.Job(ctx, id)
		var no *Error
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.As(err, &no) && no.Status < 500:
			return nil, err
		case err == nil:
			if seen != nil {
				seen(j)
			}
			if j.Ended() {
				return j, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Results writes the results as JSON Lines. No stage means the last ones.
func (c *Client) Results(ctx context.Context, id, stage string, to io.Writer) error {
	res, err := c.send(ctx, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(id)+"/results?format=jsonl&stage="+url.QueryEscape(stage), nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(to, res.Body)
	return err
}

// Node is a computer of the cluster.
type Node struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Connected    bool   `json:"connected"`
	RunningTasks int    `json:"runningTasks"`
	NodeStatus   *struct {
		Accepting         bool     `json:"accepting"`
		Reasons           []string `json:"reasons"`
		CPUPercent        float64  `json:"cpuPercent"`
		MemoryAvailableMB int      `json:"memoryAvailableMb"`
	} `json:"nodeStatus"`
	Limits *struct {
		MaxConcurrentTasks int `json:"maxConcurrentTasks"`
	} `json:"limits"`
}

// Nodes lists the computers.
func (c *Client) Nodes(ctx context.Context) ([]Node, error) {
	var out struct{ Items []Node }
	err := c.Do(ctx, http.MethodGet, "/api/v1/nodes", nil, &out)
	return out.Items, err
}
