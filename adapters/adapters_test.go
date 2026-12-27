package adapters

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These servers answer as the documentation of each runtime says. They prove the adapters' side of the contract only.
func server(t *testing.T, answers map[string]string, seen *[]string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		*seen = append(*seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		a, ok := answers[r.URL.Path]
		if !ok {
			http.Error(w, "no such path", 404)
			return
		}
		_, _ = w.Write([]byte(a))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestOllama(t *testing.T) {
	var seen []string
	s := server(t, map[string]string{
		"/api/version": `{"version":"0.20.1"}`,
		"/api/tags":    `{"models":[{"name":"gemma3:1b","size":815319791},{"name":"nomic-embed-text:latest","size":274302450}]}`,
		"/api/show":    `{"capabilities":[]}`,
		"/api/chat":    `{"message":{"role":"assistant","content":"hello"},"prompt_eval_count":5,"eval_count":2}`,
		"/api/embed":   `{"embeddings":[[0.1,0.2]],"prompt_eval_count":3}`,
	}, &seen)
	bytes := 0
	count := func(n int) { bytes += n }
	p, err := New(Config{ID: "o", Type: "ollama", URL: s.URL}, count)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Probe(t.Context()); err != nil || bytes != 0 {
		t.Fatal("traffic inside the computer is not network traffic", bytes, err)
	}
	p.(*ollama).count = count // as for a provider on another computer
	st, err := p.Probe(t.Context())
	if err != nil || st.Version != "0.20.1" || len(st.Models) != 2 || st.Models[0].SizeMB != 777 ||
		st.Models[0].Capabilities[0] != Generate || st.Models[1].Capabilities[0] != Embed {
		t.Fatalf("%+v %v", st, err)
	}
	g, err := p.Generate(t.Context(), GenerateRequest{Model: "gemma3:1b", Prompt: "hi", MaxTokens: 9, Schema: json.RawMessage(`{"type":"object"}`)})
	if err != nil || g != (GenerateResponse{"hello", 5, 2}) {
		t.Fatal(g, err)
	}
	last := seen[len(seen)-1]
	if !strings.Contains(last, `"format":{"type":"object"}`) || !strings.Contains(last, `"num_predict":9`) || !strings.Contains(last, `"stream":false`) {
		t.Fatal(last)
	}
	if e, err := p.Embed(t.Context(), EmbedRequest{Model: "nomic-embed-text:latest", Texts: []string{"a"}, NoGPU: true}); err != nil || len(e.Vectors) != 1 {
		t.Fatal(e, err)
	}
	if _, err := p.Embed(t.Context(), EmbedRequest{Model: "nomic-embed-text:latest", Texts: []string{"a", "b"}}); err == nil {
		t.Fatal("a missing vector must be noticed")
	}
	if bytes == 0 {
		t.Fatal("traffic must be counted")
	}
}

func TestOpenAICompatible(t *testing.T) {
	var seen []string
	s := server(t, map[string]string{
		"/v1/models":           `{"data":[{"id":"qwen"},{"id":"vectors"},{"id":"hidden"}]}`,
		"/v1/chat/completions": `{"choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`,
		"/v1/embeddings":       `{"data":[{"index":1,"embedding":[2]},{"index":0,"embedding":[1]}],"usage":{"prompt_tokens":2}}`,
	}, &seen)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("test-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{ID: "x", Type: "openai", URL: s.URL + "/v1/", APIKeyFile: key,
		Models: []Model{{Name: "qwen"}, {Name: "vectors", Capabilities: []string{Embed}}, {Name: "not-there"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := p.Probe(t.Context())
	if err != nil || len(st.Models) != 2 || st.Models[1].Capabilities[0] != Embed {
		t.Fatalf("%+v %v", st, err)
	}
	if g, err := p.Generate(t.Context(), GenerateRequest{Model: "qwen", Prompt: "hi"}); err != nil || g.Text != "hello" {
		t.Fatal(g, err)
	}
	if !strings.Contains(seen[len(seen)-1], "Bearer test-value") {
		t.Fatal("the key must be sent")
	}
	if e, err := p.Embed(t.Context(), EmbedRequest{Model: "vectors", Texts: []string{"a", "b"}}); err != nil || e.Vectors[0][0] != 1 || e.Vectors[1][0] != 2 {
		t.Fatal("vectors must follow the index", e, err)
	}
}

func TestErrorsTellWhetherToTryAgain(t *testing.T) {
	status := 503
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy\nserver", status) }))
	defer s.Close()
	p, _ := New(Config{ID: "x", Type: "llamacpp", URL: s.URL}, nil)
	for code, retry := range map[int]bool{503: true, 429: true, 400: false, 401: false, 302: false} {
		status = code
		_, err := p.Generate(t.Context(), GenerateRequest{Model: "m", Prompt: "p"})
		var e *Error
		if !errors.As(err, &e) || e.Retryable != retry {
			t.Fatalf("%d: %v", code, err)
		}
	}
}

func TestALocalProviderCannotBeOnTheInternet(t *testing.T) {
	p, err := New(Config{ID: "x", Type: "ollama", URL: "http://192.0.2.1:11434"}, nil) // a documentation address, not private
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Probe(t.Context()); err == nil || !strings.Contains(err.Error(), "outside the local network") {
		t.Fatalf("%v", err)
	}
}

func TestConfiguration(t *testing.T) {
	bad := map[string]Config{
		"no id":               {Type: "mock"},
		"unknown type":        {ID: "x", Type: "magic", URL: "http://127.0.0.1"},
		"no address":          {ID: "x", Type: "ollama"},
		"file address":        {ID: "x", Type: "ollama", URL: "file:///etc/passwd"},
		"external over http":  {ID: "x", Type: "openai", URL: "http://api.example.com/v1", External: true},
		"password in address": {ID: "x", Type: "openai", URL: "http://user:pw@127.0.0.1/v1"},
		"missing key":         {ID: "x", Type: "openai", URL: "http://127.0.0.1/v1", APIKeyEnv: "DAF_TEST_NOT_SET"},
		"unknown capability":  {ID: "x", Type: "mock", Models: []Model{{Name: "m", Capabilities: []string{"shell"}}}},
	}
	for name, c := range bad {
		if _, err := New(c, nil); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
}

func TestMockIsDeterministic(t *testing.T) {
	m := &Mock{}
	a, _ := m.Embed(t.Context(), EmbedRequest{Model: MockEmbed, Texts: []string{"Opening hours", "opening HOURS!", "something else"}})
	for i := range a.Vectors[0] {
		if a.Vectors[0][i] != a.Vectors[1][i] {
			t.Fatal("the same words give the same vector")
		}
	}
	if _, err := m.Generate(t.Context(), GenerateRequest{Model: "gpt"}); err == nil {
		t.Fatal("the mock must not pretend to be another model")
	}
}

func TestOnThisComputer(t *testing.T) {
	for host, want := range map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true, "192.168.1.5": false, "gpu.example.com": false, "localhost.example.com": false} {
		if onThisComputer(host) != want {
			t.Error(host)
		}
	}
}
