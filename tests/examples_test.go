package tests

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The files that the documentation tells people to try.
func TestTheExampleJobsWork(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	for _, name := range []string{"one", "two"} {
		n := c.node(name, "  maxClassification: confidential\n  maxConcurrentTasks: 4", 0)
		// One of the examples has confidential data: that needs the owner's permission above and the administrator's here.
		c.admin.do("PATCH", "/api/v1/nodes/"+n.id, m{"policy": m{"maxClassification": "confidential"}}, 204, nil)
	}
	files, _ := filepath.Glob("../examples/jobs/*.json")
	files = append(files, "../deployment/demo/batch.json", "../deployment/demo/pipeline.json")
	if len(files) < 6 {
		t.Fatal(files)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var body m
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(f, err)
		}
		if j := c.admin.finished(c.admin.submit(body), time.Minute); j.Status != "succeeded" {
			t.Errorf("%s: %+v", f, j)
		}
	}
}

// A model behind the example adapter is used like any other.
func TestThePythonAdapterServesANode(t *testing.T) {
	t.Parallel()
	python, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("no python3")
	}
	cmd := exec.Command(python, "../examples/python-adapter/adapter.py", "--port", "0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	c := newCluster(t, nil)
	n := c.prepare("python", "", "providers:\n  - id: python\n    type: openai\n    url: "+strings.TrimSpace(line)+
		"\n    models:\n      - {name: hashing-embeddings, capabilities: [embed]}\n")
	n.start(c.token("python"))
	c.approve("python")
	n.online()
	id := c.admin.submit(m{"name": "words", "workload": "embedding.generate", "requirements": m{"model": "hashing-embeddings"},
		"items": []m{{"input": m{"texts": []string{"the lamp is on the desk", "the desk has a lamp", "sähköpyörä"}}}}})
	if j := c.admin.finished(id, 30*time.Second); j.Status != "succeeded" || j.Summary.Mock {
		t.Fatalf("%+v", j)
	}
	v := c.admin.results(id, "")[0].Result["vectors"].([]any)
	dot := func(a, b int) (sum float64) {
		x, y := v[a].([]any), v[b].([]any)
		for i := range x {
			sum += x[i].(float64) * y[i].(float64)
		}
		return
	}
	if len(v) != 3 || dot(0, 1) < 0.5 || dot(0, 2) > 0.4 {
		t.Fatalf("texts with the same words must be near each other: %f %f", dot(0, 1), dot(0, 2))
	}
}
