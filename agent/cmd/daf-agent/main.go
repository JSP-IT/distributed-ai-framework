// daf-agent lets this computer do approved AI work for a controller, within the limits of its owner.
package main

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/agent"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
)

const usage = `Usage: daf-agent [--config file] <command>

  init                 write an example configuration, with the consent still open
  check                show what this computer would report and which limits are in force
  enroll [--token-file file]
                       ask for membership; the token is read from the file, DAF_ENROLL_TOKEN or standard input
  run                  take part; this is what the service runs. A new node asks for membership with DAF_ENROLL_TOKEN,
                       or waits for the file that DAF_ENROLL_TOKEN_FILE names
  status               show what the agent does now
  pause                finish the running tasks and take no new ones
  stop-tasks           stop all tasks at once and take no new ones
  resume               take tasks again
  leave                remove this computer's membership and key
  version`

//go:embed agent.example.yaml
var example []byte

func main() {
	if agent.IsTaskProcess(os.Args) {
		os.Exit(agent.TaskProcess(os.Args, os.Stdin, os.Stdout))
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "daf-agent:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("daf-agent", flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	path := flags.String("config", defaultConfig(), "configuration file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	command := flags.Arg(0)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "init":
		if err := os.MkdirAll(filepath.Dir(*path), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(example)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
		fmt.Println("Wrote", *path)
		fmt.Println("Read it through, set the controller's address and the limits, and accept the consent.")
		return nil
	case "check":
		a, err := agent.New(*path, log)
		if err != nil {
			return err
		}
		out, err := a.Describe(ctx)
		if err == nil {
			fmt.Println(out)
		}
		return err
	case "enroll":
		sub := flag.NewFlagSet("enroll", flag.ContinueOnError)
		file := sub.String("token-file", "", "file that has the token")
		if err := sub.Parse(flags.Args()[1:]); err != nil {
			return err
		}
		token, err := readToken(*file)
		if err != nil {
			return err
		}
		a, err := agent.New(*path, log)
		if err != nil {
			return err
		}
		if err := a.EnrollOnly(ctx, token); err != nil {
			return err
		}
		fmt.Println("This computer is a member now. Start the service, or run: daf-agent run")
		return nil
	case "run":
		a, err := agent.New(*path, log)
		if err != nil {
			return err
		}
		return service(ctx, func(ctx context.Context) error {
			return a.Run(ctx, os.Getenv("DAF_ENROLL_TOKEN"), os.Getenv("DAF_ENROLL_TOKEN_FILE"))
		})
	case "status", "pause", "resume", "stop-tasks", "leave":
		o, err := agent.OpenOwner(*path)
		if err != nil {
			return err
		}
		return owner(o, command)
	case "version":
		fmt.Println(version.Version)
		return nil
	}
	fmt.Fprintln(os.Stderr, usage)
	os.Exit(2)
	return nil
}

func defaultConfig() string {
	if p := os.Getenv("DAF_AGENT_CONFIG"); p != "" {
		return p
	}
	return agent.DefaultConfig()
}

func readToken(file string) (string, error) {
	if file != "" {
		raw, err := os.ReadFile(file)
		return strings.TrimSpace(string(raw)), err
	}
	if t := os.Getenv("DAF_ENROLL_TOKEN"); t != "" {
		return t, nil
	}
	fmt.Fprint(os.Stderr, "Enrollment token: ")
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
	if errors.Is(err, io.EOF) && line != "" {
		err = nil
	}
	return strings.TrimSpace(line), err
}

func owner(o *agent.Owner, command string) error {
	switch command {
	case "status":
		s, err := o.Status()
		if err != nil {
			return errors.New("the agent has not run yet")
		}
		if age := time.Since(s.At); age > time.Minute {
			fmt.Printf("The agent does not seem to be running (last seen %s ago).\n", age.Round(time.Second))
		}
		fmt.Printf("Node:        %s (%s)\nController:  %s, %s\n", s.Name, s.NodeID, s.Controller, s.Connection)
		if !s.Certificate.IsZero() && time.Now().After(s.Certificate) {
			fmt.Printf("Certificate: expired %s. %s.\n", s.Certificate.Local().Format("2006-01-02 15:04"), agent.Rejoin)
		}
		if s.Accepting {
			fmt.Println("New tasks:   yes")
		} else {
			fmt.Println("New tasks:   no:", strings.Join(s.Reasons, ", "))
		}
		fmt.Printf("Processor:   %.0f %%\nMemory:      %d MB available\nNetwork:     %.1f MB today\nIsolation:   %s\n", s.CPUPercent, s.MemoryMB, s.NetworkMB, s.Isolation)
		fmt.Printf("Tasks:       %d\n", len(s.Tasks))
		for _, t := range s.Tasks {
			fmt.Printf("  %s, %s data, for %s\n", t.Workload, t.Classification, time.Since(t.Since).Round(time.Second))
		}
		return nil
	case "leave":
		if err := o.Leave(); err != nil {
			return err
		}
		fmt.Println("The membership and the key have been removed. Stop the service, and ask an administrator to revoke the node.")
		return nil
	}
	if err := o.Switch(command); err != nil {
		return err
	}
	fmt.Println(map[string]string{"pause": "Paused: the running tasks finish, new ones are not taken.", "resume": "The agent takes tasks again.",
		"stop-tasks": "All tasks stop now. Run daf-agent resume to take tasks again."}[command])
	return nil
}
