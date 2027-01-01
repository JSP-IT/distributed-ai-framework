package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/client"
)

type o = map[string]any

// controller answers as a real one does, with times that it makes up: a task takes a second, and every computer does one
// at a time.
type controller struct {
	t     *testing.T
	nodes []o
	// trouble gives the tries before the last one of a task, and whether the last one fails too.
	trouble func(job string, item int) (codes []string, failed bool)

	mu       sync.Mutex
	jobs     []o // as they were submitted
	done     map[string]o
	attempts []o // the oldest first
	clock    time.Time
	stopped  []string
}

func computerNode(name string, change func(o), models ...o) o {
	runtimes := []o{}
	for _, m := range models {
		runtimes = append(runtimes, m)
	}
	n := o{"id": "id-" + name, "name": name, "connected": true, "runningTasks": 0, "nodeStatus": o{"accepting": true, "reasons": []string{}},
		"limits": o{"maxConcurrentTasks": 2, "allowGpu": true, "allowedCategories": []string{}},
		"capabilities": o{"agentVersion": "0.2.0", "os": o{"family": "linux", "name": "Secret OS"}, "cpu": o{"arch": "amd64", "model": "Example CPU", "logicalCores": 8}, "memoryTotalMb": 16384, "gpuDetection": "available",
			"gpus":     []o{{"vendor": "Example", "model": "Example GPU", "memoryMb": 8192}},
			"handlers": []o{{"name": "inference.batch", "version": "1", "category": "language"}, {"name": "document.process", "version": "1", "category": "documents"}}, "runtimes": runtimes}}
	if change != nil {
		change(n)
	}
	return n
}

func offers(kind string, external bool, names ...string) o {
	var models []o
	for _, n := range names {
		can := []string{"generate"}
		if strings.Contains(n, "embed") {
			can = []string{"embed"}
		}
		models = append(models, o{"name": n, "capabilities": can, "sizeMb": 2000})
	}
	return o{"id": "runtime-of-jane", "type": kind, "version": "1.2", "external": external, "healthy": true, "models": models}
}

func (c *controller) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case path == "/info":
		answer(o{"version": "0.2.0"})
	case path == "/nodes":
		answer(o{"items": c.nodes})
	case path == "/jobs" && r.Method == "POST":
		var job o
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			c.t.Error(err)
		}
		c.jobs = append(c.jobs, job)
		answer(o{"id": c.run(job)})
	case strings.HasSuffix(path, "/cancel"):
		c.stopped = append(c.stopped, path)
		w.WriteHeader(204)
	case strings.HasPrefix(path, "/jobs/"):
		answer(c.done[strings.TrimPrefix(path, "/jobs/")])
	case path == "/attempts":
		// A short page, so that the reader has to ask for more in the middle of attempts that began at the same moment.
		page := []o{}
		before, _ := time.Parse(time.RFC3339Nano, r.URL.Query().Get("before"))
		for _, a := range slices.Backward(c.attempts) {
			if at, _ := time.Parse(time.RFC3339Nano, a["leasedAt"].(string)); len(page) < 12 && (before.IsZero() || at.Before(before)) {
				page = append(page, a)
			}
		}
		answer(o{"items": page})
	default:
		c.t.Errorf("%s %s", r.Method, r.URL)
	}
}

func (c *controller) run(job o) string {
	id := fmt.Sprintf("job-%d", len(c.jobs))
	nodes := job["requirements"].(o)["nodeIds"].([]any)
	items := len(job["items"].([]any))
	created := c.clock
	at := func(s float64) string {
		return created.Add(time.Duration(s * float64(time.Second))).Format(time.RFC3339Nano)
	}
	mock := job["requirements"].(o)["model"] == "mock-text"
	failed, tries := 0, 0
	try := func(item, number int, status, code string, leased float64) {
		tries++
		c.attempts = append(c.attempts, o{"id": fmt.Sprintf("%s-%d-%d", id, item, number), "taskId": fmt.Sprintf("%s-%d", id, item), "jobId": id, "nodeId": nodes[item%len(nodes)], "nodeName": "office-pc", "number": number,
			"status": status, "errorCode": code, "errorMessage": "http://10.0.0.5:11434 does not answer", "leasedAt": at(leased),
			"metrics": o{"durationMs": 900, "inputTokens": 30, "outputTokens": 20, "mock": mock, "peakMemoryMb": 12}})
	}
	for i := range items {
		leased := 0.25 + 0.01*float64(i/3) // three at the same moment
		var codes []string
		broken := false
		if c.trouble != nil {
			codes, broken = c.trouble(job["name"].(string)+" on "+nodes[0].(string), i)
		}
		for n, code := range codes {
			status := "failed"
			if code == "lost" {
				status, code = "lost", ""
			}
			if try(i, n+1, status, code, leased); broken && n == len(codes)-1 {
				failed++
			}
		}
		if !broken {
			try(i, len(codes)+1, "succeeded", "", leased)
		}
	}
	took := float64(items) / float64(len(nodes))
	status := "succeeded"
	if failed == items {
		status = "failed"
	} else if failed > 0 {
		status = "partial"
	}
	c.done[id] = o{"id": id, "name": job["name"], "status": status, "itemCount": items, "createdAt": at(0), "startedAt": at(0.5), "finishedAt": at(0.5 + took),
		"summary": o{"tasks": o{"succeeded": items - failed, "failed": failed}, "attempts": tries, "mock": mock}}
	c.clock = created.Add(time.Hour)
	// Somebody else has work too.
	c.attempts = append(c.attempts, o{"id": "other-" + id, "taskId": "x", "jobId": "other", "nodeId": "id-office-pc", "status": "succeeded", "leasedAt": at(0.25), "metrics": nil})
	return id
}

// dafctl runs the command as a person does.
func (c *controller) dafctl(args ...string) (string, error) {
	c.t.Helper()
	c.done, c.clock = map[string]o{}, time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	c.jobs, c.attempts = nil, nil
	s := httptest.NewServer(c)
	defer s.Close()
	c.t.Setenv("DAF_URL", s.URL)
	c.t.Setenv("DAF_TOKEN", "daf_test")
	return output(c.t, func() error { return run(c.t.Context(), args) })
}

func output(t *testing.T, do func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	os.Stdout = f
	err = do()
	os.Stdout = old
	raw, _ := os.ReadFile(f.Name())
	return string(raw), err
}

func has(t *testing.T, where, text string, wanted ...string) {
	t.Helper()
	flat := strings.Join(strings.Fields(text), " ")
	for _, w := range wanted {
		if !strings.Contains(flat, w) {
			t.Errorf("%s does not have %q:\n%s", where, w, text)
		}
	}
}

func TestOneComputerAgainstAll(t *testing.T) {
	c := &controller{t: t, nodes: []o{
		computerNode("gone", func(n o) { n["connected"] = false }, offers("ollama", false, "small:1b")),
		computerNode("office-pc", nil, offers("ollama", false, "small:1b", "embed-small")),
		computerNode("reception", nil, offers("ollama", false, "small:1b")),
		computerNode("warehouse", nil, offers("ollama", false, "small:1b")),
		computerNode("cloud", nil, offers("openai", true, "small:1b", "large")),
	}}
	c.trouble = func(job string, item int) ([]string, bool) {
		switch {
		case !strings.HasSuffix(job, "round 2 on id-office-pc"):
			return nil, false
		case item == 0:
			return []string{"provider_error", "provider_error", "timeout"}, true
		case item == 1:
			return []string{"lost"}, false
		}
		return nil, false
	}
	dir := t.TempDir()
	file, page := filepath.Join(dir, "a.json"), filepath.Join(dir, "a.md")
	text, err := c.dafctl("bench", "--single", "office-pc", "--items", "12", "--json", file, "--markdown", page)
	if err != nil {
		t.Fatal(err)
	}
	// Three warm-ups, each on its own computer, and then the two teams in turns.
	var order []string
	for _, j := range c.jobs {
		order = append(order, fmt.Sprintf("%s %d %d", strings.TrimPrefix(j["name"].(string), "Benchmark short-en "), len(j["items"].([]any)), len(j["requirements"].(o)["nodeIds"].([]any))))
		if p := j["params"].(o); p["temperature"] != 0.0 || p["maxTokens"] != 128.0 || j["requirements"].(o)["model"] != "small:1b" || j["classification"] != "public" || j["allowExternalProviders"] != nil || j["discardInputs"] != true {
			t.Errorf("%v %v", p, j["requirements"])
		}
	}
	if want := "warm-up 1 1,warm-up 1 1,warm-up 1 1,round 1 12 1,round 1 12 3,round 2 12 1,round 2 12 3,round 3 12 1,round 3 12 3"; strings.Join(order, ",") != want {
		t.Errorf("%s", order)
	}
	saved, err := readReport(file)
	if err != nil {
		t.Fatal(err)
	}
	one, all := saved.Models[0].Runs[0], saved.Models[0].Runs[1]
	if one.Name != "computer 2" || one.Available != 1 || all.Name != "all 3" || !slices.Equal(all.Computers, []string{"computer 2", "computer 3", "computer 4"}) {
		t.Errorf("%+v %+v", one, all)
	}
	if r := all.Rounds[0]; r.Seconds != 4 || r.Succeeded != 12 || r.OutputTokens != 240 || *r.OutputTokensPerSecond != 60 || r.TasksPerSecond != 3 || fmt.Sprintf("%.3f", *r.Wait) != "{0.265 0.280}" || r.ByComputer["computer 3"] != (share{4, 0.9}) {
		t.Errorf("%+v", r)
	}
	// Both teams begin with the same computer, so both have the failures of the second round.
	for _, r := range []runResult{one, all} {
		if r.Rounds[1].Failed != 1 || r.Rounds[1].Repeated != 3 || r.Rounds[1].Succeeded != 11 || r.Rounds[0].Failed+r.Rounds[2].Failed != 0 {
			t.Errorf("failures are counted in their round: %+v", r.Rounds)
		}
		if s := r.Result; s.Failed != 1 || s.Repeated != 3 || s.Succeeded != 35 || fmt.Sprint(s.Errors) != "map[lost:1 provider_error:2 timeout:1]" {
			t.Errorf("%+v", s)
		}
	}
	if m := saved.Models[0]; *m.AllComparedWithOne != 3 || m.Mock || m.SizeMB != 2000 || *one.Result.Seconds != (spread{12, 12, 12}) {
		t.Errorf("%+v", m)
	}
	if h := saved.Computers[0]; len(saved.Computers) != 3 || h.CPU.Model != "Example CPU" || h.MemoryMB != 16384 || h.GPUs[0].MemoryMB != 8192 || h.TasksAtOnce != 2 || h.Runtimes[0] != (runtimeInfo{"ollama", "1.2"}) {
		t.Errorf("%+v", saved.Computers)
	}
	if saved.Versions.Controller != "0.2.0" || !slices.Equal(saved.Versions.Agents, []string{"0.2.0"}) || saved.Prompts.SHA256 != promptSets[0].sum() || saved.Parameters != (parameters{12, 3, 128, 0, true}) {
		t.Errorf("%+v %+v %+v", saved.Versions, saved.Prompts, saved.Parameters)
	}
	raw, _ := os.ReadFile(file)
	md, _ := os.ReadFile(page)
	has(t, "the text", text, "small:1b all 3 4.00 s 4.00 s 4.00 s 3.00 60.0 0.27 s 1 3", "all computers were 3.00 times as fast as one", "END TO END", "nothing of how good they are", "Do not compare these", "Example GPU (8.0 GB)")
	has(t, "the page", string(md), "# Benchmark of models", "| small:1b | all 3 | 4.00 s |", "## Every round", "- small:1b: all computers")
	for where, s := range map[string]string{"the text": text, "the file": string(raw), "the page": string(md)} {
		for _, never := range []string{"office-pc", "reception", "warehouse", "jane", "10.0.0.5", "Secret OS", "id-", "127.0.0.1", "peak", "12 MB", "MOCK"} {
			if strings.Contains(s, never) {
				t.Errorf("%s has %q", where, never)
			}
		}
	}
	if text, err = c.dafctl("bench", "--single", "office-pc", "--names", "--rounds", "1"); err != nil {
		t.Fatal(err)
	}
	has(t, "the text with names", text, "small:1b office-pc 12.00 s", "reception: 4 (0.90 s)")
}

func TestAClusterOfOneComputerMeasuresModels(t *testing.T) {
	c := &controller{t: t, nodes: []o{computerNode("only", func(n o) { n["runningTasks"] = 1 }, offers("ollama", false, "small:1b", "/home/jane/models/large.gguf"), offers("mock", false, "mock-text"))}}
	out, err := c.dafctl("bench", "--model", "small:1b", "--model", "/home/jane/models/large.gguf", "--model", "mock-text", "--prompts", "long-fi", "--rounds", "2", "--items", "4", "--json", "-")
	if err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("only JSON goes to the standard output: %v\n%s", err, out)
	}
	if len(r.Models) != 3 || r.Models[1].Name != "large.gguf" || len(r.Models[0].Runs) != 1 || r.Models[0].AllComparedWithOne != nil || r.Models[0].Mock || !r.Models[2].Mock || !r.OtherWork || r.Parameters.MaxTokens != 512 || strings.Contains(out, "jane") {
		t.Errorf("%s", out)
	}
	if text := c.jobs[1]["items"].([]any)[1].(o)["input"].(o)["prompt"].(string); !strings.Contains(text, "kahdenkymmenen") {
		t.Error(text)
	}
	var b bytes.Buffer
	_ = r.document().text(&b)
	has(t, "the text", b.String(), "mock-text (MOCK) computer 1", "MOCK: this is not a real model", "had other tasks")

	// Without --model the only one is used; the same with --only and --single, since there is nothing to compare with.
	c.nodes = []o{computerNode("only", nil, offers("ollama", false, "small:1b", "embed-small"))}
	for _, more := range [][]string{nil, {"--single", "only"}, {"--only", "only"}} {
		if out, err = c.dafctl(append([]string{"bench", "--rounds", "1", "--items", "1"}, more...)...); err != nil || len(c.jobs) != 2 {
			t.Errorf("%v: %v, %d jobs", more, err, len(c.jobs))
		}
	}
	// Work without a model has no warm-up and no tokens.
	out, err = c.dafctl("bench", "--kind", "cpu", "--rounds", "1", "--items", "3")
	if err != nil || len(c.jobs) != 1 || c.jobs[0]["workload"] != "document.process" || strings.Contains(out, "END TO END") {
		t.Errorf("%v %d %s", err, len(c.jobs), out)
	}
	has(t, "the text", out, "no model computer 1 3.00 s")
}

func TestAModelThatDoesNotStartIsLeftOut(t *testing.T) {
	c := &controller{t: t, nodes: []o{computerNode("a", nil, offers("ollama", false, "too-large", "small:1b")), computerNode("b", nil, offers("ollama", false, "too-large", "small:1b"))}}
	c.trouble = func(job string, item int) ([]string, bool) {
		large := c.jobs[len(c.jobs)-1]["requirements"].(o)["model"] == "too-large"
		return []string{"provider_error"}, large || strings.HasSuffix(job, "warm-up on id-b")
	}
	out, err := c.dafctl("bench", "--model", "too-large", "--model", "small:1b", "--rounds", "1", "--items", "2")
	if err != nil {
		t.Fatal(err)
	}
	has(t, "the text", out, "too-large not measured: the warm-up failed on every computer", "too-large: the warm-up failed on computer 1: provider_error", "small:1b: the warm-up failed on computer 2: provider_error", "small:1b all 2 1.00 s")
}

func TestMistakesAreToldBeforeTheWorkBegins(t *testing.T) {
	c := &controller{t: t, nodes: []o{
		computerNode("a", nil, offers("ollama", false, "x", "y")), computerNode("b", nil, offers("ollama", false, "y")),
		computerNode("paused", func(n o) { n["nodeStatus"] = o{"accepting": false, "reasons": []string{"paused"}} }, offers("ollama", false, "z")),
		computerNode("strict", func(n o) { n["limits"].(o)["allowedCategories"] = []string{"documents"} }, offers("ollama", false, "y")),
	}}
	for want, args := range map[string]string{
		"choose one or more with --model: x, y":                 "",
		"has the model z":                                       "--model x --model z",
		"b does not have the model x":                           "--single b --model x",
		"there is no node c":                                    "--only c --model x",
		"paused takes no tasks now: paused":                     "--only paused --model z",
		"strict does not allow this kind of work":               "--only strict --model y",
		"use either --single":                                   "--single a --only b",
		"--prompts is one of short-en, short-fi, long-en, long": "--prompts other --model x",
		"--items is from 1":                                     "--items -1 --model x",
		"--kind is model or cpu":                                "--kind gpu",
		"does not use a model":                                  "--kind cpu --model x",
		"is there twice":                                        "--model x --model x",
		"there is no folder":                                    "--model x --json /does/not/exist/a.json",
		"compare takes the names of two files":                  "compare a.json",
		"bench takes 0 arguments":                               "a.json --model x",
	} {
		if _, err := c.dafctl(append([]string{"bench"}, strings.Fields(args)...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", args, err, want)
		}
		if len(c.jobs) > 0 {
			t.Errorf("%s: %d jobs", args, len(c.jobs))
		}
	}
}

func TestAnInterruptionStopsTheJob(t *testing.T) {
	c := &controller{t: t, done: map[string]o{"j1": {"id": "j1", "status": "running"}}}
	s := httptest.NewServer(c)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := (&bench{c: &client.Client{URL: s.URL, Token: "t"}}).wait(ctx, []string{"j1", "j2"}); err == nil || !slices.Equal(c.stopped, []string{"/jobs/j1/cancel", "/jobs/j2/cancel"}) {
		t.Errorf("%v %v", err, c.stopped)
	}
}

// Somebody can have results of the old texts, so a changed set needs a new version and a new line here.
func TestThePromptSetsDoNotChange(t *testing.T) {
	want := map[string]string{
		"short-en@1": "32e387bd88c834df5b7df816024d73b510d3831b7205a4ce34a4691f2f0870a2", "short-fi@1": "d214a180586f95ad782bc8dc692da797097b8bd857e6f112bfcefaab41a39e63", "long-en@1": "019c37345aee8fb7c995fd7b5d5805d2bf6fb31fe4ef31d4aff5bc675d88c9a6", "long-fi@1": "f318a8b389a0f302cc4563c51d2a9f7c0a950917f1dfa02215a147a6882feb38", "html-page@1": "9fbc45cce1e9181930498d10f7bb36fff6a291d5a27cd4812e5fcd81f40c365f",
	}
	for _, s := range append(slices.Clone(promptSets), *document()) {
		if name := s.Name + "@" + strconv.Itoa(s.Version); want[name] != s.sum() {
			t.Errorf("%s: %s", name, s.sum())
		}
	}
}

func TestCompare(t *testing.T) {
	gpu := func(n o) { n["capabilities"].(o)["cpu"].(o)["model"] = "Another CPU" }
	c := &controller{t: t, nodes: []o{computerNode("a", nil, offers("ollama", false, "x", "y")), computerNode("b", gpu, offers("ollama", false, "x", "y"))}}
	dir := t.TempDir()
	save := func(name string, args ...string) string {
		t.Helper()
		f := filepath.Join(dir, name)
		if _, err := c.dafctl(append([]string{"bench", "--items", "4", "--json", f}, args...)...); err != nil {
			t.Fatal(err)
		}
		return f
	}
	same := func(x, y string) (string, error) {
		return output(t, func() error { return run(t.Context(), []string{"bench", "compare", x, y}) })
	}
	first := save("a.json", "--only", "a", "--model", "x")
	second := save("b.json", "--only", "b", "--model", "x", "--model", "y", "--rounds", "1")
	out, err := same(first, second)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "two computers", out, "x computer 1 computer 2 4.00 s 4.00 s 20.0 20.0 0 0 1.00 times as fast", "y is only in B.", "Another CPU", "nothing of how good the answers are")
	both := save("both.json", "--single", "a", "--model", "x")
	if out, err = same(both, first); err != nil {
		t.Fatal(err)
	}
	has(t, "one and all", out, "x computer 1 computer 1 4.00 s 4.00 s", "x, all 2: there is nothing like it in B.")

	for want, args := range map[string][]string{
		"set of prompts: short-en v1": {"--prompts", "long-en", "--model", "x"},
		"work: inference.batch and":   {"--kind", "cpu"},
		"tasks in a round: 4 and 5":   {"--items", "5", "--model", "x"},
	} {
		if out, err := same(first, save("c.json", args...)); err == nil || !strings.Contains(err.Error(), "cannot be compared") || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
	for want, change := range map[string]func(o){
		"set of prompts":                 func(r o) { r["prompts"].(o)["sha256"] = "0" },
		"most output tokens: 128 and 64": func(r o) { r["parameters"].(o)["maxTokens"] = 64 },
		"temperature: 0 and 1":           func(r o) { r["parameters"].(o)["temperature"] = 1 },
		"version 2 of the format":        func(r o) { r["formatVersion"] = 2 },
		"is not a file that dafctl":      func(r o) { r["format"] = "other" },
	} {
		raw, _ := os.ReadFile(first)
		var r o
		_ = json.Unmarshal(raw, &r)
		change(r)
		raw, _ = json.Marshal(r)
		f := filepath.Join(dir, "changed.json")
		_ = os.WriteFile(f, raw, 0o600)
		if _, err := same(first, f); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
}
