// daf-controller is the central controller: it keeps the job queue, the node registry and the management console.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/controller"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
)

const usage = `Usage:
  daf-controller                        start the controller; the settings are environment variables
  daf-controller create-admin <email>   add an administrator; the password is read from standard input
  daf-controller healthcheck [address]  exit code 0 when the controller is ready
  daf-controller version`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "daf-controller:", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[1:]
	switch {
	case len(args) == 0 || args[0] == "serve":
		app, err := controller.New(ctx, os.Getenv, log)
		if err != nil {
			return err
		}
		return app.Run(ctx)
	case args[0] == "create-admin" && len(args) == 2:
		fmt.Fprint(os.Stderr, "Password (at least 12 characters): ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return err
		}
		return controller.CreateAdmin(ctx, os.Getenv, log, args[1], strings.TrimRight(line, "\r\n"))
	case args[0] == "healthcheck":
		address := "http://127.0.0.1:8520"
		if len(args) > 1 {
			address = args[1]
		}
		c := http.Client{Timeout: 3 * time.Second}
		res, err := c.Get(address + "/readyz")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("not ready: %s", res.Status)
		}
		return nil
	case args[0] == "version" || args[0] == "--version":
		fmt.Println(version.Version)
		return nil
	}
	fmt.Fprintln(os.Stderr, usage)
	os.Exit(2)
	return nil
}
