package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
	"github.com/JSP-IT/distributed-ai-framework/workloads/handlers"
)

// The task process is this same test program.
func TestMain(m *testing.M) {
	if IsChild(os.Args) {
		runHandler = spike
		os.Exit(Child(os.Args[1:], os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

const spikeMB = 120

// spike uses much memory for a moment and gives it all back before it ends. Other inputs go to the real handler.
func spike(ctx context.Context, d *workloads.Definition, r handlers.Runtime, input, params json.RawMessage) (json.RawMessage, error) {
	if string(input) != `"spike"` {
		return handlers.Run(ctx, d, r, input, params)
	}
	b := make([]byte, spikeMB<<20)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	runtime.KeepAlive(b)
	b = nil
	debug.FreeOSMemory()
	return json.RawMessage(`{}`), nil
}

type broker struct {
	mock  adapters.Mock
	fail  error
	block bool
}

func (b *broker) Generate(ctx context.Context, r adapters.GenerateRequest) (adapters.GenerateResponse, error) {
	if b.block {
		<-ctx.Done()
		return adapters.GenerateResponse{}, ctx.Err()
	}
	if b.fail != nil {
		return adapters.GenerateResponse{}, b.fail
	}
	r.Model = adapters.MockText
	return b.mock.Generate(ctx, r)
}

func (b *broker) Embed(ctx context.Context, r adapters.EmbedRequest) (handlers.EmbedResult, error) {
	r.Model = adapters.MockEmbed
	e, err := b.mock.Embed(ctx, r)
	return handlers.EmbedResult{Model: r.Model, Vectors: e.Vectors}, err
}

func start(t *testing.T) *Runner {
	t.Helper()
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("isolation:", r.Isolation())
	return r
}

func task(handler, input, params string) Task {
	raw, _ := json.Marshal(workloads.ByHandler(handler))
	return Task{Definition: raw, Input: json.RawMessage(input), Params: json.RawMessage(params), MemoryMB: 300, Timeout: 20 * time.Second, CPUs: 1}
}

func TestATaskAsksItsModelThroughTheAgent(t *testing.T) {
	var peak Peak
	out, err := start(t).Run(t.Context(), task("text.summarize@1", `{"text":"One. Two. Three."}`, `{"maxSentences":2}`), &broker{}, &peak)
	if err != nil || string(out) != `{"summary":"One. Two."}` {
		t.Fatalf("%s %v", out, err)
	}
	if peak.MB() == 0 {
		t.Fatal("the memory must be measured")
	}
}

func code(err error) string {
	var h *handlers.Error
	if errors.As(err, &h) {
		return h.Code
	}
	return "?"
}

func TestAProviderErrorReachesTheHandler(t *testing.T) {
	_, err := start(t).Run(t.Context(), task("text.summarize@1", `{"text":"One."}`, `{"maxSentences":2}`), &broker{fail: &adapters.Error{Message: "busy", Retryable: true}}, &Peak{})
	var h *handlers.Error
	if !errors.As(err, &h) || h.Code != handlers.CodeProvider || !h.Retryable || h.Message != "busy" {
		t.Fatalf("%v", err)
	}
}

func TestTimeoutAndCancellation(t *testing.T) {
	r := start(t)
	k := task("text.summarize@1", `{"text":"One."}`, `{"maxSentences":2}`)
	k.Timeout = 300 * time.Millisecond
	began := time.Now()
	if _, err := r.Run(t.Context(), k, &broker{block: true}, &Peak{}); code(err) != CodeTimeout {
		t.Fatalf("%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	k.Timeout = time.Minute
	if _, err := r.Run(ctx, k, &broker{block: true}, &Peak{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("stopping took %s", d)
	}
}

func TestTheMemoryLimitIsEnforced(t *testing.T) {
	k := task("document.process@1", `{"content":"`+strings.Repeat("a b ", 1_000_000)+`","contentType":"text/plain"}`, `{"maxCharacters":4000000}`)
	k.MemoryMB = 20
	if _, err := start(t).Run(t.Context(), k, &broker{}, &Peak{}); code(err) != CodeMemoryLimit {
		t.Fatalf("%v", err)
	}
}

// A quick task can take and return its memory between two measurements. The limit holds for its peak.
func TestAShortPeakOfMemoryIsNoticed(t *testing.T) {
	r := start(t)
	k := task("text.summarize@1", `"spike"`, `{}`)
	for range 5 {
		k.MemoryMB = spikeMB / 2
		var peak Peak
		if out, err := r.Run(t.Context(), k, &broker{}, &peak); code(err) != CodeMemoryLimit || out != nil {
			t.Fatalf("%s %v, peak %d MB", out, err, peak.MB())
		}
		k.MemoryMB = 3 * spikeMB
		if out, err := r.Run(t.Context(), k, &broker{}, &peak); err != nil || string(out) != `{}` {
			t.Fatalf("%s %v", out, err)
		}
		if mb := peak.MB(); mb < spikeMB || mb > 3*spikeMB {
			t.Fatalf("the peak was %d MB", mb)
		}
	}
}

func TestSecretsDoNotReachATask(t *testing.T) {
	t.Setenv("API_KEY", "not for tasks")
	for _, v := range environment(100, 1) {
		if strings.Contains(v, "API_KEY") || strings.HasPrefix(v, "PATH=") {
			t.Fatal(v)
		}
	}
}

func TestUnknownHandlersDoNotRun(t *testing.T) {
	d := *workloads.ByHandler("text.summarize@1")
	d.Handler = "shell.run@1"
	raw, _ := json.Marshal(d)
	k := task("text.summarize@1", `{"text":"One."}`, `{"maxSentences":2}`)
	k.Definition = raw
	if _, err := start(t).Run(t.Context(), k, &broker{}, &Peak{}); code(err) != handlers.CodeInvalidInput {
		t.Fatalf("%v", err)
	}
}

func TestAnUnusableTemporaryFolderIsNoticedAtTheStart(t *testing.T) {
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} { // Windows uses the last two
		t.Setenv(name, filepath.Join(t.TempDir(), "missing"))
	}
	if _, err := New(); err == nil || !strings.Contains(err.Error(), "temporary") {
		t.Fatal(err)
	}
}
