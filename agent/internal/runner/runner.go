// Package runner runs each task in a process of its own. The process is this same program: it can only run the handlers
// that are compiled in. It gets no environment variables, addresses or keys, works in an empty folder, and reaches a
// model only by asking the agent through its standard input and output.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
	"github.com/JSP-IT/distributed-ai-framework/workloads/handlers"
)

// ChildArg starts the program as a task process.
const ChildArg = "__task"

// probeArg starts it only to see whether the isolation works on this system.
const probeArg = "__probe"

type message struct {
	Type       string                     `json:"type"` // task, generate, embed, reply, done, failed
	Definition json.RawMessage            `json:"definition,omitempty"`
	Input      json.RawMessage            `json:"input,omitempty"`
	Params     json.RawMessage            `json:"params,omitempty"`
	Generate   *adapters.GenerateRequest  `json:"generate,omitempty"`
	Embed      *adapters.EmbedRequest     `json:"embed,omitempty"`
	Generated  *adapters.GenerateResponse `json:"generated,omitempty"`
	Embedded   *handlers.EmbedResult      `json:"embedded,omitempty"`
	Result     json.RawMessage            `json:"result,omitempty"`
	Error      *handlers.Error            `json:"error,omitempty"`
}

// --- The task process -------------------------------------------------------------------------------------------------

type pipe struct {
	mu  sync.Mutex
	in  *json.Decoder
	out *json.Encoder
}

func (p *pipe) ask(m message) (message, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var r message
	if err := p.out.Encode(m); err != nil {
		return r, err
	}
	if err := p.in.Decode(&r); err != nil {
		return r, err
	}
	if r.Error != nil {
		return r, r.Error
	}
	return r, nil
}

func (p *pipe) Generate(_ context.Context, r adapters.GenerateRequest) (adapters.GenerateResponse, error) {
	m, err := p.ask(message{Type: "generate", Generate: &r})
	if err != nil || m.Generated == nil {
		return adapters.GenerateResponse{}, errors.Join(err, missing(m.Generated == nil && err == nil))
	}
	return *m.Generated, nil
}

func (p *pipe) Embed(_ context.Context, r adapters.EmbedRequest) (handlers.EmbedResult, error) {
	m, err := p.ask(message{Type: "embed", Embed: &r})
	if err != nil || m.Embedded == nil {
		return handlers.EmbedResult{}, errors.Join(err, missing(m.Embedded == nil && err == nil))
	}
	return *m.Embedded, nil
}

func missing(yes bool) error {
	if yes {
		return errors.New("the agent gave no answer")
	}
	return nil
}

// runHandler is replaced only by the tests, which need a task that misbehaves.
var runHandler = handlers.Run

// Child is the whole life of a task process. main calls it when the first argument is ChildArg or the probe's.
func Child(args []string, in io.Reader, out io.Writer) int {
	if err := restrict(); err != nil {
		return 3
	}
	if len(args) > 0 && args[0] == probeArg {
		return 0
	}
	p := &pipe{in: json.NewDecoder(in), out: json.NewEncoder(out)}
	var t message
	if p.in.Decode(&t) != nil || t.Type != "task" {
		return 2
	}
	d, err := workloads.Parse(t.Definition)
	var result json.RawMessage
	if err == nil {
		result, err = runHandler(context.Background(), d, p, t.Input, t.Params)
	}
	if err != nil {
		_ = p.out.Encode(message{Type: "failed", Error: handlers.Wrap(err)})
	} else {
		_ = p.out.Encode(message{Type: "done", Result: result})
	}
	// The agent looks at the memory for the last time and then ends this process.
	_, _ = io.Copy(io.Discard, in)
	return 0
}

// IsChild tells whether the program was started as a task process.
func IsChild(args []string) bool {
	return len(args) > 1 && (args[1] == ChildArg || args[1] == probeArg)
}

// --- The agent's side ---------------------------------------------------------------------------------------------------

// Broker answers the model requests of a task, with the provider and the model that the agent has chosen.
type Broker interface {
	Generate(ctx context.Context, r adapters.GenerateRequest) (adapters.GenerateResponse, error)
	Embed(ctx context.Context, r adapters.EmbedRequest) (handlers.EmbedResult, error)
}

// Task is what a process needs.
type Task struct {
	Definition json.RawMessage
	Input      json.RawMessage
	Params     json.RawMessage
	MemoryMB   int
	Timeout    time.Duration
	CPUs       int
}

// Error codes of the runner itself.
const (
	CodeTimeout     = "timeout"
	CodeMemoryLimit = "memory_limit"
	CodeProcess     = "process_failed"
)

const maxModelCalls = 10_000

// Runner starts task processes.
type Runner struct {
	exe       string
	namespace bool
}

// New finds out how well tasks can be isolated here.
func New() (*Runner, error) {
	// Better now than in every task.
	dir, err := os.MkdirTemp("", "daf-task-")
	if err != nil {
		return nil, fmt.Errorf("the folder for temporary files does not work: %w", err)
	}
	_ = os.Remove(dir)
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	r := &Runner{exe: exe}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, probeArg)
	cmd.Env = environment(64, 1)
	if isolate(cmd, true) {
		r.namespace = cmd.Run() == nil
	}
	return r, nil
}

// Isolation describes what New found.
func (r *Runner) Isolation() string {
	if r.namespace {
		return "process+network-namespace"
	}
	return "process"
}

// Peak has the most memory that a task has used so far, in megabytes.
type Peak struct{ v atomic.Uint32 }

// MB gives the value.
func (p *Peak) MB() uint32 { return p.v.Load() }

// Run runs one task. The context ends it early, for a cancellation.
func (r *Runner) Run(parent context.Context, t Task, b Broker, peak *Peak) (json.RawMessage, error) {
	dir, err := os.MkdirTemp("", "daf-task-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeoutCause(parent, t.Timeout, &handlers.Error{Code: CodeTimeout, Message: fmt.Sprintf("the task did not finish in %s", t.Timeout), Retryable: true})
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	cmd := exec.CommandContext(ctx, r.exe, ChildArg)
	cmd.Dir, cmd.Env = dir, environment(t.MemoryMB, t.CPUs)
	cmd.Cancel = func() error { return kill(cmd) }
	cmd.WaitDelay = 3 * time.Second
	isolate(cmd, r.namespace)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, &handlers.Error{Code: CodeProcess, Message: "the task process did not start: " + err.Error(), Retryable: true}
	}
	memory := &watcher{limitMB: t.MemoryMB, peak: peak, stop: stop}
	memory.process, _ = process.NewProcess(int32(cmd.Process.Pid))
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		memory.run(ctx)
	}()
	result, err := converse(ctx, t, b, json.NewEncoder(stdin), json.NewDecoder(stdout))
	if ctx.Err() == nil && !memory.look() { // it grew too much between two looks
		result, err = nil, context.Cause(ctx)
	}
	stop(nil) // whatever the process still does, it has nothing more to say
	_ = stdin.Close()
	_ = cmd.Wait()
	<-watched
	// The last word about memory, also when the result came just before the watcher noticed.
	if memory.note(finalPeak(cmd.ProcessState)); memory.over.Load() {
		return nil, memory.error()
	}
	return result, err
}

func converse(ctx context.Context, t Task, b Broker, out *json.Encoder, in *json.Decoder) (json.RawMessage, error) {
	ended := func(err error) error {
		var h *handlers.Error
		if cause := context.Cause(ctx); errors.As(cause, &h) {
			return h // the timeout or the memory limit
		} else if cause != nil {
			return cause
		}
		return &handlers.Error{Code: CodeProcess, Message: "the task process ended without a result: " + err.Error(), Retryable: true}
	}
	if err := out.Encode(message{Type: "task", Definition: t.Definition, Input: t.Input, Params: t.Params}); err != nil {
		return nil, ended(err)
	}
	for calls := 0; ; calls++ {
		var m message
		if err := in.Decode(&m); err != nil {
			return nil, ended(err)
		}
		if calls > maxModelCalls {
			return nil, &handlers.Error{Code: CodeProcess, Message: "the task asked a model too many times"}
		}
		reply := message{Type: "reply"}
		var err error
		switch {
		case m.Type == "done":
			return m.Result, nil
		case m.Type == "failed" && m.Error != nil:
			return nil, m.Error
		case m.Type == "generate" && m.Generate != nil:
			var g adapters.GenerateResponse
			g, err = b.Generate(ctx, *m.Generate)
			reply.Generated = &g
		case m.Type == "embed" && m.Embed != nil:
			var e handlers.EmbedResult
			e, err = b.Embed(ctx, *m.Embed)
			reply.Embedded = &e
		default:
			return nil, &handlers.Error{Code: CodeProcess, Message: "the task process sent something unknown"}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ended(err)
			}
			reply = message{Type: "reply", Error: handlers.Wrap(err)}
		}
		if err := out.Encode(reply); err != nil {
			return nil, ended(err)
		}
	}
}

// watcher ends a process that uses more than its share of memory.
type watcher struct {
	process *process.Process
	limitMB int
	peak    *Peak
	over    atomic.Bool
	stop    context.CancelCauseFunc
}

func (w *watcher) error() error {
	return &handlers.Error{Code: CodeMemoryLimit, Message: fmt.Sprintf("the task used more than its %d MB of memory", w.limitMB)}
}

// note remembers the most memory that has been seen, and whether it was too much.
func (w *watcher) note(bytes uint64) {
	mb := uint32(min(bytes>>20, math.MaxUint32))
	for old := w.peak.v.Load(); mb > old && !w.peak.v.CompareAndSwap(old, mb); old = w.peak.v.Load() {
	}
	if bytes > uint64(max(0, w.limitMB))<<20 {
		w.over.Store(true)
	}
}

// look measures once and tells whether the process may go on. Where the system remembers the peak, a short one between
// two looks counts too.
func (w *watcher) look() bool {
	if w.process == nil {
		return true
	}
	if m, err := w.process.MemoryInfo(); err == nil && m != nil {
		w.note(m.RSS)
	}
	w.note(currentPeak(w.process.Pid))
	if w.over.Load() {
		w.stop(w.error())
		return false
	}
	return true
}

func (w *watcher) run(ctx context.Context) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for w.look() {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// environment is everything that a task process can read from the environment.
func environment(memoryMB, cpus int) []string {
	env := []string{"GOMEMLIMIT=" + strconv.Itoa(max(16, memoryMB*8/10)) + "MiB", "GOMAXPROCS=" + strconv.Itoa(max(1, cpus))}
	if root := os.Getenv("SYSTEMROOT"); root != "" { // Windows programs do not start without it
		env = append(env, "SYSTEMROOT="+root)
	}
	return env
}
