package modelsharding

import (
	"errors"
	"math"
	"testing"
	"time"
)

// Round numbers, not a real model: each layer takes 100 MB of weights and 100 MB of cache.
var model = Model{Name: "example", WeightsMB: 4000, Layers: 40, HiddenSize: 5000, ActivationBytes: 2, CacheBytesPerTokenPerLayer: 25600, ContextTokens: 4096}

func member(name string, usable float64) Member {
	return Member{Name: name, UsableMB: usable, ReserveMB: 500, BandwidthMbit: 1000, RoundTrip: time.Millisecond}
}

func TestLayersAreDividedWithoutGoingOverTheMemory(t *testing.T) {
	e, err := Calculate(model, []Member{member("a", 4600), member("b", 300), member("c", 9000)})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Plan.Parts) != 2 || e.Plan.Parts[0].Layers != 20 || e.Plan.Parts[1].Member.Name != "c" || e.Plan.Parts[1].FirstLayer != 20 || e.Plan.Parts[1].Layers != 20 {
		t.Fatalf("%+v", e.Plan.Parts)
	}
	for _, p := range e.Plan.Parts {
		if p.MemoryMB > p.Member.UsableMB {
			t.Fatalf("%s needs %.0f MB and has %.0f", p.Member.Name, p.MemoryMB, p.Member.UsableMB)
		}
	}
	// Two half round trips and 80 000 bits at 1 Gbit/s: 1.08 ms.
	if want := 1080 * time.Microsecond; e.NetworkPerToken != want {
		t.Fatalf("%s, not %s", e.NetworkPerToken, want)
	}
	if math.Abs(e.TokensPerSecondLimit-925.9) > 0.1 || e.PromptBytes != 40_960_000 {
		t.Fatalf("%+v", e)
	}
}

func TestTooLittleMemoryIsRefused(t *testing.T) {
	// Together the members have 8800 MB and the model needs 8000, but the reserves and whole layers do not fit.
	if _, err := Calculate(model, []Member{member("a", 4400), member("b", 4400)}); !errors.Is(err, ErrDoesNotFit) {
		t.Fatal(err)
	}
}

func TestOneMemberIsPreferred(t *testing.T) {
	e, err := Calculate(model, []Member{member("a", 9000), member("b", 9000)})
	if err != nil || len(e.Plan.Parts) != 1 || e.NetworkPerToken != 0 || len(e.Warnings) != 1 {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestASlowNetworkIsPointedOut(t *testing.T) {
	a, b := member("a", 4600), member("b", 9000)
	a.RoundTrip, b.RoundTrip = 300*time.Millisecond, 300*time.Millisecond
	e, err := Calculate(model, []Member{a, b})
	if err != nil || e.TokensPerSecondLimit > 5 || len(e.Warnings) != 2 {
		t.Fatalf("%+v %v", e, err)
	}
	b.BandwidthMbit = 0
	if _, err := Calculate(model, []Member{a, b}); err == nil {
		t.Fatal("a missing measurement was accepted")
	}
}
