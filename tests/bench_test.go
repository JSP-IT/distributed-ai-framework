package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The real dafctl measures real agents, each in a process of its own.
func TestTheBenchmarkMeasuresACluster(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dafctl := filepath.Join(dir, "dafctl")
	if out, err := exec.Command("go", "build", "-o", dafctl, "../client/cmd/dafctl").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := newCluster(t, nil)
	c.node("office-pc", "  maxConcurrentTasks: 2", 200*time.Millisecond)
	c.node("reception", "  maxConcurrentTasks: 2", 200*time.Millisecond)
	token := c.apiToken("bench", "operator", "public").token
	file := filepath.Join(dir, "result.json")
	cmd := exec.Command(dafctl, "bench", "--single", "office-pc", "--items", "8", "--rounds", "2", "--json", file)
	cmd.Env = append(os.Environ(), "DAF_URL="+c.url, "DAF_TOKEN="+token)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, c.why())
	}
	for _, want := range []string{"mock-text (MOCK)", "computer 1", "all 2", "MOCK: this is not a real model", "END TO END"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Versions  struct{ Controller string }
		Computers []struct {
			CPU      struct{ LogicalCores int }
			MemoryMB int
		}
		Models []struct {
			Mock bool
			Runs []struct {
				Rounds []struct {
					Seconds, OutputTokensPerSecond           float64
					Succeeded, Failed, Repeated, InputTokens int
					Wait                                     *struct{ Median float64 } `json:"waitSeconds"`
					ByComputer                               map[string]struct{ Tasks int }
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if r.Versions.Controller == "" || len(r.Computers) != 2 || r.Computers[0].CPU.LogicalCores < 1 || r.Computers[0].MemoryMB < 1 || len(r.Models) != 1 || !r.Models[0].Mock || len(r.Models[0].Runs) != 2 {
		t.Fatalf("%s", raw)
	}
	for i, run := range r.Models[0].Runs {
		for _, n := range run.Rounds {
			// Eight tasks of 0.2 seconds, two at a time on each computer.
			if least := 0.8 / float64(i+1); n.Seconds < least || n.OutputTokensPerSecond <= 0 || n.InputTokens <= 0 || n.Succeeded != 8 || n.Failed+n.Repeated != 0 || n.Wait == nil || len(n.ByComputer) != i+1 {
				t.Errorf("run %d: %+v", i, n)
			}
		}
	}
	if strings.Contains(string(raw), "office-pc") || strings.Contains(string(out), "reception") {
		t.Error("the results have the names of the computers")
	}
	if n := c.count(`select count(*) from jobs`); n != 2+4 {
		t.Errorf("%d jobs", n)
	}
}
