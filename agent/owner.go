package agent

import (
	"fmt"
	"io"
	"os"

	"github.com/JSP-IT/distributed-ai-framework/agent/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/local"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/runner"
)

// IsTaskProcess tells whether this process was started to run one task.
func IsTaskProcess(args []string) bool { return runner.IsChild(args) }

// TaskProcess runs the task and gives the exit code.
func TaskProcess(args []string, in io.Reader, out io.Writer) int {
	return runner.Child(args[1:], in, out)
}

// DefaultConfig is where the configuration is on this operating system.
func DefaultConfig() string { return config.DefaultPath() }

// Owner has the commands of the device's owner. They work through files in the agent's data folder, so the agent needs
// no open port for them and they work without a controller.
type Owner struct{ dir local.Dir }

// OpenOwner finds the data folder in the configuration.
func OpenOwner(path string) (*Owner, error) {
	c, err := config.Load(path, os.Getenv)
	if err != nil {
		return nil, err
	}
	return &Owner{local.Dir(c.DataDir)}, nil
}

// Status is what the agent wrote last.
func (o *Owner) Status() (*local.Status, error) { return o.dir.LoadStatus() }

// Switch changes the owner's switches; the running agent notices it within a second.
func (o *Owner) Switch(command string) error {
	if err := o.dir.Prepare(); err != nil {
		return err
	}
	switch command {
	case "pause":
		return o.dir.SaveControl(local.Control{Paused: true})
	case "stop-tasks":
		return o.dir.SaveControl(local.Control{Stopped: true})
	case "resume":
		return o.dir.SaveControl(local.Control{})
	}
	return fmt.Errorf("unknown command %q", command)
}

// Leave removes the membership and stops the work.
func (o *Owner) Leave() error {
	if err := o.Switch("stop-tasks"); err != nil {
		return err
	}
	return o.dir.Forget()
}
