// Package agent is the program that lets a computer take part. It opens every connection itself, takes only signed
// definitions of work whose handler is compiled into it, and follows its owner's limits before the controller's wishes.
package agent

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/limits"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/local"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/runner"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/sysinfo"
	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
	"github.com/JSP-IT/distributed-ai-framework/workloads/handlers"
)

const maxMessage = 16 << 20

type provider struct {
	cfg adapters.Config
	p   adapters.Provider

	healthy bool
	status  adapters.Status
	err     string
}

type task struct {
	a        *nodev1.Assignment
	def      *workloads.Definition
	cancel   context.CancelCauseFunc
	since    time.Time
	finished bool // the result is on its way
	peak     runner.Peak
}

// Agent is one node.
type Agent struct {
	// RenewAfter is how long a session uses its certificate before it asks for a new one; 0 is two thirds of its life.
	RenewAfter time.Duration

	path string
	cfg  *config.Config
	log  *slog.Logger
	dir  local.Dir
	run  *runner.Runner

	static  *nodev1.Capabilities
	sampler *sysinfo.Sampler
	sent    atomic.Int64 // bytes today, both directions
	latency atomic.Int64 // microseconds

	mu        sync.Mutex
	providers []*provider
	policy    *nodev1.NodePolicy
	owner     limits.Limits // read again when the file changes
	control   local.Control
	sample    sysinfo.Sample
	day       string
	tasks     map[string]*task
	key       ed25519.PublicKey
	capsSent  *nodev1.Capabilities
	client    atomic.Pointer[link] // nil without a connection

	wake chan struct{} // something changed that the controller should hear at once
	wg   sync.WaitGroup
}

// New reads the configuration and looks at the machine.
func New(path string, log *slog.Logger) (*Agent, error) {
	cfg, err := config.Load(path, os.Getenv)
	if err != nil {
		return nil, err
	}
	a := &Agent{path: path, cfg: cfg, log: log, dir: local.Dir(cfg.DataDir), policy: &nodev1.NodePolicy{}, owner: cfg.Limits, tasks: map[string]*task{}, wake: make(chan struct{}, 1)}
	if err := a.dir.Prepare(); err != nil {
		return nil, err
	}
	if a.run, err = runner.New(); err != nil {
		return nil, err
	}
	for _, c := range cfg.Providers {
		p, err := adapters.New(c, func(n int) { a.sent.Add(int64(n)) })
		if err != nil {
			return nil, err
		}
		a.providers = append(a.providers, &provider{cfg: c, p: p})
	}
	a.static = sysinfo.Static(cfg.DataDir)
	a.sampler = &sysinfo.Sampler{DataDir: cfg.DataDir, BatteryFile: cfg.BatteryFile, HasNvidia: sysinfo.HasNvidia(a.static)}
	a.sample = a.sampler.Take()
	if t := a.dir.LoadTraffic(); t.Day == time.Now().Format(time.DateOnly) {
		a.sent.Store(t.Bytes)
	}
	a.day = time.Now().Format(time.DateOnly)
	a.control = a.dir.LoadControl()
	return a, nil
}

func (a *Agent) light() bool { return a.cfg.Mode != "standard" }

// Run takes part until the context ends. A node that is not a member yet first asks for membership, with the token or, when
// tokenFile is not empty, with the one in that file. It waits for the file.
func (a *Agent) Run(ctx context.Context, token, tokenFile string) error {
	if err := a.cfg.CheckConsent(); err != nil {
		return err
	}
	a.probe(ctx)
	id, err := a.dir.LoadIdentity()
	if err != nil {
		return err
	}
	if id == nil {
		waiting, err := a.dir.LoadEnrollment()
		if err != nil {
			return err
		}
		if waiting == nil {
			if tokenFile != "" {
				if token, err = a.waitForToken(ctx, tokenFile); err != nil {
					return err
				}
			}
			if token == "" {
				return errors.New("this node is not enrolled: get a token from an administrator and run daf-agent enroll")
			}
			if waiting, err = a.enroll(ctx, token); err != nil {
				return err
			}
		}
		if id, err = a.waitForApproval(ctx, waiting); err != nil {
			return err
		}
	}
	a.key = id.WorkloadPublicKey
	a.log.Info("agent started", "version", version.Version, "node", a.cfg.Name, "isolation", a.run.Isolation(), "mode", a.cfg.Mode)

	watch, stop := context.WithCancel(ctx)
	defer stop()
	var helpers sync.WaitGroup
	helpers.Go(func() { a.watch(watch) })
	helpers.Go(func() { a.probeLoop(watch) })
	defer helpers.Wait()
	defer stop()

	for wait := time.Second; ; {
		began := time.Now()
		next, err := a.connect(ctx, id)
		if ctx.Err() != nil {
			a.stopTasks(errShutdown)
			a.wg.Wait()
			a.writeStatus("stopped", id)
			return nil
		}
		if next != nil { // a renewed certificate
			id, wait = next, time.Second
			continue
		}
		switch ended := id.Expires(); {
		case !ended.IsZero() && time.Now().After(ended):
			// The computer was off, or without a connection, for so long that the certificate was not renewed. Waiting does not help.
			a.log.Error("the certificate of this node has expired, so the controller does not accept it. "+Rejoin, "expired", ended.Format(time.RFC3339), "error", status.Convert(err).Message())
			a.stopTasks(errRevoked)
			wait = max(wait, 30*time.Second)
		case status.Code(err) == codes.Unauthenticated:
			// Revoked. Nothing here can change it, but an administrator can.
			a.log.Error("the controller does not accept this node any more", "error", status.Convert(err).Message())
			a.stopTasks(errRevoked)
			wait = max(wait, 30*time.Second)
		default:
			a.log.Warn("no connection to the controller", "error", err)
		}
		if time.Since(began) > time.Minute {
			wait = time.Second
		}
		a.writeStatus("connecting", id)
		// Everybody must not come back at the same moment after the controller has been away.
		select {
		case <-ctx.Done():
		case <-time.After(wait/2 + time.Duration(rand.Int64N(int64(wait)))):
		}
		wait = min(30*time.Second, wait*2)
	}
}

// Rejoin tells the owner what to do when the certificate has expired.
const Rejoin = "If the clock of this computer is right, join again: run daf-agent leave, get a new token from an administrator, run daf-agent enroll and daf-agent resume, and restart the agent"

var (
	errShutdown  = errors.New("agent_shutdown")
	errStop      = errors.New("emergency_stop")
	errRevoked   = errors.New("node_revoked")
	errCancelled = errors.New("cancelled")
)

// traffic counts the bytes on the wire.
type traffic struct{ a *Agent }

func (t traffic) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context   { return ctx }
func (t traffic) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }
func (t traffic) HandleConn(context.Context, stats.ConnStats)                       {}
func (t traffic) HandleRPC(_ context.Context, s stats.RPCStats) {
	switch s := s.(type) {
	case *stats.InPayload:
		t.a.sent.Add(int64(s.WireLength))
	case *stats.OutPayload:
		t.a.sent.Add(int64(s.WireLength))
	}
}

// connect keeps one session. It returns a new identity when the certificate has been renewed.
func (a *Agent) connect(ctx context.Context, id *local.Identity) (*local.Identity, error) {
	cert, err := id.Certificate()
	if err != nil {
		return nil, err
	}
	pool, err := local.Pool(id.CAPEM)
	if err != nil {
		return nil, err
	}
	conn, err := dial(a.cfg, &tls.Config{MinVersion: tls.VersionTLS13, ServerName: serverName(a.cfg), RootCAs: pool, Certificates: []tls.Certificate{*cert}},
		grpc.WithStatsHandler(traffic{a}), grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 20 * time.Second, Timeout: 10 * time.Second}))
	if err != nil {
		return nil, err
	}
	// The results that wait for this connection end with it and are sent again over the next one.
	defer conn.Close()
	client := nodev1.NewNodeServiceClient(conn)
	// The stream lives a moment longer than the agent, so that a leaving agent can still give its tasks back.
	asked := ctx
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	greeted := context.AfterFunc(asked, cancel)
	defer greeted()
	stream, err := client.Session(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	caps := a.capabilitiesLocked()
	a.capsSent = caps
	hello := &nodev1.Hello{Capabilities: caps, Limits: a.effective().Proto(), Status: a.statusLocked(), ActiveLeaseIds: a.leasesLocked()}
	a.mu.Unlock()
	if err := stream.Send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_Hello{Hello: hello}}); err != nil {
		_, err = stream.Recv() // the reason
		return nil, err
	}
	first, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	w := first.GetWelcome()
	if w == nil {
		return nil, errors.New("the controller did not greet")
	}
	if !a.key.Equal(ed25519.PublicKey(w.GetWorkloadPublicKey())) {
		// The key was pinned at the enrollment. Another key means another controller or a stolen authority.
		return nil, errors.New("the controller signs workloads with another key than at the enrollment; enroll again if this is right")
	}
	if !greeted() {
		return nil, asked.Err()
	}
	a.setPolicy(w.GetPolicy())
	a.log.Info("connected", "controller", a.cfg.Controller)
	a.writeStatus("connected", id)

	out := make(chan *nodev1.NodeMessage, 256)
	send := func(m *nodev1.NodeMessage) {
		select {
		case out <- m:
		case <-ctx.Done():
		}
	}
	failed := make(chan error, 2)
	go func() {
		for {
			m, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			a.handle(ctx, m, send)
		}
	}()
	a.client.Store(&link{client, send})
	defer a.client.Store(nil)

	beat := time.NewTicker(time.Duration(max(1, w.GetHeartbeatSeconds())) * time.Second)
	defer beat.Stop()
	renew := time.NewTimer(cmp.Or(a.RenewAfter, renewAfter(cert.Leaf, time.Now())))
	defer renew.Stop()
	heartbeat := func() error {
		a.mu.Lock()
		h := &nodev1.Heartbeat{Status: a.statusLocked(), Limits: a.effective().Proto(), ActiveLeaseIds: a.leasesLocked(), SentUnixMs: time.Now().UnixMilli()}
		if caps := a.capabilitiesLocked(); !proto.Equal(caps, a.capsSent) {
			h.Capabilities, a.capsSent = caps, caps
		}
		a.mu.Unlock()
		a.writeStatus("connected", id)
		return stream.Send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_Heartbeat{Heartbeat: h}})
	}
	for {
		var err error
		select {
		case <-asked.Done():
			// Give the running tasks back before leaving, so that others can take them at once.
			for _, t := range a.running() {
				_ = stream.Send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_TaskReleased{TaskReleased: &nodev1.TaskReleased{LeaseId: t, Reason: errShutdown.Error()}}})
			}
			_ = stream.CloseSend()
			select {
			case <-failed: // the controller has read everything
			case <-time.After(3 * time.Second):
			}
			return nil, asked.Err()
		case err = <-failed:
			return nil, err
		case m := <-out:
			err = stream.Send(m)
		case <-beat.C:
			err = heartbeat()
		case <-a.wake:
			err = heartbeat()
		case <-renew.C:
			next, rerr := a.renew(ctx, client, id)
			if rerr == nil {
				a.log.Info("the certificate has been renewed")
				return next, nil
			}
			a.log.Warn("the certificate could not be renewed; trying again in an hour", "error", rerr)
			renew.Reset(time.Hour)
		}
		if err != nil {
			select {
			case err = <-failed: // tells more than the failed sending
			case <-time.After(time.Second):
			}
			return nil, err
		}
	}
}

// renewAfter waits for two thirds of the certificate's life.
func renewAfter(c *x509.Certificate, now time.Time) time.Duration {
	life := c.NotAfter.Sub(c.NotBefore)
	return max(0, c.NotBefore.Add(life*2/3).Sub(now))
}

func (a *Agent) renew(ctx context.Context, client nodev1.NodeServiceClient, id *local.Identity) (*local.Identity, error) {
	key, csr, _, err := local.NewKey()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := client.RenewCertificate(ctx, &nodev1.RenewCertificateRequest{CsrPem: csr})
	if err != nil {
		return nil, err
	}
	next := *id
	next.KeyPEM, next.CertificatePEM = key, res.GetCertificatePem()
	if _, err := next.Certificate(); err != nil {
		return nil, err
	}
	return &next, a.dir.SaveIdentity(&next)
}

type link struct {
	client nodev1.NodeServiceClient
	send   func(*nodev1.NodeMessage)
}

// --- What the machine is and does -----------------------------------------------------------------------------------------

func (a *Agent) machine() limits.Machine {
	return limits.Machine{MemoryMB: int(a.static.GetMemoryTotalMb()), Cores: int(a.static.GetCpu().GetLogicalCores()), Mode: a.cfg.Mode}
}

// effective needs the lock.
func (a *Agent) effective() *limits.Effective {
	e := limits.Combine(&a.owner, a.policy, a.machine())
	return &e
}

func (a *Agent) networkMB() float64 { return float64(a.sent.Load()) / (1 << 20) }

func (a *Agent) stateLocked() limits.State {
	return limits.State{Now: time.Now(), CPUPercent: a.sample.CPUPercent, MemoryAvailableMB: a.sample.MemoryAvailableMB, StorageMB: a.sample.StorageMB, Idle: a.sample.Idle,
		OnBattery: a.sample.OnBattery, BatteryPercent: a.sample.BatteryPercent, BatteryUnknown: a.sample.BatteryUnknown,
		TemperatureC: a.sample.TemperatureC, NetworkMBToday: a.networkMB(),
		Paused: a.control.Paused, Stopped: a.control.Stopped}
}

func (a *Agent) refusalsLocked() []string {
	r := a.effective().Refusals(a.stateLocked())
	if a.cfg.RequireNetworkIsolation && a.run.Isolation() == "process" {
		r = append(r, "no_network_isolation")
	}
	return r
}

func (a *Agent) statusLocked() *nodev1.NodeStatus {
	refusals := a.refusalsLocked()
	s := &nodev1.NodeStatus{
		CpuPercent: a.sample.CPUPercent, MemoryAvailableMb: uint32(a.sample.MemoryAvailableMB), MemoryUsedMb: uint32(a.sample.MemoryUsed), StorageAvailableMb: uint32(a.sample.StorageMB),
		LatencyMs: float64(a.latency.Load()) / 1000, Accepting: len(refusals) == 0, Reasons: refusals, TemperatureC: a.sample.TemperatureC, BatteryPercent: a.sample.BatteryPercent,
		OnBattery: a.sample.OnBattery, GpuPercent: a.sample.GPUPercent, GpuMemoryUsedMb: a.sample.GPUMemoryUsedMB, NetworkMbToday: a.networkMB(), Health: "healthy",
	}
	if a.sample.Idle != nil {
		v := a.sample.Idle.Seconds()
		s.IdleSeconds = &v
	}
	warn := func(note string) {
		s.HealthNotes = append(s.HealthNotes, note)
		if s.Health == "healthy" {
			s.Health = "warning"
		}
	}
	for _, r := range refusals {
		switch r {
		case limits.StorageLow, limits.MemoryLow:
			s.HealthNotes, s.Health = append(s.HealthNotes, r), "critical"
		case limits.TooHot, limits.BatteryLow, limits.IdleUnknown:
			warn(r)
		}
	}
	if len(a.providers) > 0 && !slices.ContainsFunc(a.providers, func(p *provider) bool { return p.healthy }) {
		warn("no_healthy_provider")
	}
	for _, t := range a.tasks {
		if !t.finished {
			s.TaskMemoryMb += t.peak.MB()
		}
	}
	return s
}

func (a *Agent) leasesLocked() []string {
	out := make([]string, 0, len(a.tasks))
	for id := range a.tasks {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (a *Agent) running() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for id, t := range a.tasks {
		if !t.finished {
			out = append(out, id)
		}
	}
	return out
}

func (a *Agent) capabilities() *nodev1.Capabilities {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.capabilitiesLocked()
}

func (a *Agent) capabilitiesLocked() *nodev1.Capabilities {
	c := proto.CloneOf(a.static)
	c.AgentVersion, c.Mode, c.Isolation, c.Labels = version.Version, a.cfg.Mode, a.run.Isolation(), a.cfg.Labels
	for _, d := range workloads.Builtin() {
		name, v, _ := cutHandler(d.Handler)
		c.Handlers = append(c.Handlers, &nodev1.Handler{Name: name, Version: v, Category: d.Category})
	}
	for _, p := range a.providers {
		r := &nodev1.Runtime{Id: p.cfg.ID, Type: p.cfg.Type, External: p.cfg.External, Healthy: p.healthy, Version: p.status.Version, MaxClassification: p.cfg.MaxClassification, Error: p.err}
		for _, m := range p.status.Models {
			r.Models = append(r.Models, &nodev1.Model{Name: m.Name, Capabilities: m.Capabilities, SizeMb: m.SizeMB})
		}
		c.Runtimes = append(c.Runtimes, r)
	}
	return c
}

func cutHandler(h string) (name, version string, ok bool) {
	for i := len(h) - 1; i >= 0; i-- {
		if h[i] == '@' {
			return h[:i], h[i+1:], true
		}
	}
	return h, "", false
}

func (a *Agent) setPolicy(p *nodev1.NodePolicy) {
	if p == nil {
		p = &nodev1.NodePolicy{}
	}
	a.mu.Lock()
	a.policy = p
	stop := a.effective().StopNow(a.stateLocked())
	a.mu.Unlock()
	if stop {
		a.stopTasks(errStop)
	}
	a.poke()
}

func (a *Agent) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// watch measures the machine and follows the owner's switches and configuration file.
func (a *Agent) watch(ctx context.Context) {
	fast := time.NewTicker(time.Second)
	defer fast.Stop()
	every := 2
	if a.light() {
		every = 5
	}
	changed, _ := modified(a.path)
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			a.saveTraffic()
			return
		case <-fast.C:
		}
		control := a.dir.LoadControl()
		a.mu.Lock()
		before := a.refusalsLocked()
		if control != a.control {
			a.log.Info("the owner changed the switches", "paused", control.Paused, "stopped", control.Stopped)
		}
		a.control = control
		a.mu.Unlock()
		if n%every == 0 {
			sample := a.sampler.Take()
			a.mu.Lock()
			a.sample = sample
			a.mu.Unlock()
		}
		if at, ok := modified(a.path); ok && at != changed {
			changed = at
			a.reload()
		}
		if n%30 == 0 {
			a.saveTraffic()
		}
		a.mu.Lock()
		stop := a.effective().StopNow(a.stateLocked())
		after := a.refusalsLocked()
		a.mu.Unlock()
		if stop {
			a.stopTasks(errStop)
		}
		if !slices.Equal(before, after) {
			a.poke()
		}
	}
}

func modified(path string) (time.Time, bool) {
	i, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	return i.ModTime(), true
}

// reload takes the limits from the changed file. A file with a mistake changes nothing.
func (a *Agent) reload() {
	c, err := config.Load(a.path, os.Getenv)
	if err != nil {
		// The log may go to other computers, so the error stays out of it: it tells about a file that can have secrets.
		a.log.Error("the changed configuration has a mistake; the old limits stay. See it with: daf-agent check")
		return
	}
	if err := c.CheckConsent(); err != nil {
		a.log.Warn("the owner has withdrawn the consent; all tasks stop")
		_ = a.dir.SaveControl(local.Control{Stopped: true})
		return
	}
	a.mu.Lock()
	a.owner = c.Limits
	a.mu.Unlock()
	a.log.Info("the limits have been read again; other changes need a restart")
	a.poke()
}

func (a *Agent) saveTraffic() {
	today := time.Now().Format(time.DateOnly)
	a.mu.Lock()
	if a.day != today {
		a.day = today
		a.sent.Store(0)
	}
	a.mu.Unlock()
	if err := a.dir.SaveTraffic(local.Traffic{Day: today, Bytes: a.sent.Load()}); err != nil {
		a.log.Warn("the traffic counter could not be saved", "error", err)
	}
}

func (a *Agent) probeLoop(ctx context.Context) {
	every := 30 * time.Second
	if a.light() {
		every = 2 * time.Minute
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
			a.probe(ctx)
			a.poke()
		}
	}
}

// probe asks each configured provider for its models. The agent looks nowhere else.
func (a *Agent) probe(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range a.providers {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			s, err := p.p.Probe(ctx)
			a.mu.Lock()
			defer a.mu.Unlock()
			p.healthy, p.err = err == nil, ""
			if err != nil {
				p.err = err.Error()
			} else {
				p.status = s
			}
		})
	}
	wg.Wait()
}

func (a *Agent) writeStatus(connection string, id *local.Identity) {
	a.mu.Lock()
	refusals := a.refusalsLocked()
	s := &local.Status{At: time.Now(), Version: version.Version, Name: a.cfg.Name, Controller: a.cfg.Controller, NodeID: id.NodeID, Connection: connection, Accepting: len(refusals) == 0,
		Reasons: refusals, Isolation: a.run.Isolation(), CPUPercent: a.sample.CPUPercent, MemoryMB: uint32(a.sample.MemoryAvailableMB), NetworkMB: a.networkMB(), Limits: a.effective(), Tasks: []local.TaskStatus{}}
	for _, t := range a.tasks {
		if !t.finished {
			s.Tasks = append(s.Tasks, local.TaskStatus{Workload: t.def.ID(), Classification: t.a.GetClassification(), JobID: t.a.GetJobId(), Since: t.since})
		}
	}
	a.mu.Unlock()
	s.Certificate = id.Expires()
	if err := a.dir.SaveStatus(s); err != nil {
		a.log.Warn("the status file could not be written", "error", err)
	}
}

// --- Tasks ------------------------------------------------------------------------------------------------------------------

func (a *Agent) handle(ctx context.Context, m *nodev1.ControllerMessage, send func(*nodev1.NodeMessage)) {
	switch m := m.GetMessage().(type) {
	case *nodev1.ControllerMessage_HeartbeatAck:
		if ms := time.Now().UnixMilli() - m.HeartbeatAck.GetSentUnixMs(); ms >= 0 && ms < 60_000 {
			a.latency.Store(ms * 1000)
		}
	case *nodev1.ControllerMessage_Policy:
		a.setPolicy(m.Policy)
	case *nodev1.ControllerMessage_CancelTask:
		a.mu.Lock()
		if t := a.tasks[m.CancelTask.GetLeaseId()]; t != nil {
			t.cancel(errCancelled)
		}
		a.mu.Unlock()
	case *nodev1.ControllerMessage_Assignment:
		if reason, detail := a.accept(ctx, m.Assignment); reason != "" {
			a.log.Info("task refused", "reason", reason, "detail", detail)
			send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_TaskRejected{TaskRejected: &nodev1.TaskRejected{LeaseId: m.Assignment.GetLeaseId(), Reason: reason, Detail: detail}}})
			return
		}
		send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_TaskStarted{TaskStarted: &nodev1.TaskStarted{LeaseId: m.Assignment.GetLeaseId()}}})
	}
}

// accept checks a task against everything the owner has decided, and starts it. It gives a reason when it does not.
func (a *Agent) accept(_ context.Context, as *nodev1.Assignment) (reason, detail string) {
	def, err := workloads.Verify(a.key, workloads.Signed{Definition: as.GetDefinition().GetDefinitionJson(), Signature: as.GetDefinition().GetSignature()})
	if err != nil {
		return "invalid_signature", err.Error()
	}
	if !handlers.Known(def.Handler) {
		return "no_handler", def.Handler
	}
	var params map[string]any
	if err := json.Unmarshal(as.GetParamsJson(), &params); err != nil {
		return "invalid_params", err.Error()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.tasks[as.GetLeaseId()]; ok {
		return "", "" // the same message twice
	}
	if r := a.refusalsLocked(); len(r) > 0 {
		return r[0], ""
	}
	running, used := 0, 0
	for _, t := range a.tasks {
		if !t.finished {
			running++
			used += int(t.a.GetMemoryMb())
		}
	}
	e := a.effective()
	if r := e.RefuseTask(limits.Task{Category: def.Category, Classification: as.GetClassification(), MemoryMB: int(as.GetMemoryMb()), NeedsGPU: as.GetNeedsGpu()}, running, used); r != "" {
		return r, ""
	}
	b := &broker{agent: a, noGPU: !e.AllowGPU}
	if capability := def.NeededCapability(params); capability != "" {
		if b.p, b.model = a.chooseLocked(capability, as); b.p == nil {
			return "no_provider", ""
		}
	}
	// The task does not end with the connection: its lease may well last until the next one.
	ctx, cancel := context.WithCancelCause(context.Background())
	t := &task{a: as, def: def, cancel: cancel, since: time.Now()}
	a.tasks[as.GetLeaseId()] = t
	a.wg.Go(func() { a.execute(ctx, t, b) })
	return "", ""
}

// chooseLocked finds a provider and a model that may see this data.
func (a *Agent) chooseLocked(capability string, as *nodev1.Assignment) (*provider, string) {
	for _, p := range a.providers {
		if !p.healthy || (p.cfg.External && !as.GetAllowExternalProviders()) || !scheduler.Permits(p.cfg.MaxClassification, as.GetClassification()) {
			continue
		}
		for _, m := range p.status.Models {
			if slices.Contains(m.Capabilities, capability) && (as.GetModel() == "" || as.GetModel() == m.Name) {
				return p, m.Name
			}
		}
	}
	return nil, ""
}

// broker answers the model requests of one task with the chosen provider only.
type broker struct {
	agent *Agent
	p     *provider
	model string
	noGPU bool

	in, out, calls atomic.Int64
}

func (b *broker) check() error {
	if b.p == nil {
		return &handlers.Error{Code: handlers.CodeProvider, Message: "this task was not given a model"}
	}
	b.calls.Add(1)
	return nil
}

func (b *broker) Generate(ctx context.Context, r adapters.GenerateRequest) (adapters.GenerateResponse, error) {
	if err := b.check(); err != nil {
		return adapters.GenerateResponse{}, err
	}
	r.Model, r.NoGPU = b.model, b.noGPU
	res, err := b.p.p.Generate(ctx, r)
	b.in.Add(int64(res.InputTokens))
	b.out.Add(int64(res.OutputTokens))
	return res, err
}

func (b *broker) Embed(ctx context.Context, r adapters.EmbedRequest) (handlers.EmbedResult, error) {
	if err := b.check(); err != nil {
		return handlers.EmbedResult{}, err
	}
	r.Model, r.NoGPU = b.model, b.noGPU
	res, err := b.p.p.Embed(ctx, r)
	b.in.Add(int64(res.InputTokens))
	return handlers.EmbedResult{Model: b.model, Vectors: res.Vectors}, err
}

func (a *Agent) execute(ctx context.Context, t *task, b *broker) {
	defer t.cancel(nil)
	began := time.Now()
	a.log.Info("task started", "workload", t.def.ID(), "lease", t.a.GetLeaseId())
	result, err := a.run.Run(ctx, runner.Task{
		Definition: t.a.GetDefinition().GetDefinitionJson(), Input: t.a.GetInputJson(), Params: t.a.GetParamsJson(), MemoryMB: int(t.a.GetMemoryMb()),
		Timeout: time.Duration(max(1, t.a.GetTimeoutSeconds())) * time.Second, CPUs: max(1, runtime.GOMAXPROCS(0)/2),
	}, b, &t.peak)
	m := &nodev1.TaskMetrics{DurationMs: float64(time.Since(began).Microseconds()) / 1000, InputTokens: uint32(b.in.Load()), OutputTokens: uint32(b.out.Load()),
		PeakMemoryMb: t.peak.MB(), ModelCalls: uint32(b.calls.Load())}
	if b.p != nil {
		m.Provider, m.Model, m.Mock = b.p.cfg.ID, b.model, b.p.cfg.Type == "mock"
	}
	r := &nodev1.SubmitResultRequest{LeaseId: t.a.GetLeaseId(), Success: err == nil, ResultJson: result, Metrics: m}
	if err != nil {
		cause := context.Cause(ctx)
		switch {
		case errors.Is(cause, errCancelled) || errors.Is(cause, errRevoked):
			a.log.Info("task cancelled", "lease", t.a.GetLeaseId())
			a.forget(t)
			return
		case errors.Is(cause, errStop) || errors.Is(cause, errShutdown):
			a.log.Info("task stopped on this device", "lease", t.a.GetLeaseId(), "reason", cause)
			if l := a.client.Load(); l != nil && errors.Is(cause, errStop) {
				l.send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_TaskReleased{TaskReleased: &nodev1.TaskReleased{LeaseId: t.a.GetLeaseId(), Reason: cause.Error()}}})
			}
			a.forget(t)
			return
		}
		h := handlers.Wrap(err)
		r.ErrorCode, r.ErrorMessage, r.Retryable = h.Code, h.Message, h.Retryable
	}
	a.mu.Lock()
	t.finished = true
	a.mu.Unlock()
	a.deliver(ctx, t, r)
	a.forget(t)
	a.log.Info("task finished", "workload", t.def.ID(), "lease", t.a.GetLeaseId(), "success", r.GetSuccess(), "ms", int(m.GetDurationMs()))
}

// deliver sends the result until the controller has it. Sending it twice does no harm.
func (a *Agent) deliver(ctx context.Context, t *task, r *nodev1.SubmitResultRequest) {
	for wait := 200 * time.Millisecond; ; wait = min(10*time.Second, wait*2) {
		if l := a.client.Load(); l != nil {
			call, cancel := context.WithTimeout(ctx, 30*time.Second)
			res, err := l.client.SubmitResult(call, r)
			cancel()
			if err == nil {
				if res.GetOutcome() == nodev1.ResultOutcome_RESULT_OUTCOME_STALE {
					a.log.Info("the controller did not need the result any more", "lease", r.GetLeaseId())
				}
				return
			}
			if c := status.Code(err); c == codes.InvalidArgument || c == codes.ResourceExhausted {
				if r.GetSuccess() { // too large for one message; tell it instead of trying for ever
					r = &nodev1.SubmitResultRequest{LeaseId: r.GetLeaseId(), ErrorCode: handlers.CodeInvalidOutput, ErrorMessage: "the result could not be sent: " + status.Convert(err).Message(), Metrics: r.GetMetrics()}
					continue
				}
				return
			}
			a.log.Warn("the result could not be sent yet", "error", status.Convert(err).Message())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (a *Agent) forget(t *task) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.tasks, t.a.GetLeaseId())
}

// stopTasks ends the running tasks. Finished ones still send their results, except when the agent itself ends.
func (a *Agent) stopTasks(cause error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tasks {
		if !t.finished || !errors.Is(cause, errStop) {
			t.cancel(cause)
		}
	}
}

// Describe gives the machine's capabilities for daf-agent check.
func (a *Agent) Describe(ctx context.Context) (string, error) {
	a.probe(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	out, err := json.MarshalIndent(map[string]any{"capabilities": a.capabilitiesLocked(), "limits": a.effective(), "wouldRefuseNow": a.refusalsLocked()}, "", "  ")
	return string(out), err
}

// EnrollOnly asks for membership and waits for the decision, without starting to work.
func (a *Agent) EnrollOnly(ctx context.Context, token string) error {
	if err := a.cfg.CheckConsent(); err != nil {
		return err
	}
	if id, err := a.dir.LoadIdentity(); err != nil {
		return err
	} else if id != nil {
		return fmt.Errorf("this device is already enrolled as node %s; run daf-agent leave first", id.NodeID)
	}
	a.probe(ctx)
	e, err := a.enroll(ctx, token)
	if err != nil {
		return err
	}
	fmt.Println("The request has been sent. Compare this key fingerprint with the one in the console:")
	fmt.Println(" ", e.Fingerprint)
	_, err = a.waitForApproval(ctx, e)
	return err
}
