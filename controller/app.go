// Package controller puts the parts of the central controller together. Tests start it in the same way as the program.
package controller

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"google.golang.org/grpc"

	"github.com/JSP-IT/distributed-ai-framework/controller/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/core"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/rest"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/rpc"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/store"
	"github.com/JSP-IT/distributed-ai-framework/dashboard"
)

// App is a controller that has its addresses.
type App struct {
	cfg     *config.Config
	log     *slog.Logger
	engine  *core.Engine
	rest    *rest.Server
	http    *http.Server
	grpc    *grpc.Server
	httpLis net.Listener
	grpcLis net.Listener
}

// New opens the database and the listening addresses. The settings come from get, normally os.Getenv.
func New(ctx context.Context, get func(string) string, log *slog.Logger) (*App, error) {
	cfg, err := config.Load(get)
	if err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	a := &App{cfg: cfg, log: log}
	fail := func(err error) (*App, error) {
		if a.httpLis != nil {
			_ = a.httpLis.Close()
		}
		db.Close()
		return nil, err
	}
	if a.engine, err = core.New(ctx, db, cfg, log); err != nil {
		return fail(err)
	}
	if a.grpc, err = rpc.New(a.engine, cfg.GRPCNames, cfg.Heartbeat, log); err != nil {
		return fail(err)
	}
	var handler http.Handler
	a.rest, handler = rest.New(a.engine, dashboard.Files(), cfg.PublicURL, log)
	a.http = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
	if a.httpLis, err = net.Listen("tcp", cfg.HTTPAddr); err != nil {
		return fail(err)
	}
	if a.grpcLis, err = net.Listen("tcp", cfg.GRPCAddr); err != nil {
		return fail(err)
	}
	return a, nil
}

// HTTPAddr is the address of the console and the API.
func (a *App) HTTPAddr() string { return a.httpLis.Addr().String() }

// GRPCAddr is the address that agents use.
func (a *App) GRPCAddr() string { return a.grpcLis.Addr().String() }

// Run serves until the context ends or something fails.
func (a *App) Run(ctx context.Context) error {
	defer a.engine.DB().Close()
	asked := ctx // ends when somebody stops the program, which is not an error
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a.http.BaseContext = func(net.Listener) context.Context { return ctx } // ends the event streams at shutdown
	go func() {
		var err error
		if a.cfg.TLSCert != "" {
			err = a.http.ServeTLS(a.httpLis, a.cfg.TLSCert, a.cfg.TLSKey)
		} else {
			err = a.http.Serve(a.httpLis)
		}
		if !errors.Is(err, http.ErrServerClosed) {
			cancel(err)
		}
	}()
	go func() {
		if err := a.grpc.Serve(a.grpcLis); err != nil {
			cancel(err)
		}
	}()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := a.engine.Run(ctx); err != nil {
			cancel(err)
		}
	}()
	a.log.Info("the controller is ready", "console", a.cfg.PublicURL, "http", a.HTTPAddr(), "grpc", a.GRPCAddr())
	<-ctx.Done()
	stop, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	_ = a.http.Shutdown(stop)
	a.grpc.Stop() // the nodes keep their tasks and connect again
	<-stopped
	if asked.Err() != nil {
		return nil
	}
	return context.Cause(ctx)
}

// CreateAdmin adds an administrator from the command line.
func CreateAdmin(ctx context.Context, get func(string) string, log *slog.Logger, email, password string) error {
	cfg, err := config.Load(get)
	if err != nil {
		return err
	}
	cfg.AdminEmail = ""
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	e, err := core.New(ctx, db, cfg, log)
	if err != nil {
		return err
	}
	_, err = e.CreateUser(ctx, core.System, core.NewUser{Email: email, DisplayName: "Administrator", Role: "admin", Password: password})
	return err
}
