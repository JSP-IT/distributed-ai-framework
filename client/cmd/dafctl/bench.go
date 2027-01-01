package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/client"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
)

// bench measures the computers and the models of a cluster with the work of a fixed set. Every task goes through the
// whole path: queue, scheduler, mutual TLS, a new process on the node, the model, the check of the result and the
// database. A failed task is counted and does not end the measurement.
type bench struct {
	kind         string
	models, only texts
	single       string
	prompts      string
	items        int
	rounds       int
	names        bool
	jsonFile     string
	markdownFile string

	c      *client.Client
	work   *promptSet
	labels map[string]string // id of a node -> its name in the results
	log    io.Writer         // the progress, for the person who waits
}

// texts is an option that can be given many times.
type texts []string

func (t *texts) String() string     { return strings.Join(*t, ", ") }
func (t *texts) Set(v string) error { *t = append(*t, v); return nil }

// machine is a node as the controller tells it.
type machine struct {
	ID, Name     string
	Connected    bool
	RunningTasks int
	NodeStatus   *struct {
		Accepting bool
		Reasons   []string
	}
	Limits *struct {
		MaxConcurrentTasks int
		AllowGPU           bool
		AllowedCategories  []string
	}
	Capabilities struct {
		AgentVersion string
		OS           struct{ Family string }
		CPU          struct {
			Arch, Model  string
			LogicalCores int
		}
		MemoryTotalMB int
		GPUDetection  string
		GPUs          []struct {
			Vendor, Model string
			MemoryMB      int
			UnifiedMemory bool
		}
		Handlers []struct{ Name, Version, Category string }
		Runtimes []struct {
			Type, Version     string
			External, Healthy bool
			Models            []model
		}
	}
}

type model struct {
	Name         string
	Capabilities []string
	SizeMB       int
}

// refuses tells why the node cannot take part, or gives "". The model is empty for work without one.
func (m *machine) refuses(workload, model string) string {
	at := -1
	for i, h := range m.Capabilities.Handlers {
		if h.Name == workload && h.Version == "1" {
			at = i
		}
	}
	switch {
	case !m.Connected || m.NodeStatus == nil || m.Limits == nil:
		return "is not connected"
	case !m.NodeStatus.Accepting:
		return "takes no tasks now: " + strings.Join(m.NodeStatus.Reasons, ", ")
	case at < 0:
		return "does not have the workload " + workload
	case len(m.Limits.AllowedCategories) > 0 && !slices.Contains(m.Limits.AllowedCategories, m.Capabilities.Handlers[at].Category):
		return "does not allow this kind of work"
	case model != "" && !slices.Contains(m.models(), model):
		return "does not have the model " + model
	}
	return ""
}

// models are the ones that can write text and run in the company's own network: a benchmark must not cost money.
func (m *machine) models() (out []string) {
	for _, r := range m.Capabilities.Runtimes {
		for _, k := range r.Models {
			if r.Healthy && !r.External && slices.Contains(k.Capabilities, "generate") && !slices.Contains(out, k.Name) {
				out = append(out, k.Name)
			}
		}
	}
	return out
}

// team is a group of computers that does the same work.
type team struct {
	name  string
	nodes []machine
}

func (b *bench) check() error {
	if b.items == 0 {
		b.items = map[string]int{"model": 12, "cpu": 60}[b.kind]
	}
	switch {
	case b.kind != "model" && b.kind != "cpu":
		return errors.New("--kind is model or cpu")
	case b.items < 1 || b.items > 1000 || b.rounds < 1 || b.rounds > 100:
		return errors.New("--items is from 1 to 1000 and --rounds from 1 to 100")
	case b.single != "" && len(b.only) > 0:
		return errors.New("use either --single (one computer against all) or --only (just the named ones, each alone)")
	case b.kind == "cpu" && len(b.models) > 0:
		return errors.New("--kind cpu does not use a model")
	}
	if b.kind == "cpu" {
		b.work = document()
		return nil
	}
	at := slices.IndexFunc(promptSets, func(s promptSet) bool { return s.Name == b.prompts })
	if at < 0 {
		return fmt.Errorf("--prompts is one of %s", setNames())
	}
	b.work = &promptSets[at]
	return nil
}

func (b *bench) workload() string {
	if b.kind == "cpu" {
		return "document.process"
	}
	return "inference.batch"
}

func (b *bench) run(ctx context.Context, out io.Writer) error {
	if err := b.check(); err != nil {
		return err
	}
	// Better to notice now than after an hour that the results cannot be saved.
	for _, f := range []string{b.jsonFile, b.markdownFile} {
		if f == "" || f == "-" {
			continue
		}
		if info, err := os.Stat(filepath.Dir(f)); err != nil || !info.IsDir() {
			return fmt.Errorf("there is no folder %s for the results", filepath.Dir(f))
		}
	}
	nodes, err := b.nodes(ctx)
	if err != nil {
		return err
	}
	if err := b.chooseModels(nodes); err != nil {
		return err
	}
	// Every model has its teams before the first measurement, so that a mistake in the last one is noticed at once.
	plan := make([][]team, len(b.models))
	for i, model := range b.models {
		if plan[i], err = b.teams(nodes, model); err != nil {
			return err
		}
	}
	r := b.report(nodes, plan)
	var info struct{ Version string }
	if err := b.c.Do(ctx, "GET", "/api/v1/info", nil, &info); err != nil {
		return err
	}
	r.Versions.Controller = info.Version
	for i, model := range b.models {
		m, err := b.measure(ctx, model, plan[i])
		if err != nil {
			return err
		}
		r.Models = append(r.Models, *m)
	}
	return b.save(r, out)
}

func (b *bench) nodes(ctx context.Context) ([]machine, error) {
	var list struct{ Items []machine }
	if err := b.c.Do(ctx, "GET", "/api/v1/nodes", nil, &list); err != nil {
		return nil, err
	}
	// The number comes from the whole list, so a computer has the same one whether it is measured alone or with others.
	b.labels = map[string]string{}
	for i, n := range list.Items {
		b.labels[n.ID] = n.Name
		if !b.names {
			b.labels[n.ID] = fmt.Sprintf("computer %d", i+1)
		}
	}
	return list.Items, nil
}

func (b *bench) chooseModels(nodes []machine) error {
	if b.kind == "cpu" {
		b.models = texts{""}
		return nil
	}
	if len(b.models) > 0 {
		for i, m := range b.models {
			if slices.Contains(b.models[:i], m) {
				return fmt.Errorf("the model %s is there twice", m)
			}
		}
		return nil
	}
	var found []string
	for i := range nodes {
		if nodes[i].refuses(b.workload(), "") == "" {
			found = append(found, nodes[i].models()...)
		}
	}
	slices.Sort(found)
	found = slices.Compact(found)
	switch len(found) {
	case 0:
		return errors.New("no computer that takes tasks now has a model for text")
	case 1:
		b.models = found
		return nil
	}
	return fmt.Errorf("choose one or more with --model: %s", strings.Join(found, ", "))
}

// teams are the groups that are compared with this model. They take turns in every round.
func (b *bench) teams(nodes []machine, model string) ([]team, error) {
	var all []machine
	for _, n := range nodes {
		if n.refuses(b.workload(), model) == "" {
			all = append(all, n)
		}
	}
	var out []team
	named := b.only
	if b.single != "" {
		named = texts{b.single}
	}
	for _, name := range named {
		at := slices.IndexFunc(nodes, func(n machine) bool { return n.Name == name })
		if at < 0 {
			return nil, fmt.Errorf("there is no node %s", name)
		}
		if why := nodes[at].refuses(b.workload(), model); why != "" {
			return nil, fmt.Errorf("%s %s", name, why)
		}
		out = append(out, team{b.labels[nodes[at].ID], nodes[at : at+1]})
	}
	if len(all) == 0 {
		what := "can do this work"
		if model != "" {
			what = "has the model " + model
		}
		return nil, fmt.Errorf("no computer that takes tasks now %s", what)
	}
	if len(b.only) > 0 || (b.single != "" && len(all) == 1) {
		return out, nil
	}
	if len(all) == 1 {
		return []team{{b.labels[all[0].ID], all}}, nil
	}
	return append(out, team{fmt.Sprintf("all %d", len(all)), all}), nil
}

func (b *bench) say(format string, a ...any) { fmt.Fprintf(b.log, format+"\n", a...) }

func (b *bench) measure(ctx context.Context, model string, teams []team) (*modelResult, error) {
	m := &modelResult{Name: b.shown(model), Runs: []runResult{}}
	var everybody []machine
	for _, t := range teams {
		for _, n := range t.nodes {
			if !slices.ContainsFunc(everybody, func(o machine) bool { return o.ID == n.ID }) {
				everybody = append(everybody, n)
			}
			for _, r := range n.Capabilities.Runtimes {
				for _, k := range r.Models {
					if k.Name == model && model != "" {
						m.Mock = m.Mock || r.Type == "mock"
						m.SizeMB = max(m.SizeMB, k.SizeMB)
					}
				}
			}
		}
	}
	if model != "" {
		if err := b.warmUp(ctx, m, model, everybody); err != nil {
			return nil, err
		}
		if m.Skipped != "" {
			return m, nil
		}
	}
	for _, t := range teams {
		r := runResult{Name: t.name, Available: len(t.nodes), Computers: []string{}, Rounds: []round{}}
		for _, n := range t.nodes {
			r.Computers = append(r.Computers, b.labels[n.ID])
		}
		m.Runs = append(m.Runs, r)
	}
	for n := range b.rounds {
		// The teams take turns, so that a change in the load of the computers meets all of them.
		for i, t := range teams {
			r, mock, err := b.round(ctx, n+1, model, t.nodes, b.items)
			if err != nil {
				return nil, err
			}
			m.Mock = m.Mock || mock
			m.Runs[i].Rounds = append(m.Runs[i].Rounds, *r)
			b.say("%s, round %d of %d, %s: %d of %d tasks in %.2f s", cmp.Or(m.Name, "no model"), n+1, b.rounds, t.name, r.Succeeded, r.Tasks, r.Seconds)
		}
	}
	for i := range m.Runs {
		m.Runs[i].count()
	}
	// --single has the one computer first and all of them after it.
	if one := m.Runs[0].Result.Seconds; b.single != "" && len(m.Runs) == 2 && one != nil && m.Runs[1].Result.Seconds != nil {
		f := one.Median / m.Runs[1].Result.Seconds.Median
		m.AllComparedWithOne = &f
	}
	return m, nil
}

// warmUp lets every computer load the model with one task, which is not in the results.
func (b *bench) warmUp(ctx context.Context, m *modelResult, model string, nodes []machine) error {
	b.say("%s: warm-up, computers: %d", m.Name, len(nodes))
	failed := map[string]string{}
	// All of them load at the same time, as they would in a batch.
	ids := make([]string, len(nodes))
	for i := range nodes {
		id, err := b.c.Submit(ctx, b.job("warm-up", model, nodes[i:i+1], 1), "")
		if err != nil {
			return err
		}
		ids[i] = id
	}
	for i, n := range nodes {
		j, err := b.wait(ctx, ids[i:])
		if err != nil {
			return err
		}
		if j.Status != "succeeded" {
			attempts, err := b.attempts(ctx, j)
			if err != nil {
				return err
			}
			failed[n.ID] = j.Status
			if len(attempts) > 0 {
				failed[n.ID] = attempts[len(attempts)-1].reason()
			}
		}
	}
	for _, n := range nodes {
		if why, yes := failed[n.ID]; yes {
			m.WarmUpFailed = append(m.WarmUpFailed, b.labels[n.ID]+": "+why)
			b.say("%s: the warm-up failed on %s: %s", m.Name, n.Name, why)
		}
	}
	if len(failed) == len(nodes) {
		m.Skipped = "the warm-up failed on every computer"
	}
	return nil
}

func (b *bench) job(title, model string, nodes []machine, n int) map[string]any {
	var ids []string
	for _, m := range nodes {
		ids = append(ids, m.ID)
	}
	need := map[string]any{"nodeIds": ids}
	items := make([]map[string]any, n)
	params := map[string]any{"maxTokens": b.work.MaxTokens, "temperature": b.work.Temperature}
	for i := range items {
		items[i] = map[string]any{"input": map[string]any{"prompt": b.work.Prompts[i%len(b.work.Prompts)]}}
	}
	if b.kind == "cpu" {
		params = map[string]any{"maxCharacters": 1000}
		for i := range items {
			items[i] = map[string]any{"input": map[string]any{"content": b.work.Prompts[0], "contentType": "text/html"}}
		}
	} else {
		need["model"] = model
	}
	return map[string]any{"name": fmt.Sprintf("Benchmark %s %s", b.work.Name, title), "classification": "public", "discardInputs": true,
		"workload": b.workload(), "params": params, "requirements": need, "items": items}
}

// wait waits for the first of the jobs. When the person interrupts, none of them stays behind to burden the computers.
func (b *bench) wait(ctx context.Context, ids []string) (*client.Job, error) {
	j, err := b.c.Wait(ctx, ids[0], nil)
	if ctx.Err() != nil {
		end, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		for _, id := range ids {
			_ = b.c.Do(end, "POST", "/api/v1/jobs/"+id+"/cancel", nil, nil)
		}
	}
	return j, err
}

type attempt struct {
	ID, TaskID, JobID, NodeID, Status, ErrorCode string
	Number                                       int
	LeasedAt                                     time.Time
	Metrics                                      *struct {
		DurationMS                float64
		InputTokens, OutputTokens int
		Mock                      bool
	}
}

// reason is a code and never a message, because a message can have an address in it.
func (a *attempt) reason() string { return cmp.Or(a.ErrorCode, a.Status) }

// attempts reads the history of a job from the newest attempts backwards.
func (b *bench) attempts(ctx context.Context, j *client.Job) ([]attempt, error) {
	var out []attempt
	seen := map[string]bool{}
	before := ""
	for j.Summary != nil && len(out) < j.Summary.Attempts {
		var page struct{ Items []attempt }
		if err := b.c.Do(ctx, "GET", "/api/v1/attempts?limit=500&before="+url.QueryEscape(before), nil, &page); err != nil {
			return nil, err
		}
		fresh := false
		for _, a := range page.Items {
			if seen[a.ID] {
				continue
			}
			seen[a.ID], fresh = true, true
			if a.JobID == j.ID {
				out = append(out, a)
			}
		}
		if !fresh {
			return nil, fmt.Errorf("the history has only %d of the %d tries of the job %s", len(out), j.Summary.Attempts, j.Name)
		}
		// Many attempts can begin at the same moment, so the next page begins with that moment again.
		before = page.Items[len(page.Items)-1].LeasedAt.Add(time.Microsecond).Format(time.RFC3339Nano)
	}
	slices.Reverse(out)
	return out, nil
}

// round runs one batch and measures it with the times of the controller, so the clock of this computer does not matter.
func (b *bench) round(ctx context.Context, n int, model string, nodes []machine, items int) (*round, bool, error) {
	id, err := b.c.Submit(ctx, b.job(fmt.Sprintf("round %d", n), model, nodes, items), "")
	if err != nil {
		return nil, false, err
	}
	j, err := b.wait(ctx, []string{id})
	if err != nil {
		return nil, false, err
	}
	list, err := b.attempts(ctx, j)
	if err != nil {
		return nil, false, err
	}
	r := &round{Round: n, Tasks: items, ByComputer: map[string]share{}}
	if j.Summary != nil {
		r.Succeeded = j.Summary.Tasks["succeeded"]
	}
	r.Failed = items - r.Succeeded
	if j.StartedAt != nil && j.FinishedAt != nil {
		r.Seconds = j.FinishedAt.Sub(*j.StartedAt).Seconds()
	}
	mock := j.Summary != nil && j.Summary.Mock
	first := map[string]bool{}
	var waits []float64
	took := map[string][]float64{}
	for _, a := range list {
		if first[a.TaskID] {
			r.Repeated++
		} else {
			first[a.TaskID] = true
			waits = append(waits, max(0, a.LeasedAt.Sub(j.CreatedAt).Seconds()))
		}
		if a.Status != "succeeded" {
			if r.Errors == nil {
				r.Errors = map[string]int{}
			}
			r.Errors[a.reason()]++
			continue
		}
		who := cmp.Or(b.labels[a.NodeID], "another computer")
		s := r.ByComputer[who]
		s.Tasks++
		if a.Metrics != nil {
			took[who] = append(took[who], a.Metrics.DurationMS/1000)
			r.InputTokens += a.Metrics.InputTokens
			r.OutputTokens += a.Metrics.OutputTokens
		}
		r.ByComputer[who] = s
	}
	for who, t := range took {
		s := r.ByComputer[who]
		s.MedianTaskSeconds = median(t)
		r.ByComputer[who] = s
	}
	if len(waits) > 0 {
		r.Wait = &waiting{median(waits), slices.Max(waits)}
	}
	if r.Seconds > 0 && r.Succeeded > 0 {
		r.TasksPerSecond = float64(r.Succeeded) / r.Seconds
		if r.OutputTokens > 0 {
			t := float64(r.OutputTokens) / r.Seconds
			r.OutputTokensPerSecond = &t
		}
	}
	return r, mock, nil
}

// shown hides the folders of a model that is known by its file, because they can have the name of a person or a company.
func (b *bench) shown(model string) string {
	if b.names || !(strings.HasPrefix(model, "/") || strings.HasPrefix(model, "~") || strings.Contains(model, `:\`)) {
		return model
	}
	return model[strings.LastIndexAny(model, `/\`)+1:]
}

func (b *bench) report(nodes []machine, plan [][]team) *report {
	r := &report{Format: reportFormat, FormatVersion: reportVersion, MeasuredAt: time.Now().UTC().Truncate(time.Second), Kind: b.kind, Meaning: meanings(b.kind), Workload: b.workload(),
		Prompts:    promptInfo{b.work.Name, b.work.Version, b.work.sum(), len(b.work.Prompts)},
		Parameters: parameters{Tasks: b.items, Rounds: b.rounds, MaxTokens: b.work.MaxTokens, Temperature: b.work.Temperature, WarmUp: b.kind == "model"},
		Computers:  []computer{}, Models: []modelResult{}}
	r.Versions.Dafctl = version.Version
	for _, n := range nodes {
		if !slices.ContainsFunc(plan, func(teams []team) bool {
			return slices.ContainsFunc(teams, func(t team) bool { return slices.ContainsFunc(t.nodes, func(o machine) bool { return o.ID == n.ID }) })
		}) {
			continue
		}
		c := n.Capabilities
		o := computer{Name: b.labels[n.ID], AgentVersion: c.AgentVersion, OS: c.OS.Family, MemoryMB: c.MemoryTotalMB, GPUs: []graphics{}, GPUDetection: c.GPUDetection,
			GPUAllowed: n.Limits.AllowGPU, TasksAtOnce: n.Limits.MaxConcurrentTasks, Runtimes: []runtimeInfo{}}
		o.CPU.Arch, o.CPU.Model, o.CPU.LogicalCores = c.CPU.Arch, c.CPU.Model, c.CPU.LogicalCores
		for _, g := range c.GPUs {
			o.GPUs = append(o.GPUs, graphics{g.Vendor, g.Model, g.MemoryMB, g.UnifiedMemory})
		}
		for _, t := range c.Runtimes {
			if t.Healthy && !t.External && slices.ContainsFunc(t.Models, func(k model) bool { return slices.Contains(b.models, k.Name) }) {
				o.Runtimes = append(o.Runtimes, runtimeInfo{t.Type, t.Version})
			}
		}
		r.Computers = append(r.Computers, o)
		if !slices.Contains(r.Versions.Agents, c.AgentVersion) {
			r.Versions.Agents = append(r.Versions.Agents, c.AgentVersion)
		}
		if n.RunningTasks > 0 {
			r.OtherWork = true
		}
		if !b.names {
			b.say("%s is %s (only here, not in the results)", o.Name, n.Name)
		}
	}
	return r
}

// save writes the files and shows the results. A file that cannot be written does not lose what was measured.
func (b *bench) save(r *report, out io.Writer) error {
	doc := r.document()
	var failed error
	for _, f := range []struct {
		name  string
		write func(io.Writer) error
	}{{b.jsonFile, r.json}, {b.markdownFile, doc.markdown}} {
		switch f.name {
		case "":
			continue
		case "-": // for a pipe; the text for people goes beside it
			failed = errors.Join(failed, f.write(out))
			out = b.log
			continue
		}
		to, err := os.Create(f.name)
		if err == nil {
			err = errors.Join(f.write(to), to.Close())
		}
		failed = errors.Join(failed, err)
	}
	return errors.Join(doc.text(out), failed)
}
