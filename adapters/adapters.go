// Package adapters gives every AI runtime the same small interface. Handlers only see this interface, never an address
// or a key.
package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

// What a model can do.
const (
	Generate = "generate"
	Embed    = "embed"
)

// Model is a model that a provider offers.
type Model struct {
	Name         string   `yaml:"name" json:"name"`
	Capabilities []string `yaml:"capabilities" json:"capabilities"`
	SizeMB       uint32   `yaml:"-" json:"sizeMb,omitempty"`
}

// GenerateRequest asks for text.
type GenerateRequest struct {
	Model       string          `json:"model"`
	System      string          `json:"system,omitempty"`
	Prompt      string          `json:"prompt"`
	MaxTokens   int             `json:"maxTokens,omitempty"`
	Temperature float64         `json:"temperature"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	// NoGPU asks the runtime to use the processor only. Ollama can do it; other runtimes decide at their own start.
	NoGPU bool `json:"-"`
	// Hint tells the mock provider what the handler is doing. Real providers do not use it.
	Hint Hint `json:"hint"`
}

// Hint is for the mock provider only.
type Hint struct {
	Purpose string         `json:"purpose"`
	Text    string         `json:"text,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

// GenerateResponse is the answer of a model.
type GenerateResponse struct {
	Text         string `json:"text"`
	InputTokens  int    `json:"inputTokens"`
	OutputTokens int    `json:"outputTokens"`
}

// EmbedRequest asks for one vector for each text.
type EmbedRequest struct {
	Model string   `json:"model"`
	Texts []string `json:"texts"`
	NoGPU bool     `json:"-"`
}

// EmbedResponse has the vectors in the order of the texts.
type EmbedResponse struct {
	Vectors     [][]float32 `json:"vectors"`
	InputTokens int         `json:"inputTokens"`
}

// Status is the result of a probe.
type Status struct {
	Version string
	Models  []Model
}

// Provider is an AI runtime. Implementations must be safe for concurrent use.
type Provider interface {
	Probe(ctx context.Context) (Status, error)
	Generate(ctx context.Context, r GenerateRequest) (GenerateResponse, error)
	Embed(ctx context.Context, r EmbedRequest) (EmbedResponse, error)
}

// Config is one provider in the agent's configuration.
type Config struct {
	ID   string `yaml:"id"`
	Type string `yaml:"type"` // ollama, llamacpp, openai, mock
	URL  string `yaml:"url"`
	// External must be true for a service outside the local network. Jobs must allow it separately.
	External bool `yaml:"external"`
	// MaxClassification is the most sensitive data the provider may see. External providers default to public.
	MaxClassification string `yaml:"maxClassification"`
	APIKeyFile        string `yaml:"apiKeyFile"`
	APIKeyEnv         string `yaml:"apiKeyEnv"`
	// Models limits what is offered, and tells what the models can do when the runtime does not.
	Models []Model `yaml:"models"`
	// SimulatedLatencyMS makes the mock provider wait, as a real model would.
	SimulatedLatencyMS int `yaml:"simulatedLatencyMs"`
}

// Error is a provider's error. Retryable errors may pass by themselves.
type Error struct {
	Message   string
	Retryable bool
}

func (e *Error) Error() string { return e.Message }

func errf(retry bool, format string, a ...any) error {
	return &Error{fmt.Sprintf(format, a...), retry}
}

// New checks the configuration and makes the provider. The count function gets the bytes that
// go to and come from providers on other computers.
func New(c Config, count func(int)) (Provider, error) {
	if c.ID == "" {
		return nil, errors.New("a provider needs an id")
	}
	for _, m := range c.Models {
		for _, k := range m.Capabilities {
			if k != Generate && k != Embed {
				return nil, fmt.Errorf("provider %s: model %s: unknown capability %q", c.ID, m.Name, k)
			}
		}
	}
	if c.Type == "mock" {
		if c.External || c.URL != "" {
			return nil, fmt.Errorf("provider %s: the mock provider has no address", c.ID)
		}
		return &Mock{Latency: time.Duration(c.SimulatedLatencyMS) * time.Millisecond}, nil
	}
	h, err := newClient(c, count)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", c.ID, err)
	}
	switch c.Type {
	case "ollama":
		return &ollama{h, c.Models}, nil
	case "llamacpp":
		return &openAI{client: h, declared: c.Models, llamacpp: true}, nil
	case "openai":
		return &openAI{client: h, declared: c.Models}, nil
	}
	return nil, fmt.Errorf("provider %s: unknown type %q (use ollama, llamacpp, openai or mock)", c.ID, c.Type)
}

const maxResponse = 64 << 20

type client struct {
	base  string
	key   string
	http  *http.Client
	count func(int)
}

func newClient(c Config, count func(int)) (*client, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("url must look like http://127.0.0.1:11434")
	}
	if c.External && u.Scheme != "https" {
		return nil, errors.New("an external provider needs an https address")
	}
	key := ""
	switch {
	case c.APIKeyFile != "" && c.APIKeyEnv != "":
		return nil, errors.New("use either apiKeyFile or apiKeyEnv")
	case c.APIKeyFile != "":
		raw, err := os.ReadFile(c.APIKeyFile)
		if err != nil {
			// Not the name: somebody may have written the key itself there.
			var p *os.PathError
			if errors.As(err, &p) {
				err = p.Err
			}
			return nil, fmt.Errorf("the file of apiKeyFile cannot be read: %w", err)
		}
		key = strings.TrimSpace(string(raw))
	case c.APIKeyEnv != "":
		if key = os.Getenv(c.APIKeyEnv); key == "" {
			return nil, errors.New("the environment variable that apiKeyEnv names is empty")
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !c.External {
		// The address is checked when connecting, after the name has been resolved, so that a local provider can never
		// turn out to be a service on the internet.
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if a := ap.Addr().Unmap(); !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() {
				return fmt.Errorf("%s is outside the local network; set external: true to allow it", a)
			}
			return nil
		}
	}
	if count == nil || onThisComputer(u.Hostname()) {
		count = func(int) {}
	}
	return &client{
		base: strings.TrimRight(c.URL, "/"), key: key, count: count,
		http: &http.Client{
			// No proxy from the environment: the address in the configuration is where the data goes.
			Transport:     &http.Transport{DialContext: d.DialContext, MaxIdleConnsPerHost: 16, IdleConnTimeout: time.Minute, ForceAttemptHTTP2: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// onThisComputer: such traffic does not use the network, so the owner's limit does not concern it.
func onThisComputer(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		c.count(len(raw))
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errf(true, "the provider does not answer: %v", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	c.count(len(raw))
	if err != nil {
		return errf(true, "the provider's answer broke off: %v", err)
	}
	if len(raw) > maxResponse {
		return errf(false, "the provider's answer is too large")
	}
	if res.StatusCode != http.StatusOK {
		retry := res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusRequestTimeout || res.StatusCode >= 500
		return errf(retry, "the provider answered %d: %s", res.StatusCode, clean(raw))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errf(true, "the provider's answer is not valid JSON")
	}
	return nil
}

func clean(b []byte) string {
	s := strings.Join(strings.Fields(strings.ToValidUTF8(string(b), "")), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// offered applies the configured list to what the runtime reports.
func offered(found, declared []Model) []Model {
	if len(declared) == 0 {
		return found
	}
	var out []Model
	for _, d := range declared {
		i := slices.IndexFunc(found, func(m Model) bool { return m.Name == d.Name })
		if i < 0 {
			continue
		}
		m := found[i]
		if len(d.Capabilities) > 0 {
			m.Capabilities = d.Capabilities
		}
		out = append(out, m)
	}
	return out
}

// guess is for runtimes that do not tell what a model does. The configuration can always say it instead.
func guess(name string) []string {
	n := strings.ToLower(name)
	for _, w := range []string{"embed", "bge-", "e5-", "gte-", "minilm"} {
		if strings.Contains(n, w) {
			return []string{Embed}
		}
	}
	return []string{Generate}
}
