package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// The name and the version of the file that --json writes. Another meaning of a field is a new version.
const (
	reportFormat  = "daf-benchmark"
	reportVersion = 1
)

type report struct {
	Format        string    `json:"format"`
	FormatVersion int       `json:"formatVersion"`
	MeasuredAt    time.Time `json:"measuredAt"`
	Versions      struct {
		Dafctl     string   `json:"dafctl"`
		Controller string   `json:"controller"`
		Agents     []string `json:"agents"`
	} `json:"versions"`
	Kind       string            `json:"kind"`
	Workload   string            `json:"workload"`
	Prompts    promptInfo        `json:"prompts"`
	Parameters parameters        `json:"parameters"`
	Meaning    map[string]string `json:"meaning"` // what each number is and where it comes from
	OtherWork  bool              `json:"otherWorkAtStart"`
	Computers  []computer        `json:"computers"`
	Models     []modelResult     `json:"models"`
}

type promptInfo struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
	Count   int    `json:"count"`
}

func (p promptInfo) String() string {
	return fmt.Sprintf("%s v%d (SHA-256 %.12s)", p.Name, p.Version, p.SHA256)
}

type parameters struct {
	Tasks       int     `json:"tasks"`
	Rounds      int     `json:"rounds"`
	MaxTokens   int     `json:"maxTokens"`
	Temperature float64 `json:"temperature"`
	WarmUp      bool    `json:"warmUp"`
}

type computer struct {
	Name         string `json:"name"`
	AgentVersion string `json:"agentVersion"`
	OS           string `json:"os"`
	CPU          struct {
		Arch         string `json:"arch"`
		Model        string `json:"model"`
		LogicalCores int    `json:"logicalCores"`
	} `json:"cpu"`
	MemoryMB     int           `json:"memoryMb"`
	GPUs         []graphics    `json:"gpus"`
	GPUDetection string        `json:"gpuDetection"`
	GPUAllowed   bool          `json:"gpuAllowed"`
	TasksAtOnce  int           `json:"tasksAtOnce"`
	Runtimes     []runtimeInfo `json:"runtimes"`
}

type graphics struct {
	Vendor       string `json:"vendor"`
	Model        string `json:"model"`
	MemoryMB     int    `json:"videoMemoryMb"` // 0 when it is not known or is shared with the system
	SharedMemory bool   `json:"sharedMemory"`
}

type runtimeInfo struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

type modelResult struct {
	Name               string      `json:"name"` // empty for work without a model
	Mock               bool        `json:"mock"`
	SizeMB             int         `json:"sizeMb"`
	WarmUpFailed       []string    `json:"warmUpFailed,omitempty"`
	Skipped            string      `json:"skipped,omitempty"`
	AllComparedWithOne *float64    `json:"allComparedWithOne,omitempty"`
	Runs               []runResult `json:"runs"`
}

// runResult is what one computer, or all of them together, did in all rounds.
type runResult struct {
	Name      string   `json:"name"`
	Available int      `json:"availableComputers"`
	Computers []string `json:"computers"`
	Result    totals   `json:"result"`
	Rounds    []round  `json:"rounds"`
}

type totals struct {
	Seconds               *spread        `json:"seconds"` // missing when nothing succeeded
	TasksPerSecond        *float64       `json:"tasksPerSecond"`
	OutputTokensPerSecond *float64       `json:"outputTokensPerSecond"`
	Wait                  *waiting       `json:"waitSeconds"`
	Succeeded             int            `json:"succeeded"`
	Failed                int            `json:"failed"`
	Repeated              int            `json:"repeated"`
	Errors                map[string]int `json:"errors,omitempty"`
}

type spread struct {
	Median  float64 `json:"median"`
	Fastest float64 `json:"fastest"`
	Slowest float64 `json:"slowest"`
}

type waiting struct {
	Median  float64 `json:"median"`
	Longest float64 `json:"longest"`
}

type round struct {
	Round                 int              `json:"round"`
	Seconds               float64          `json:"seconds"`
	Tasks                 int              `json:"tasks"`
	Succeeded             int              `json:"succeeded"`
	Failed                int              `json:"failed"`
	Repeated              int              `json:"repeated"`
	Errors                map[string]int   `json:"errors,omitempty"`
	TasksPerSecond        float64          `json:"tasksPerSecond"`
	InputTokens           int              `json:"inputTokens"`
	OutputTokens          int              `json:"outputTokens"`
	OutputTokensPerSecond *float64         `json:"outputTokensPerSecond"`
	Wait                  *waiting         `json:"waitSeconds"`
	ByComputer            map[string]share `json:"byComputer"`
}

type share struct {
	Tasks             int     `json:"tasks"`
	MedianTaskSeconds float64 `json:"medianTaskSeconds"`
}

func meanings(kind string) map[string]string {
	m := map[string]string{
		"seconds":           "measured: from the start of the first task of a round to the end of the last one, by the clock of the controller",
		"tasksPerSecond":    "calculated from measured values: succeeded tasks / seconds; the result is the median of the rounds",
		"waitSeconds":       "measured: from the submission of the job until a computer got the task; the tasks of a round wait for each other",
		"failed":            "counted: tasks that did not succeed after all their tries",
		"repeated":          "counted: new tries after a failure or a lost or refusing computer",
		"medianTaskSeconds": "measured by the computer that did the task: the start of its process, the model and the result",
		"computers":         "reported by the agent of each computer",
	}
	if kind == "model" {
		m["outputTokensPerSecond"] = "calculated from measured values, END TO END: output tokens of all tasks / seconds. It includes the handling of the prompts, the start of the processes and the waiting, so it is lower than the speed that a model's own program shows"
		m["inputTokens"] = "counted by the AI runtime; 0 when it does not tell"
		m["outputTokens"] = "counted by the AI runtime; 0 when it does not tell"
	}
	return m
}

func median(v []float64) float64 {
	v = slices.Sorted(slices.Values(v))
	if len(v)%2 == 0 {
		return (v[len(v)/2-1] + v[len(v)/2]) / 2
	}
	return v[len(v)/2]
}

// count makes the result of the rounds. A round in which nothing succeeded has no speed, and it still counts as failed.
func (r *runResult) count() {
	t := totals{}
	var seconds, tasks, tokens, waits []float64
	longest := 0.0
	for _, n := range r.Rounds {
		t.Succeeded += n.Succeeded
		t.Failed += n.Failed
		t.Repeated += n.Repeated
		for k, c := range n.Errors {
			if t.Errors == nil {
				t.Errors = map[string]int{}
			}
			t.Errors[k] += c
		}
		if n.Wait != nil {
			waits = append(waits, n.Wait.Median)
			longest = max(longest, n.Wait.Longest)
		}
		if n.Succeeded > 0 && n.Seconds > 0 {
			seconds, tasks = append(seconds, n.Seconds), append(tasks, n.TasksPerSecond)
			if n.OutputTokensPerSecond != nil {
				tokens = append(tokens, *n.OutputTokensPerSecond)
			}
		}
	}
	middle := func(v []float64) *float64 {
		if len(v) == 0 {
			return nil
		}
		m := median(v)
		return &m
	}
	if len(seconds) > 0 {
		t.Seconds = &spread{median(seconds), slices.Min(seconds), slices.Max(seconds)}
	}
	if len(waits) > 0 {
		t.Wait = &waiting{median(waits), longest}
	}
	t.TasksPerSecond, t.OutputTokensPerSecond = middle(tasks), middle(tokens)
	r.Result = t
}

func (r *report) json(w io.Writer) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(r)
}

// --- For people: the same document as text and as Markdown ------------------------------------------------------------

type printout []part

type part struct {
	title string
	table [][]string // the first row has the names of the columns
	notes []string
}

func (d printout) text(w io.Writer) error {
	for i, p := range d {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if p.title != "" {
			fmt.Fprintln(w, p.title)
		}
		t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for n, row := range p.table {
			line := strings.Join(row, "\t")
			if n == 0 {
				if line = strings.ToUpper(line); strings.TrimSpace(line) == "" {
					continue
				}
			}
			fmt.Fprintln(t, line)
		}
		if err := t.Flush(); err != nil {
			return err
		}
		if len(p.notes) > 0 {
			fmt.Fprintln(w)
		}
		for _, n := range p.notes {
			if _, err := fmt.Fprintln(w, n); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d printout) markdown(w io.Writer) error {
	cell := strings.NewReplacer("|", `\|`, "\n", " ", "<", "&lt;")
	var b strings.Builder
	for i, p := range d {
		if p.title != "" {
			fmt.Fprintf(&b, "%s %s\n\n", strings.Repeat("#", min(i+1, 2)), cell.Replace(p.title))
		}
		for n, row := range p.table {
			for _, c := range row {
				b.WriteString("| " + cell.Replace(c) + " ")
			}
			b.WriteString("|\n")
			if n == 0 {
				b.WriteString(strings.Repeat("|---", len(row)) + "|\n")
			}
		}
		if len(p.table) > 0 {
			b.WriteString("\n")
		}
		for _, n := range p.notes {
			fmt.Fprintf(&b, "- %s\n", cell.Replace(n))
		}
		if len(p.notes) > 0 {
			b.WriteString("\n")
		}
	}
	_, err := io.WriteString(w, strings.TrimRight(b.String(), "\n")+"\n")
	return err
}

func seconds(f float64) string { return fmt.Sprintf("%.2f s", f) }

func rate(f *float64, decimals int) string {
	if f == nil {
		return "-"
	}
	return fmt.Sprintf("%.*f", decimals, *f)
}

func gigabytes(mb int) string { return fmt.Sprintf("%.1f GB", float64(mb)/1024) }

func (m *modelResult) title() string {
	if m.Name == "" {
		return "no model"
	}
	if m.Mock {
		return m.Name + " (MOCK)"
	}
	return m.Name
}

const mockNote = "MOCK: this is not a real model. It follows simple rules, waits for a set time and counts words as tokens. Its numbers tell only what the framework costs."

func hardware(list []computer) [][]string {
	t := [][]string{{"Computer", "Processor", "Memory", "Graphics and its memory", "Tasks at once", "Runtime"}}
	for _, c := range list {
		var gpus, runtimes []string
		for _, g := range c.GPUs {
			size := "memory not known"
			if g.SharedMemory {
				size = "shared memory"
			} else if g.MemoryMB > 0 {
				size = gigabytes(g.MemoryMB)
			}
			gpus = append(gpus, fmt.Sprintf("%s (%s)", g.Model, size))
		}
		switch {
		case len(gpus) == 0 && c.GPUDetection == "unsupported":
			gpus = []string{"not known"}
		case len(gpus) == 0:
			gpus = []string{"none found"}
		case !c.GPUAllowed:
			gpus = append(gpus, "not allowed for tasks")
		}
		for _, r := range c.Runtimes {
			name := r.Type
			if r.Version != "" && r.Version != r.Type {
				name += " " + r.Version
			}
			runtimes = append(runtimes, name)
		}
		t = append(t, []string{c.Name, strings.TrimSpace(fmt.Sprintf("%s, %d threads, %s %s", cmp.Or(c.CPU.Model, "not known"), c.CPU.LogicalCores, c.OS, c.CPU.Arch)), gigabytes(c.MemoryMB),
			strings.Join(gpus, ", "), fmt.Sprint(c.TasksAtOnce), cmp.Or(strings.Join(runtimes, ", "), "-")})
	}
	return t
}

func (r *report) document() printout {
	about := [][]string{{"", ""}, {"Time", r.MeasuredAt.Format("2006-01-02 15:04 UTC")},
		{"Versions", fmt.Sprintf("controller %s, agents %s, dafctl %s", r.Versions.Controller, strings.Join(r.Versions.Agents, ", "), r.Versions.Dafctl)},
		{"Work", fmt.Sprintf("%s: %d tasks in a round, %d rounds", r.Workload, r.Parameters.Tasks, r.Parameters.Rounds)}}
	what := "Benchmark without a model"
	if r.Kind == "model" {
		what = "Benchmark of models"
		about = append(about, []string{"Prompts", r.Prompts.String()}, []string{"Settings", fmt.Sprintf("temperature %g, at most %d output tokens, one warm-up task on each computer that is not in the results", r.Parameters.Temperature, r.Parameters.MaxTokens)})
	} else {
		about = append(about, []string{"Input", r.Prompts.String()})
	}
	d := printout{{title: what, table: about}, {title: "Computers (reported by their agents)", table: hardware(r.Computers)}}
	table := [][]string{{"Model", "Computers", "Median", "Fastest", "Slowest", "Tasks/s", "Output tokens/s", "Wait", "Failed", "Repeated"}}
	shares := [][]string{{"Model", "Computers", "Round", "Time", "Output tokens", "Failed", "Repeated", "Tasks by computer (median time of a task)"}}
	var notes []string
	mock, troubled := false, false
	for _, m := range r.Models {
		mock = mock || m.Mock
		if m.Skipped != "" {
			table = append(table, []string{m.title(), "not measured: " + m.Skipped, "-", "-", "-", "-", "-", "-", "-", "-"})
		}
		for _, w := range m.WarmUpFailed {
			notes = append(notes, fmt.Sprintf("%s: the warm-up failed on %s", m.title(), w))
		}
		for _, run := range m.Runs {
			t := run.Result
			row := []string{m.title(), run.Name, "-", "-", "-", rate(t.TasksPerSecond, 2), rate(t.OutputTokensPerSecond, 1), "-", fmt.Sprint(t.Failed), fmt.Sprint(t.Repeated)}
			if t.Seconds != nil {
				row[2], row[3], row[4] = seconds(t.Seconds.Median), seconds(t.Seconds.Fastest), seconds(t.Seconds.Slowest)
			}
			if t.Wait != nil {
				row[7] = seconds(t.Wait.Median)
			}
			table = append(table, row)
			troubled = troubled || t.Failed > 0 || t.Repeated > 0
			for _, k := range slices.Sorted(maps.Keys(t.Errors)) {
				notes = append(notes, fmt.Sprintf("%s, %s: %d tries ended as %s", m.title(), run.Name, t.Errors[k], k))
			}
			for _, n := range run.Rounds {
				var by []string
				for _, who := range slices.Sorted(maps.Keys(n.ByComputer)) {
					by = append(by, fmt.Sprintf("%s: %d (%s)", who, n.ByComputer[who].Tasks, seconds(n.ByComputer[who].MedianTaskSeconds)))
				}
				shares = append(shares, []string{m.title(), run.Name, fmt.Sprint(n.Round), seconds(n.Seconds), fmt.Sprint(n.OutputTokens), fmt.Sprint(n.Failed), fmt.Sprint(n.Repeated), cmp.Or(strings.Join(by, ", "), "-")})
			}
		}
		if m.AllComparedWithOne != nil {
			notes = append(notes, fmt.Sprintf("%s: all computers were %.2f times as fast as one.", m.title(), *m.AllComparedWithOne))
		}
	}
	if mock {
		notes = append(notes, mockNote)
	}
	if troubled {
		notes = append(notes, "Some tasks failed or were tried again, and the times have that too. Do not compare these with a run without failures.")
	}
	if r.OtherWork {
		notes = append(notes, "The computers had other tasks when the measurement began, so the times can be longer than they would be.")
	}
	facts := []string{"Time, tries and waiting are measured by the controller, and the rates are calculated from them. Nothing here is an estimate."}
	if r.Kind == "model" {
		facts = append(facts, "Output tokens/s is END TO END: it includes the handling of the prompt, the start of a process for each task and the waiting. The program of a model shows a higher number.",
			"This tells how fast the answers came. It tells nothing of how good they are.")
	}
	facts = append(facts, "Wait is the median time from the submission until a computer got the task. The tasks of a round wait for each other.")
	return append(d, part{title: "Results", table: table, notes: append(notes, facts...)}, part{title: "Every round", table: shares})
}

// --- Comparing two files ------------------------------------------------------------------------------------------------

func readReport(name string) (*report, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	r := &report{}
	if err := json.Unmarshal(raw, r); err != nil || r.Format != reportFormat {
		return nil, fmt.Errorf("%s is not a file that dafctl bench --json has written", name)
	}
	if r.FormatVersion != reportVersion {
		return nil, fmt.Errorf("%s has version %d of the format, and this dafctl reads version %d", name, r.FormatVersion, reportVersion)
	}
	return r, nil
}

// differences are the reasons why two results do not tell the same thing.
func differences(a, b *report) (out []string) {
	look := func(what string, x, y any) {
		if x != y {
			out = append(out, fmt.Sprintf("%s: %v and %v", what, x, y))
		}
	}
	look("work", a.Workload, b.Workload)
	look("set of prompts", a.Prompts.String(), b.Prompts.String())
	if a.Prompts.SHA256 != b.Prompts.SHA256 && len(out) == 0 {
		out = append(out, "set of prompts: the texts are not the same")
	}
	look("tasks in a round", a.Parameters.Tasks, b.Parameters.Tasks)
	look("most output tokens", a.Parameters.MaxTokens, b.Parameters.MaxTokens)
	look("temperature", a.Parameters.Temperature, b.Parameters.Temperature)
	look("warm-up", a.Parameters.WarmUp, b.Parameters.WarmUp)
	return out
}

// partner finds the run of b that does the same as a run of a: the same computers, or else the only other one of its
// kind, so that one computer can be compared with another.
func partner(a, b *modelResult, run *runResult) *runResult {
	alone := func(m, other *modelResult) (out []int) {
		for i, r := range m.Runs {
			if r.Available == 1 && !slices.ContainsFunc(other.Runs, func(o runResult) bool { return o.Name == r.Name }) {
				out = append(out, i)
			}
		}
		return out
	}
	for i, r := range b.Runs {
		if r.Name == run.Name || (r.Available > 1 && run.Available > 1) {
			return &b.Runs[i]
		}
	}
	if x, y := alone(a, b), alone(b, a); run.Available == 1 && len(x) == 1 && len(y) == 1 {
		return &b.Runs[y[0]]
	}
	return nil
}

func compare(out io.Writer, first, second string) error {
	a, err := readReport(first)
	if err != nil {
		return err
	}
	b, err := readReport(second)
	if err != nil {
		return err
	}
	if d := differences(a, b); len(d) > 0 {
		return errors.New("these results cannot be compared, because they did not do the same work:\n  " + strings.Join(d, "\n  "))
	}
	about := [][]string{{"", "A", "B"}, {"File", first, second}, {"Time", a.MeasuredAt.Format("2006-01-02 15:04 UTC"), b.MeasuredAt.Format("2006-01-02 15:04 UTC")},
		{"Controller", a.Versions.Controller, b.Versions.Controller}, {"Agents", strings.Join(a.Versions.Agents, ", "), strings.Join(b.Versions.Agents, ", ")},
		{"Rounds", fmt.Sprint(a.Parameters.Rounds), fmt.Sprint(b.Parameters.Rounds)}}
	table := [][]string{{"Model", "Computers A", "Computers B", "Median A", "Median B", "Tokens/s A", "Tokens/s B", "Failed A", "Failed B", "B compared with A"}}
	var notes []string
	mock, troubled := false, false
	for i := range a.Models {
		m := &a.Models[i]
		at := slices.IndexFunc(b.Models, func(o modelResult) bool { return o.Name == m.Name })
		if at < 0 {
			notes = append(notes, m.title()+" is only in A.")
			continue
		}
		o := &b.Models[at]
		if m.Mock != o.Mock {
			notes = append(notes, m.title()+" and "+o.title()+" are not the same model: one of them is a mock.")
			continue
		}
		mock = mock || m.Mock
		for n := range m.Runs {
			x := &m.Runs[n]
			y := partner(m, o, x)
			if y == nil {
				notes = append(notes, fmt.Sprintf("%s, %s: there is nothing like it in B.", m.title(), x.Name))
				continue
			}
			troubled = troubled || x.Result.Failed+x.Result.Repeated+y.Result.Failed+y.Result.Repeated > 0
			row := []string{m.title(), x.Name, y.Name, "-", "-", rate(x.Result.OutputTokensPerSecond, 1), rate(y.Result.OutputTokensPerSecond, 1), fmt.Sprint(x.Result.Failed), fmt.Sprint(y.Result.Failed), "-"}
			if p, q := x.Result.Seconds, y.Result.Seconds; p != nil && q != nil && q.Median > 0 {
				row[3], row[4], row[9] = seconds(p.Median), seconds(q.Median), fmt.Sprintf("%.2f times as fast", p.Median/q.Median)
			}
			table = append(table, row)
		}
	}
	for i := range b.Models {
		if m := &b.Models[i]; !slices.ContainsFunc(a.Models, func(o modelResult) bool { return o.Name == m.Name }) {
			notes = append(notes, m.title()+" is only in B.")
		}
	}
	if mock {
		notes = append(notes, mockNote)
	}
	if troubled {
		notes = append(notes, "Some tasks failed or were tried again, and the times have that too.")
	}
	if a.OtherWork || b.OtherWork {
		notes = append(notes, "The computers had other tasks when one of the measurements began.")
	}
	notes = append(notes, "The speed is compared by the median time of a round. It tells nothing of how good the answers are.")
	return printout{{title: "The same work: " + a.Prompts.String(), table: about}, {title: "Computers of A", table: hardware(a.Computers)}, {title: "Computers of B", table: hardware(b.Computers)},
		{title: "Comparison", table: table, notes: notes}}.text(out)
}
