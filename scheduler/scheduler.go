// Package scheduler decides which node gets which task. It is a pure function of its input: it reads no clock, database
// or network, so every rule can be tested alone and every decision can be explained.
//
// The scheduler only proposes. A node checks the task again against its owner's limits and can refuse it.
package scheduler

import (
	"cmp"
	"slices"
	"time"
)

// Reason says why a node cannot take a task.
type Reason string

const (
	NodeOffline           Reason = "node_offline"
	NodeNotAccepting      Reason = "node_not_accepting"
	NodeFull              Reason = "node_full"
	NodeUnhealthy         Reason = "node_unhealthy"
	NoHandler             Reason = "no_handler"
	CategoryNotAllowed    Reason = "category_not_allowed"
	ClassificationTooHigh Reason = "classification_too_high"
	NotEnoughMemory       Reason = "not_enough_memory"
	NoGPU                 Reason = "no_gpu"
	LabelMismatch         Reason = "label_mismatch"
	NotSelectedNode       Reason = "not_selected_node"
	NoProvider            Reason = "no_provider"
	ModelNotAvailable     Reason = "model_not_available"
	RecentlyRefused       Reason = "recently_refused"
)

// Classification levels, from the least to the most sensitive.
var classifications = map[string]int{"public": 0, "internal": 1, "confidential": 2, "restricted": 3}

// Classifications lists the levels in order.
func Classifications() []string { return []string{"public", "internal", "confidential", "restricted"} }

// ValidClassification tells whether the level exists.
func ValidClassification(c string) bool { _, ok := classifications[c]; return ok }

// Permits tells whether something cleared up to max may handle data of the given level. Unknown levels are refused.
func Permits(max, level string) bool {
	m, ok1 := classifications[max]
	l, ok2 := classifications[level]
	return ok1 && ok2 && l <= m
}

// Provider is an AI runtime on a node.
type Provider struct {
	External          bool
	Healthy           bool
	MaxClassification string
	// Models maps a model's name to what it can do: generate, embed.
	Models map[string][]string
}

// Node is what the scheduler knows about a node at this moment.
type Node struct {
	ID                string
	Online            bool
	Accepting         bool
	Critical          bool
	Labels            map[string]string
	Handlers          map[string]bool // "name@version"
	AllowedCategories []string        // empty: every category
	MaxClassification string
	HasGPU            bool // a GPU exists and may be used
	MaxTasks          int
	RunningTasks      int
	FreeMemoryMB      int // what is left for new tasks
	CPUPercent        float64
	LatencyMS         float64
	RecentFailures    int
	Providers         []Provider
}

// Task is a task that waits for a node.
type Task struct {
	ID             string
	JobID          string
	Priority       int // 0-9, 9 first
	QueuedAt       time.Time
	Handler        string // "name@version"
	Category       string
	Capability     string // generate, embed or empty
	Model          string // empty: any model with the capability
	Classification string
	AllowExternal  bool
	MemoryMB       int
	NeedsGPU       bool
	Labels         map[string]string
	NodeIDs        []string // empty: any node
	// AvoidNodes have failed or refused this task lately. A failed node is used again only when no other fits.
	AvoidNodes []string
	// RefusedBy nodes have just refused this task and are not asked again yet.
	RefusedBy []string
}

// Assignment gives a task to a node.
type Assignment struct {
	TaskID string
	NodeID string
	Score  float64
}

// Plan is the result of one round.
type Plan struct {
	Assignments []Assignment
	// Waiting tells for each task without a node how many nodes failed on which reason.
	Waiting map[string]map[Reason]int
}

// agingStep raises a waiting task by one priority level per step, so that a stream of urgent work cannot starve it.
const agingStep = 5 * time.Minute

func effectivePriority(t *Task, now time.Time) float64 {
	return float64(t.Priority) + float64(max(0, now.Sub(t.QueuedAt)))/float64(agingStep)
}

// Schedule matches tasks to nodes: the most urgent task first, each to the best node that can take it.
func Schedule(now time.Time, tasks []Task, nodes []Node) Plan {
	plan := Plan{Waiting: map[string]map[Reason]int{}}
	order := make([]*Task, len(tasks))
	for i := range tasks {
		order[i] = &tasks[i]
	}
	slices.SortStableFunc(order, func(a, b *Task) int {
		return cmp.Or(
			cmp.Compare(effectivePriority(b, now), effectivePriority(a, now)),
			a.QueuedAt.Compare(b.QueuedAt),
			cmp.Compare(a.ID, b.ID),
		)
	})
	free := slices.Clone(nodes)
	for _, t := range order {
		best := -1
		var bestScore float64
		var reasons map[Reason]int
		for i := range free {
			if r := Check(t, &free[i]); r != "" {
				if reasons == nil {
					reasons = map[Reason]int{}
				}
				reasons[r]++
				continue
			}
			s := score(t, &free[i])
			if best < 0 || s > bestScore || (s == bestScore && free[i].ID < free[best].ID) {
				best, bestScore = i, s
			}
		}
		if best < 0 {
			if reasons == nil {
				reasons = map[Reason]int{}
			}
			plan.Waiting[t.ID] = reasons
			continue
		}
		free[best].RunningTasks++
		free[best].FreeMemoryMB -= t.MemoryMB
		plan.Assignments = append(plan.Assignments, Assignment{TaskID: t.ID, NodeID: free[best].ID, Score: bestScore})
	}
	return plan
}

// Check returns the first reason why the node cannot take the task, or "". Lasting reasons come before passing ones,
// so that "no node has this model" is not hidden behind "the node is busy".
func Check(t *Task, n *Node) Reason {
	switch {
	case !n.Online:
		return NodeOffline
	case len(t.NodeIDs) > 0 && !slices.Contains(t.NodeIDs, n.ID):
		return NotSelectedNode
	case !hasLabels(n.Labels, t.Labels):
		return LabelMismatch
	case !Permits(n.MaxClassification, t.Classification):
		return ClassificationTooHigh
	case len(n.AllowedCategories) > 0 && !slices.Contains(n.AllowedCategories, t.Category):
		return CategoryNotAllowed
	case !n.Handlers[t.Handler]:
		return NoHandler
	case t.NeedsGPU && !n.HasGPU:
		return NoGPU
	}
	if t.Capability != "" {
		if r := checkProviders(t, n); r != "" {
			return r
		}
	}
	switch {
	case n.Critical:
		return NodeUnhealthy
	case !n.Accepting:
		return NodeNotAccepting
	case slices.Contains(t.RefusedBy, n.ID):
		return RecentlyRefused
	case n.RunningTasks >= n.MaxTasks:
		return NodeFull
	case t.MemoryMB > n.FreeMemoryMB:
		return NotEnoughMemory
	}
	return ""
}

func checkProviders(t *Task, n *Node) Reason {
	usable := false
	for i := range n.Providers {
		p := &n.Providers[i]
		if !p.Healthy || (p.External && !t.AllowExternal) || !Permits(p.MaxClassification, t.Classification) {
			continue
		}
		for name, caps := range p.Models {
			if !slices.Contains(caps, t.Capability) {
				continue
			}
			usable = true
			if t.Model == "" || t.Model == name {
				return ""
			}
		}
	}
	if usable {
		return ModelNotAvailable
	}
	return NoProvider
}

func hasLabels(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// score prefers nodes with free slots, idle processors, spare memory and a short way to the controller. A node that has
// failed this task before comes after every other node.
func score(t *Task, n *Node) float64 {
	s := 50 * float64(n.MaxTasks-n.RunningTasks) / float64(max(1, n.MaxTasks))
	s += 30 * (1 - min(100, max(0, n.CPUPercent))/100)
	s += 15 * min(1, float64(n.FreeMemoryMB-t.MemoryMB)/4096)
	s -= min(10, n.LatencyMS/50)
	s -= 5 * float64(min(4, n.RecentFailures))
	if !t.NeedsGPU && t.Capability == "" && n.HasGPU {
		s -= 10 // keep GPU nodes for work that needs a model
	}
	if slices.Contains(t.AvoidNodes, n.ID) {
		s -= 1000
	}
	return s
}
