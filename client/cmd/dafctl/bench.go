package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/client"
)

// bench runs the same batch on one node and on all of them. Every task goes through the whole path: queue, scheduler,
// mutual TLS, a new process on the node, the check of the result and the database.
type bench struct {
	single        string
	items, rounds int
	kind          string
}

func (b *bench) job(round int, nodes []string) map[string]any {
	job := map[string]any{"name": fmt.Sprintf("Benchmark %s %d", b.kind, round), "discardInputs": true, "requirements": map[string]any{"nodeIds": nodes}}
	items := make([]map[string]any, b.items)
	switch b.kind {
	case "cpu":
		// Parsing a document of 1.5 MB: work for the processor, without a model.
		text := "<h1>Report</h1>" + strings.Repeat("<h2>Part</h2><p>The <b>meeting</b> decided to renew the agreement &amp; the budget of 2027.</p><ul><li>One</li><li>Two</li></ul>\n", 12000)
		for i := range items {
			items[i] = map[string]any{"input": map[string]any{"content": text, "contentType": "text/html"}}
		}
		job["workload"], job["params"] = "document.process", map[string]any{"maxCharacters": 1000}
	default:
		for i := range items {
			items[i] = map[string]any{"input": map[string]any{"text": fmt.Sprintf("Document %d is about the budget. The meeting was in January. Nobody was against it.", i)}}
		}
		job["workload"], job["params"] = "text.summarize", map[string]any{"maxSentences": 1}
	}
	job["items"] = items
	return job
}

func (b *bench) run(ctx context.Context, c *client.Client) error {
	list, err := c.Nodes(ctx)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(list, func(n client.Node) bool { return n.Name == b.single })
	if at < 0 || b.items < 1 || b.rounds < 1 || (b.kind != "model" && b.kind != "cpu") {
		return fmt.Errorf("bench needs --single with the name of the one node, and sensible numbers")
	}
	sets := []struct {
		title string
		nodes []string
	}{{"one node", []string{list[at].ID}}, {"all nodes", nil}}
	times := make([][]time.Duration, len(sets))
	shares := make([]map[string]int, len(sets))
	// The sets take turns, so that a change in the load of the machine meets both.
	for r := range b.rounds {
		for i, s := range sets {
			id, err := c.Submit(ctx, b.job(r+1, s.nodes), "")
			if err != nil {
				return err
			}
			j, err := c.Wait(ctx, id, nil)
			if err != nil {
				return err
			}
			if j.Status != "succeeded" {
				return fmt.Errorf("%s ended as %s", j.Name, j.Status)
			}
			times[i] = append(times[i], j.FinishedAt.Sub(*j.StartedAt))
			shares[i] = j.Summary.ByNode
			if s.nodes == nil && len(j.Summary.ByNode) < 2 {
				return fmt.Errorf("only %d node took part", len(j.Summary.ByNode))
			}
		}
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "%s, %d tasks, %d rounds\tMEDIAN\tFASTEST\tSLOWEST\tTASKS/S\tLAST ROUND BY NODE\n", b.kind, b.items, b.rounds)
	medians := make([]time.Duration, len(sets))
	for i, s := range sets {
		slices.Sort(times[i])
		m := times[i][len(times[i])/2]
		medians[i] = m
		var by []string
		for _, n := range slices.Sorted(maps.Keys(shares[i])) {
			by = append(by, fmt.Sprintf("%s %d", n, shares[i][n]))
		}
		fmt.Fprintf(w, "%s\t%.2f s\t%.2f s\t%.2f s\t%.1f\t%s\n", s.title, m.Seconds(), times[i][0].Seconds(), times[i][len(times[i])-1].Seconds(), float64(b.items)/m.Seconds(), strings.Join(by, ", "))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Printf("All nodes were %.2f times as fast as one.\n", medians[0].Seconds()/medians[1].Seconds())
	return nil
}
