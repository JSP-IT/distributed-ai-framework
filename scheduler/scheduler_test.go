package scheduler

import (
	"fmt"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func node(id string, change ...func(*Node)) Node {
	n := Node{
		ID: id, Online: true, Accepting: true, MaxClassification: "internal", MaxTasks: 2, FreeMemoryMB: 2048,
		Handlers: map[string]bool{"text.summarize@1": true, "document.process@1": true},
		Providers: []Provider{{Healthy: true, MaxClassification: "restricted",
			Models: map[string][]string{"small": {"generate"}, "vectors": {"embed"}}}},
	}
	for _, c := range change {
		c(&n)
	}
	return n
}

func task(id string, change ...func(*Task)) Task {
	t := Task{ID: id, QueuedAt: now, Priority: 5, Handler: "text.summarize@1", Category: "language",
		Capability: "generate", Classification: "internal", MemoryMB: 128}
	for _, c := range change {
		c(&t)
	}
	return t
}

func TestCheckReasons(t *testing.T) {
	cases := []struct {
		name string
		task Task
		node Node
		want Reason
	}{
		{"fits", task("t"), node("n"), ""},
		{"offline", task("t"), node("n", func(n *Node) { n.Online = false }), NodeOffline},
		{"local limits stop new tasks", task("t"), node("n", func(n *Node) { n.Accepting = false }), NodeNotAccepting},
		{"critical health", task("t"), node("n", func(n *Node) { n.Critical = true }), NodeUnhealthy},
		{"no free slot", task("t"), node("n", func(n *Node) { n.RunningTasks = 2 }), NodeFull},
		{"handler of another version", task("t", func(t *Task) { t.Handler = "text.summarize@2" }), node("n"), NoHandler},
		{"category", task("t"), node("n", func(n *Node) { n.AllowedCategories = []string{"documents"} }), CategoryNotAllowed},
		{"classification", task("t", func(t *Task) { t.Classification = "confidential" }), node("n"), ClassificationTooHigh},
		{"unknown classification is refused", task("t", func(t *Task) { t.Classification = "secret" }), node("n"), ClassificationTooHigh},
		{"memory", task("t", func(t *Task) { t.MemoryMB = 4096 }), node("n"), NotEnoughMemory},
		{"gpu", task("t", func(t *Task) { t.NeedsGPU = true }), node("n"), NoGPU},
		{"label", task("t", func(t *Task) { t.Labels = map[string]string{"site": "helsinki"} }), node("n"), LabelMismatch},
		{"chosen node", task("t", func(t *Task) { t.NodeIDs = []string{"other"} }), node("n"), NotSelectedNode},
		{"model", task("t", func(t *Task) { t.Model = "large" }), node("n"), ModelNotAvailable},
		{"the model must have the capability", task("t", func(t *Task) { t.Model = "vectors" }), node("n"), ModelNotAvailable},
		{"no provider", task("t"), node("n", func(n *Node) { n.Providers = nil }), NoProvider},
		{"unhealthy provider", task("t"), node("n", func(n *Node) { n.Providers[0].Healthy = false }), NoProvider},
		{"external provider without permission", task("t"), node("n", func(n *Node) { n.Providers[0].External = true }), NoProvider},
		{"external provider with permission", task("t", func(t *Task) { t.AllowExternal = true }),
			node("n", func(n *Node) { n.Providers[0].External = true }), ""},
		{"external provider is not cleared for the data", task("t", func(t *Task) { t.AllowExternal = true }),
			node("n", func(n *Node) { n.Providers[0].External = true; n.Providers[0].MaxClassification = "public" }), NoProvider},
		{"no model needed", task("t", func(t *Task) { t.Capability = ""; t.Handler = "document.process@1" }),
			node("n", func(n *Node) { n.Providers = nil }), ""},
		{"refused a moment ago", task("t", func(t *Task) { t.RefusedBy = []string{"n"} }), node("n"), RecentlyRefused},
		{"a missing model is told before a full node", task("t", func(t *Task) { t.Model = "large" }),
			node("n", func(n *Node) { n.RunningTasks = 2 }), ModelNotAvailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Check(&c.task, &c.node); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func nodeOf(t *testing.T, p Plan, taskID string) string {
	t.Helper()
	for _, a := range p.Assignments {
		if a.TaskID == taskID {
			return a.NodeID
		}
	}
	return ""
}

func TestLoadIsBalanced(t *testing.T) {
	var tasks []Task
	for i := range 6 {
		tasks = append(tasks, task(fmt.Sprint(i)))
	}
	p := Schedule(now, tasks, []Node{node("a"), node("b"), node("c")})
	count := map[string]int{}
	for _, a := range p.Assignments {
		count[a.NodeID]++
	}
	if count["a"] != 2 || count["b"] != 2 || count["c"] != 2 {
		t.Fatalf("uneven: %v", count)
	}
}

func TestCapacityIsNeverExceeded(t *testing.T) {
	var tasks []Task
	for i := range 10 {
		tasks = append(tasks, task(fmt.Sprint(i), func(t *Task) { t.MemoryMB = 900 }))
	}
	// Two nodes with room for five tasks each, but memory for two.
	p := Schedule(now, tasks, []Node{
		node("a", func(n *Node) { n.MaxTasks = 5 }), node("b", func(n *Node) { n.MaxTasks = 5 }),
	})
	if len(p.Assignments) != 4 || len(p.Waiting) != 6 {
		t.Fatalf("assigned %d, waiting %d", len(p.Assignments), len(p.Waiting))
	}
	for id, r := range p.Waiting {
		if r[NotEnoughMemory] != 2 {
			t.Fatalf("task %s: %v", id, r)
		}
	}
}

func TestPriorityAndAge(t *testing.T) {
	one := []Node{node("a", func(n *Node) { n.MaxTasks = 1 })}
	low := func(age time.Duration) Task {
		return task("low", func(t *Task) { t.Priority = 1; t.QueuedAt = now.Add(-age) })
	}
	high := task("high", func(t *Task) { t.Priority = 8 })
	if p := Schedule(now, []Task{low(time.Minute), high}, one); nodeOf(t, p, "high") != "a" {
		t.Fatal("the urgent task must go first")
	}
	if p := Schedule(now, []Task{high, low(40 * time.Minute)}, one); nodeOf(t, p, "low") != "a" {
		t.Fatal("a task that has waited long must not starve")
	}
	older := task("older", func(t *Task) { t.QueuedAt = now.Add(-time.Second) })
	if p := Schedule(now, []Task{task("newer"), older}, one); nodeOf(t, p, "older") != "a" {
		t.Fatal("equal priority: first in, first out")
	}
}

func TestModelAwareRouting(t *testing.T) {
	big := node("big", func(n *Node) { n.Providers[0].Models = map[string][]string{"large": {"generate"}}; n.CPUPercent = 90 })
	p := Schedule(now, []Task{task("t", func(t *Task) { t.Model = "large" })}, []Node{node("small"), big})
	if nodeOf(t, p, "t") != "big" {
		t.Fatal("only one node has the model")
	}
}

func TestPrefersIdleNodeAndAvoidsNodeThatFailed(t *testing.T) {
	busy := node("a", func(n *Node) { n.CPUPercent = 95 })
	if p := Schedule(now, []Task{task("t")}, []Node{busy, node("b")}); nodeOf(t, p, "t") != "b" {
		t.Fatal("the idle node is better")
	}
	failed := task("t", func(t *Task) { t.AvoidNodes = []string{"b"} })
	if p := Schedule(now, []Task{failed}, []Node{busy, node("b")}); nodeOf(t, p, "t") != "a" {
		t.Fatal("a retry goes to another node")
	}
	if p := Schedule(now, []Task{failed}, []Node{node("b")}); nodeOf(t, p, "t") != "b" {
		t.Fatal("with no other node the same one is used again")
	}
}

func TestInputIsNotChanged(t *testing.T) {
	nodes := []Node{node("a")}
	Schedule(now, []Task{task("t")}, nodes)
	if nodes[0].RunningTasks != 0 || nodes[0].FreeMemoryMB != 2048 {
		t.Fatal("Schedule must not change its input")
	}
}

func TestNoNodes(t *testing.T) {
	p := Schedule(now, []Task{task("t")}, nil)
	if len(p.Assignments) != 0 || p.Waiting["t"] == nil {
		t.Fatalf("%+v", p)
	}
}

func BenchmarkSchedule500Tasks50Nodes(b *testing.B) {
	var tasks []Task
	for i := range 500 {
		tasks = append(tasks, task(fmt.Sprint(i)))
	}
	var nodes []Node
	for i := range 50 {
		nodes = append(nodes, node(fmt.Sprint(i), func(n *Node) { n.MaxTasks = 8 }))
	}
	for b.Loop() {
		Schedule(now, tasks, nodes)
	}
}
