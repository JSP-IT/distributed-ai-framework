//go:build windows

package main

import (
	"context"

	"golang.org/x/sys/windows/svc"
)

type windowsService struct {
	run func(context.Context) error
	err error
}

func (s *windowsService) Execute(_ []string, requests <-chan svc.ChangeRequest, state chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	state <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case s.err = <-done:
			if s.err != nil {
				return false, 1
			}
			return false, 0
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				state <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				state <- svc.Status{State: svc.StopPending}
				cancel()
			}
		}
	}
}

// service runs as a Windows service when Windows started the program as one.
func service(ctx context.Context, run func(context.Context) error) error {
	if is, err := svc.IsWindowsService(); err != nil || !is {
		return run(ctx)
	}
	s := &windowsService{run: run}
	if err := svc.Run("daf-agent", s); err != nil {
		return err
	}
	return s.err
}
