// dafctl uses a controller from the command line: it enrolls nodes, submits jobs, reads results and measures how fast
// the computers and models are.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/client"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
)

const usage = `Usage: dafctl <command>

  nodes                          list the nodes
  enroll-token [--label text] [--hours n]
                                 make a one-time token for a new node
  requests                       list the nodes that wait for an approval
  approve [--fingerprint f] <id or node name>
                                 approve a node; compare the fingerprint with the one that the agent shows
  reject <id or node name>
  submit [--key k] [--wait] <job.json or ->
                                 submit a job and print its id
  job <id>                       show a job
  wait <id>                      wait for the end of a job; exits with 1 when it did not succeed
  results [--stage s] <id>       print the results as JSON Lines
  cancel <id>
  history [--status s]           print the latest attempts: which node did what
  bench [--model m]... [--single node | --only node...] [--prompts set] [--items n] [--rounds n]
        [--json file] [--markdown file] [--names] [--kind model|cpu]
                                 measure how fast models answer: on all nodes, on one node against all of them
                                 (--single), or on each named node alone (--only). Sets of prompts: short-en, short-fi,
                                 long-en, long-fi. The results have "computer 1" instead of names without --names
  bench compare <a.json> <b.json>
                                 compare two results of bench --json that did the same work
  version

Environment: DAF_URL (default http://localhost:8520) and DAF_TOKEN, an API token of the controller. For the first steps
DAF_EMAIL and DAF_PASSWORD work too. DAF_TOKEN_FILE and DAF_PASSWORD_FILE read the secret from a file.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dafctl:", err)
		os.Exit(1)
	}
}

func secret(name string) (string, error) {
	if f := os.Getenv(name + "_FILE"); f != "" {
		raw, err := os.ReadFile(f)
		return strings.TrimSpace(string(raw)), err
	}
	return os.Getenv(name), nil
}

func connect(ctx context.Context) (*client.Client, error) {
	c := &client.Client{URL: os.Getenv("DAF_URL")}
	if c.URL == "" {
		c.URL = "http://localhost:8520"
	}
	var err error
	if c.Token, err = secret("DAF_TOKEN"); err != nil || c.Token != "" {
		return c, err
	}
	password, err := secret("DAF_PASSWORD")
	if err != nil {
		return nil, err
	}
	if password == "" {
		return nil, errors.New("set DAF_TOKEN, or DAF_EMAIL and DAF_PASSWORD")
	}
	return c, c.Login(ctx, os.Getenv("DAF_EMAIL"), password)
}

type request struct {
	ID             string `json:"id"`
	NodeName       string `json:"nodeName"`
	Status         string `json:"status"`
	KeyFingerprint string `json:"keyFingerprint"`
	Address        string `json:"remoteAddress"`
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, usage)
		return nil
	}
	command := args[0]
	if command == "bench" && len(args) > 1 && args[1] == "compare" { // needs no controller
		if len(args) != 4 {
			return errors.New("bench compare takes the names of two files; see dafctl help")
		}
		return compare(os.Stdout, args[2], args[3])
	}
	if command == "version" {
		fmt.Println(version.Version)
		return nil
	}
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	label := f.String("label", "dafctl", "")
	hours := f.Int("hours", 24, "")
	fingerprint := f.String("fingerprint", "", "")
	key := f.String("key", "", "")
	wait := f.Bool("wait", false, "")
	stage := f.String("stage", "", "")
	status := f.String("status", "", "")
	b := bench{log: os.Stderr}
	f.Var(&b.models, "model", "")
	f.Var(&b.only, "only", "")
	f.StringVar(&b.single, "single", "", "")
	f.StringVar(&b.prompts, "prompts", "short-en", "")
	f.IntVar(&b.items, "items", 0, "") // 0: the default of the kind
	f.IntVar(&b.rounds, "rounds", 3, "")
	f.StringVar(&b.kind, "kind", "model", "")
	f.BoolVar(&b.names, "names", false, "")
	f.StringVar(&b.jsonFile, "json", "", "")
	f.StringVar(&b.markdownFile, "markdown", "", "")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	need := map[string]int{"approve": 1, "reject": 1, "submit": 1, "job": 1, "wait": 1, "results": 1, "cancel": 1}[command]
	if f.NArg() != need {
		return fmt.Errorf("%s takes %d arguments after its options; see dafctl help", command, need)
	}
	c, err := connect(ctx)
	if err != nil {
		return err
	}
	switch command {
	case "nodes":
		return nodes(ctx, c)
	case "enroll-token":
		var out struct{ Token string }
		if err := c.Do(ctx, "POST", "/api/v1/enrollment/tokens", map[string]any{"label": *label, "expiresInHours": *hours}, &out); err != nil {
			return err
		}
		fmt.Println(out.Token)
		return nil
	case "requests":
		list, err := requests(ctx, c)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNODE\tADDRESS\tKEY FINGERPRINT")
		for _, r := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.ID, r.NodeName, r.Address, r.KeyFingerprint)
		}
		return w.Flush()
	case "approve", "reject":
		return decide(ctx, c, command, f.Arg(0), *fingerprint)
	case "submit":
		return submit(ctx, c, f.Arg(0), *key, *wait)
	case "job":
		var j any
		if err := c.Do(ctx, "GET", "/api/v1/jobs/"+f.Arg(0), nil, &j); err != nil {
			return err
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		return e.Encode(j)
	case "wait":
		return follow(ctx, c, f.Arg(0))
	case "results":
		return c.Results(ctx, f.Arg(0), *stage, os.Stdout)
	case "cancel":
		return c.Do(ctx, "POST", "/api/v1/jobs/"+f.Arg(0)+"/cancel", nil, nil)
	case "history":
		return history(ctx, c, *status)
	case "bench":
		b.c = c
		return b.run(ctx, os.Stdout)
	}
	return fmt.Errorf("there is no command %s; see dafctl help", command)
}

func nodes(ctx context.Context, c *client.Client) error {
	list, err := c.Nodes(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NODE\tCONNECTED\tTASKS\tNEW TASKS\tCPU\tFREE MEMORY\tID")
	for _, n := range list {
		slots, state, cpu, memory := "-", "-", "-", "-"
		if n.Limits != nil {
			slots = fmt.Sprintf("%d/%d", n.RunningTasks, n.Limits.MaxConcurrentTasks)
		}
		if s := n.NodeStatus; s != nil && n.Connected {
			state, cpu, memory = "yes", fmt.Sprintf("%.0f %%", s.CPUPercent), fmt.Sprintf("%d MB", s.MemoryAvailableMB)
			if !s.Accepting {
				state = "no: " + strings.Join(s.Reasons, ", ")
			}
		}
		fmt.Fprintf(w, "%s\t%t\t%s\t%s\t%s\t%s\t%s\n", n.Name, n.Connected, slots, state, cpu, memory, n.ID)
	}
	return w.Flush()
}

func requests(ctx context.Context, c *client.Client) ([]request, error) {
	var out struct{ Items []request }
	err := c.Do(ctx, "GET", "/api/v1/enrollment/requests", nil, &out)
	return slices.DeleteFunc(out.Items, func(r request) bool { return r.Status != "pending" }), err
}

func decide(ctx context.Context, c *client.Client, command, which, fingerprint string) error {
	list, err := requests(ctx, c)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(r request) bool { return r.ID != which && r.NodeName != which })
	switch {
	case len(list) == 0:
		return fmt.Errorf("no waiting request of %s", which)
	case len(list) > 1:
		return fmt.Errorf("%s has %d waiting requests; use the id and check the fingerprint", which, len(list))
	case fingerprint != "" && !strings.EqualFold(fingerprint, list[0].KeyFingerprint):
		return errors.New("the fingerprint is another one: this is not the computer that you mean")
	}
	return c.Do(ctx, "POST", "/api/v1/enrollment/requests/"+list[0].ID+"/"+command, nil, nil)
}

func submit(ctx context.Context, c *client.Client, file, key string, wait bool) error {
	var raw []byte
	var err error
	if file == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(file)
	}
	if err != nil {
		return err
	}
	if !json.Valid(raw) {
		return fmt.Errorf("%s is not JSON", file)
	}
	id, err := c.Submit(ctx, json.RawMessage(raw), key)
	if err != nil {
		return err
	}
	fmt.Println(id)
	if wait {
		return follow(ctx, c, id)
	}
	return nil
}

func follow(ctx context.Context, c *client.Client, id string) error {
	last := ""
	j, err := c.Wait(ctx, id, func(j *client.Job) {
		done, all := 0, 0
		for _, stage := range j.Counts {
			for status, n := range stage {
				all += n
				if !slices.Contains([]string{"queued", "leased", "running", "blocked"}, status) {
					done += n
				}
			}
		}
		if text := fmt.Sprintf("%s: %d of %d tasks", j.Status, done, all); text != last {
			last = text
			fmt.Fprintln(os.Stderr, text)
		}
	})
	if err != nil {
		return err
	}
	if s := j.Summary; s != nil && j.StartedAt != nil && j.FinishedAt != nil {
		fmt.Fprintf(os.Stderr, "%s in %s; succeeded by node: %v; attempts %d, lost with a node %d\n",
			j.Status, j.FinishedAt.Sub(*j.StartedAt).Round(time.Millisecond), s.ByNode, s.Attempts, s.Lost)
		if s.Mock {
			fmt.Fprintln(os.Stderr, "These results come from the mock model: simple rules, not artificial intelligence.")
		}
	}
	if j.Status != "succeeded" {
		return fmt.Errorf("the job ended as %s", j.Status)
	}
	return nil
}

func history(ctx context.Context, c *client.Client, status string) error {
	var out struct {
		Items []struct {
			JobName, NodeName, Workload, Status, ErrorCode string
			Number                                         int
			StartedAt, FinishedAt                          *time.Time
		}
	}
	if err := c.Do(ctx, "GET", "/api/v1/attempts?limit=25&status="+status, nil, &out); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "JOB\tWORKLOAD\tNODE\tTRY\tSTATUS\tTIME\tREASON")
	for _, a := range out.Items {
		took := "-"
		if a.StartedAt != nil && a.FinishedAt != nil {
			took = a.FinishedAt.Sub(*a.StartedAt).Round(time.Millisecond).String()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", a.JobName, a.Workload, a.NodeName, a.Number, a.Status, took, a.ErrorCode)
	}
	return w.Flush()
}
