// Package modelsharding is an experimental interface for running one model on several computers (mode C).
//
// Nothing in the controller, the agent or the console uses it, and there is no implementation of Runtime. It exists so
// that a runtime which can really divide a model has a place to connect to, and so that anybody can calculate in advance
// whether their computers and network could do it at all. Several computers do not become one large graphics processor:
// every token still visits every part of the model in turn, over the network.
//
// It may change or disappear in any version. See docs/mode-c.md for what must be measured before it can be enabled.
package modelsharding

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Runtime is what a connector to a runtime that divides models would have to do.
type Runtime interface {
	// Name and version of the runtime, such as "example-rpc 1.2".
	Name() string
	// Check asks every member whether it can take its part. It must not load anything.
	Check(ctx context.Context, plan Plan) error
	// Start loads the parts. All members run or none: a failure must release what was already loaded.
	Start(ctx context.Context, plan Plan) (Session, error)
}

// Session is a loaded model. The loss of any member ends it; there is no recovery in the middle of an answer.
type Session interface {
	Generate(ctx context.Context, prompt string, maxTokens int) (string, Measured, error)
	Close(ctx context.Context) error
}

// Measured is what a session must report, so that estimates can be compared with reality.
type Measured struct {
	FirstToken   time.Duration
	Tokens       int
	Generation   time.Duration // after the first token
	NetworkBytes int64
}

// Model describes a transformer model that is divided by layers. The numbers are in the model's own documentation.
type Model struct {
	Name      string
	WeightsMB float64 // the size of the file in the chosen quantization
	Layers    int
	// HiddenSize is the width of the activations that move between the parts.
	HiddenSize int
	// ActivationBytes is the size of one number in them: 2 for half precision, 4 for full.
	ActivationBytes int
	// CacheBytesPerTokenPerLayer is the attention cache: 2 * key-value heads * head size * bytes per number.
	CacheBytesPerTokenPerLayer int
	ContextTokens              int
}

// Member is one computer. Link is its connection to the next member.
type Member struct {
	Name string
	// UsableMB is the memory that the owner lets the model use, on one device. Do not add up a computer's main memory
	// and graphics memory.
	UsableMB float64
	// ReserveMB is for the runtime itself: buffers, drivers and the program.
	ReserveMB     float64
	BandwidthMbit float64
	RoundTrip     time.Duration
}

// Part is the piece of the model that one member holds.
type Part struct {
	Member     Member
	FirstLayer int
	Layers     int
	MemoryMB   float64
}

// Plan divides a model between members, in order.
type Plan struct {
	Model Model
	Parts []Part
}

// Estimate is a calculation, not a measurement.
type Estimate struct {
	Plan Plan
	// NetworkPerToken is the least time that one new token spends in the network. The calculation in the members comes
	// on top of it.
	NetworkPerToken time.Duration
	// TokensPerSecondLimit is the most that one answer can reach because of the network, even with infinitely fast
	// members. Zero when a single member holds everything and the network does not matter.
	TokensPerSecondLimit float64
	// PromptBytes moves over each connection when a prompt fills the whole context.
	PromptBytes int64
	Warnings    []string
}

// ErrDoesNotFit means that the members do not have enough memory.
var ErrDoesNotFit = errors.New("the model does not fit in the members")

// Calculate gives the members whole layers in the given order, to as few members as possible, and estimates what the
// network costs.
func Calculate(m Model, members []Member) (*Estimate, error) {
	if m.WeightsMB <= 0 || m.Layers < 1 || m.HiddenSize < 1 || m.ActivationBytes < 1 || m.CacheBytesPerTokenPerLayer < 0 || m.ContextTokens < 1 {
		return nil, errors.New("the description of the model is not complete")
	}
	if len(members) == 0 {
		return nil, errors.New("no members")
	}
	layerMB := m.WeightsMB/float64(m.Layers) + float64(m.CacheBytesPerTokenPerLayer)*float64(m.ContextTokens)/(1<<20)
	e := &Estimate{Plan: Plan{Model: m}}

	capacity := make([]int, len(members))
	total := 0
	for i, w := range members {
		capacity[i] = max(0, int((w.UsableMB-w.ReserveMB)/layerMB))
		total += capacity[i]
	}
	if total < m.Layers {
		return nil, fmt.Errorf("%w: room for %d of %d layers, %.0f MB each", ErrDoesNotFit, total, m.Layers, layerMB)
	}
	// The fewest members: every extra one adds a step over the network and another computer that can fail.
	left, first := m.Layers, 0
	for i, w := range members {
		n := min(capacity[i], left)
		if n == 0 {
			continue
		}
		e.Plan.Parts = append(e.Plan.Parts, Part{Member: w, FirstLayer: first, Layers: n, MemoryMB: float64(n)*layerMB + w.ReserveMB})
		first += n
		if left -= n; left == 0 {
			break
		}
	}
	if len(e.Plan.Parts) == 1 {
		e.Warnings = append(e.Warnings, "one member can hold the whole model: run it there without dividing it")
		return e, nil
	}

	perToken := float64(m.HiddenSize * m.ActivationBytes)
	var network time.Duration
	// The last part sends the chosen token back to the first one, so there are as many steps as parts.
	for i, p := range e.Plan.Parts {
		w := p.Member
		if w.BandwidthMbit <= 0 || w.RoundTrip <= 0 {
			return nil, fmt.Errorf("%s: the bandwidth and the round trip of its connection are needed", w.Name)
		}
		network += w.RoundTrip / 2
		if i < len(e.Plan.Parts)-1 {
			network += time.Duration(perToken * 8 / (w.BandwidthMbit * 1e6) * float64(time.Second))
		}
	}
	e.NetworkPerToken = network
	e.TokensPerSecondLimit = float64(time.Second) / float64(network)
	e.PromptBytes = int64(perToken) * int64(m.ContextTokens)
	if e.TokensPerSecondLimit < 5 {
		e.Warnings = append(e.Warnings, "the network alone keeps one answer under 5 tokens per second")
	}
	e.Warnings = append(e.Warnings, "if any member stops, the whole session ends")
	return e, nil
}
