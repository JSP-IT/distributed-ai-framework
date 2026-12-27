package agent

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JSP-IT/distributed-ai-framework/agent/internal/limits"
)

// The owner makes a mistake while the agent runs: the old limits stay, and nothing of the file or the environment is in
// the log.
func TestAMistakeInTheChangedFileStaysOutOfTheLog(t *testing.T) {
	const key = "hidden-hidden-hidden"
	t.Setenv("DAF_NODE_NAME", "/"+key)
	path := filepath.Join(t.TempDir(), "agent.yaml")
	for _, text := range []string{
		"controller: a:1\n",
		"controller: a:1\nlimits: {maxCpuPercent: " + key + "}\n",
		"controller: a:1\nproviders: [{id: a, type: " + key + ", url: \"http://127.0.0.1:1\"}]\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		two := 2
		a := &Agent{path: path, log: slog.New(slog.NewTextHandler(&log, nil)), owner: limits.Limits{MaxConcurrentTasks: &two}}
		a.reload()
		if a.owner.MaxConcurrentTasks != &two {
			t.Fatal("the old limits must stay")
		}
		if !strings.Contains(log.String(), "mistake") || strings.Contains(log.String(), "hidden") {
			t.Fatal(log.String())
		}
	}
}
