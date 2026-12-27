package core

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/pki"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

// nodeState is a node that has connected since the controller started.
type nodeState struct {
	id, name string
	session  *Session // nil when the node is away
	caps     *nodev1.Capabilities
	limits   *nodev1.EffectiveLimits
	status   *nodev1.NodeStatus
	policy   Policy
	labels   map[string]string // the node's own and the administrator's; the administrator's win
	failures []time.Time
	metricAt time.Time
	stopped  bool // the owner has pressed the emergency stop
}

// Session is the connection of one node.
type Session struct {
	NodeID string
	Out    chan *nodev1.ControllerMessage
	Closed chan struct{} // closed by the engine: the node must connect again or go away
	done   bool
}

// send never waits: a node that does not read its messages is disconnected. The caller holds the engine's lock.
func (s *Session) send(m *nodev1.ControllerMessage) bool {
	if s.done {
		return false
	}
	select {
	case s.Out <- m:
		return true
	default:
		s.close()
		return false
	}
}

func (s *Session) close() {
	if !s.done {
		s.done = true
		close(s.Closed)
	}
}

// Policy is the controller's part of a node's limits. Empty fields leave the decision to the node.
type Policy struct {
	MaxCPUPercent      *uint32          `json:"maxCpuPercent,omitempty"`
	MaxMemoryMB        *uint32          `json:"maxMemoryMb,omitempty"`
	MaxConcurrentTasks *uint32          `json:"maxConcurrentTasks,omitempty"`
	AllowGPU           *bool            `json:"allowGpu,omitempty"`
	IdleOnly           *bool            `json:"idleOnly,omitempty"`
	AllowOnBattery     *bool            `json:"allowOnBattery,omitempty"`
	MinBatteryPercent  *uint32          `json:"minBatteryPercent,omitempty"`
	MaxTemperatureC    *uint32          `json:"maxTemperatureC,omitempty"`
	MaxNetworkMBPerDay *uint32          `json:"maxNetworkMbPerDay,omitempty"`
	AllowedCategories  []string         `json:"allowedCategories,omitempty"`
	MaxClassification  string           `json:"maxClassification,omitempty"`
	Schedule           []ScheduleWindow `json:"schedule,omitempty"`
	Paused             bool             `json:"paused,omitempty"`
	EmergencyStop      bool             `json:"emergencyStop,omitempty"`
}

// ScheduleWindow is a time when the node may work, in the node's local time.
type ScheduleWindow struct {
	Days []string `json:"days"`
	From string   `json:"from"`
	To   string   `json:"to"`
}

func (p *Policy) classification() string {
	if p.MaxClassification == "" {
		return "internal"
	}
	return p.MaxClassification
}

func (p *Policy) proto() *nodev1.NodePolicy {
	out := &nodev1.NodePolicy{
		MaxCpuPercent: p.MaxCPUPercent, MaxMemoryMb: p.MaxMemoryMB, MaxConcurrentTasks: p.MaxConcurrentTasks, AllowGpu: p.AllowGPU,
		IdleOnly: p.IdleOnly, AllowOnBattery: p.AllowOnBattery, MinBatteryPercent: p.MinBatteryPercent, MaxTemperatureC: p.MaxTemperatureC,
		MaxNetworkMbPerDay: p.MaxNetworkMBPerDay, AllowedCategories: p.AllowedCategories, MaxClassification: p.classification(),
		Paused: p.Paused, EmergencyStop: p.EmergencyStop,
	}
	for _, w := range p.Schedule {
		out.Schedule = append(out.Schedule, &nodev1.ScheduleWindow{Days: w.Days, From: w.From, To: w.To})
	}
	return out
}

var (
	clockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	days    = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	labelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,62}$`)
	nameRe  = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,62}$`)
)

func (p *Policy) check() error {
	between := func(name string, v *uint32, low, high uint32) error {
		if v != nil && (*v < low || *v > high) {
			return invalid("%s must be from %d to %d", name, low, high)
		}
		return nil
	}
	err := errors.Join(
		between("maxCpuPercent", p.MaxCPUPercent, 1, 100), between("maxMemoryMb", p.MaxMemoryMB, 16, 1<<24),
		between("maxConcurrentTasks", p.MaxConcurrentTasks, 0, 256), between("minBatteryPercent", p.MinBatteryPercent, 0, 100),
		between("maxTemperatureC", p.MaxTemperatureC, 20, 120), between("maxNetworkMbPerDay", p.MaxNetworkMBPerDay, 1, 1<<30))
	if err != nil {
		return invalid("%v", err)
	}
	for _, c := range p.AllowedCategories {
		if !slices.Contains(workloads.Categories, c) {
			return invalid("unknown category %q", c)
		}
	}
	if p.MaxClassification != "" && !scheduler.ValidClassification(p.MaxClassification) {
		return invalid("unknown classification %q", p.MaxClassification)
	}
	if len(p.Schedule) > 20 {
		return invalid("a schedule can have at most 20 windows")
	}
	for _, w := range p.Schedule {
		if len(w.Days) == 0 || !clockRe.MatchString(w.From) || !clockRe.MatchString(w.To) || w.From == w.To {
			return invalid("a schedule window needs days and two different times such as 18:00 and 07:00")
		}
		for _, d := range w.Days {
			if !slices.Contains(days, d) {
				return invalid("unknown day %q", d)
			}
		}
	}
	return nil
}

func checkLabels(l map[string]string) error {
	if len(l) > 30 {
		return invalid("a node can have at most 30 labels")
	}
	for k, v := range l {
		if !labelRe.MatchString(k) || !labelRe.MatchString(v) {
			return invalid("the label %s=%s has characters that are not allowed", k, v)
		}
	}
	return nil
}

var jsonOut = protojson.MarshalOptions{EmitUnpopulated: true}

func protoJSON(m proto.Message) []byte {
	b, err := jsonOut.Marshal(m)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// Trim cuts what a node sends to sensible sizes. A node is known but not trusted.
func trimCapabilities(c *nodev1.Capabilities) *nodev1.Capabilities {
	if c == nil {
		return &nodev1.Capabilities{}
	}
	c.Handlers = c.Handlers[:min(len(c.Handlers), 200)]
	c.Runtimes = c.Runtimes[:min(len(c.Runtimes), 20)]
	c.Gpus = c.Gpus[:min(len(c.Gpus), 32)]
	c.Npus = c.Npus[:min(len(c.Npus), 32)]
	for _, r := range c.Runtimes {
		r.Models = r.Models[:min(len(r.Models), 500)]
		r.Error = clip(r.Error, 300)
	}
	if checkLabels(c.Labels) != nil {
		c.Labels = nil
	}
	return c
}

// --- Certificates -----------------------------------------------------------------------------------------------------

// Authenticate checks that a client certificate, already verified against the authority, belongs to an active node and
// has not been revoked or replaced. The first use of a renewed certificate ends the older ones.
func (e *Engine) Authenticate(ctx context.Context, cert *x509.Certificate) (nodeID, name string, err error) {
	refused := problem(401, "certificate", "the certificate is not accepted")
	id, err := pki.NodeID(cert)
	if err != nil {
		return "", "", refused
	}
	serial := pki.SerialText(cert.SerialNumber)
	var status, fingerprint string
	err = e.db.QueryRow(ctx, `select c.status, c.fingerprint, n.name from node_certificates c join nodes n on n.id = c.node_id
		where c.serial = $1 and c.node_id::text = $2 and n.status = 'active' and c.status in ('issued', 'active')`, serial, id).Scan(&status, &fingerprint, &name)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && fingerprint != pki.Fingerprint(cert.Raw)) {
		return "", "", refused
	} else if err != nil {
		return "", "", err
	}
	if status == "issued" {
		err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `update node_certificates set status = 'replaced' where node_id = $1 and serial <> $2 and status in ('issued', 'active')`, id, serial); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `update node_certificates set status = 'active' where serial = $1 and status = 'issued'`, serial)
			return err
		})
	}
	return id, name, err
}

func (e *Engine) issue(ctx context.Context, tx pgx.Tx, csr *x509.CertificateRequest, nodeID string) (pki.NodeCert, error) {
	c, err := e.ca.SignNode(csr, nodeID, time.Now(), e.cfg.NodeCert)
	if err != nil {
		return c, err
	}
	_, err = tx.Exec(ctx, `insert into node_certificates (serial, node_id, fingerprint, status, not_before, not_after) values ($1, $2, $3, 'issued', $4, $5)`,
		c.Serial, nodeID, c.Fingerprint, c.NotBefore, c.NotAfter)
	return c, err
}

// Renew gives an authenticated node a new certificate for a new key.
func (e *Engine) Renew(ctx context.Context, nodeID, name, csrPEM string) (string, error) {
	csr, _, err := pki.ParseCSR(csrPEM)
	if err != nil {
		return "", invalid("%v", err)
	}
	var c pki.NodeCert
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		// A new request before the last one was used replaces it.
		if _, err := tx.Exec(ctx, `update node_certificates set status = 'replaced' where node_id = $1 and status = 'issued'`, nodeID); err != nil {
			return err
		}
		if c, err = e.issue(ctx, tx, csr, nodeID); err != nil {
			return err
		}
		return audit(ctx, tx, Actor{Name: "node:" + name}, "node.certificate_renew", nodeID, map[string]any{"serial": c.Serial})
	})
	return c.PEM, err
}

// --- Session ------------------------------------------------------------------------------------------------------------

// Connect registers a node's session after its hello. A new session takes the place of an old one.
func (e *Engine) Connect(ctx context.Context, nodeID string, h *nodev1.Hello) (*Session, error) {
	caps := trimCapabilities(h.GetCapabilities())
	var name string
	var policy, labels []byte
	err := e.db.QueryRow(ctx, `update nodes set last_seen_at = now(), capabilities = $2, limits = $3, node_status = $4 where id = $1 and status = 'active' returning name, policy, labels`,
		nodeID, protoJSON(caps), protoJSON(orEmpty(h.GetLimits())), protoJSON(orEmptyStatus(h.GetStatus()))).Scan(&name, &policy, &labels)
	if err != nil {
		return nil, err
	}
	s := &Session{NodeID: nodeID, Out: make(chan *nodev1.ControllerMessage, 512), Closed: make(chan struct{})}
	n := &nodeState{id: nodeID, name: name, session: s, caps: caps, limits: orEmpty(h.GetLimits()), status: orEmptyStatus(h.GetStatus())}
	if err := json.Unmarshal(policy, &n.policy); err != nil {
		return nil, err
	}
	if n.labels, err = mergeLabels(caps, labels); err != nil {
		return nil, err
	}
	e.mu.Lock()
	if old := e.nodes[nodeID]; old != nil {
		n.failures = old.failures
		if old.session != nil {
			old.session.close()
		}
	}
	// Not accepting anything until the leases of the last session have been settled.
	accepting := n.status.GetAccepting()
	n.status.Accepting = false
	e.nodes[nodeID] = n
	s.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_Welcome{Welcome: &nodev1.Welcome{
		NodeId: nodeID, HeartbeatSeconds: uint32(e.cfg.Heartbeat.Seconds()), LeaseSeconds: uint32(e.cfg.Lease.Seconds()),
		Policy: n.policy.proto(), WorkloadPublicKey: e.WorkloadKey(),
	}}})
	e.mu.Unlock()
	if err := e.settle(ctx, nodeID, h.GetActiveLeaseIds(), 0); err != nil {
		e.Disconnect(ctx, s)
		return nil, err
	}
	// A change that an administrator made while the node was connecting must not get lost.
	var latest Policy
	err = e.db.QueryRow(ctx, `select policy from nodes where id = $1 and status = 'active'`, nodeID).Scan(&policy)
	if err == nil {
		err = json.Unmarshal(policy, &latest)
	}
	if err != nil {
		e.Disconnect(ctx, s)
		return nil, err
	}
	e.mu.Lock()
	if string(toJSON(latest)) != string(toJSON(n.policy)) {
		n.policy = latest
		s.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_Policy{Policy: latest.proto()}})
	}
	n.status.Accepting = accepting
	e.mu.Unlock()
	e.log.Info("node connected", "node", name)
	e.Publish("nodes")
	e.Kick()
	return s, nil
}

func orEmpty(l *nodev1.EffectiveLimits) *nodev1.EffectiveLimits {
	if l == nil {
		return &nodev1.EffectiveLimits{}
	}
	return l
}

func orEmptyStatus(s *nodev1.NodeStatus) *nodev1.NodeStatus {
	if s == nil {
		return &nodev1.NodeStatus{}
	}
	s.Reasons = s.Reasons[:min(len(s.Reasons), 30)]
	s.HealthNotes = s.HealthNotes[:min(len(s.HealthNotes), 30)]
	return s
}

func mergeLabels(caps *nodev1.Capabilities, own []byte) (map[string]string, error) {
	labels := map[string]string{}
	maps.Copy(labels, caps.GetLabels())
	var admin map[string]string
	if err := json.Unmarshal(own, &admin); err != nil {
		return nil, err
	}
	maps.Copy(labels, admin)
	return labels, nil
}

// settle compares the leases of a node with what the node says it works on. It renews the common ones, frees the ones
// the node does not know (it has restarted), and tells the node to stop the ones that are not its any more.
func (e *Engine) settle(ctx context.Context, nodeID string, active []string, youngerThan time.Duration) error {
	// Never nil: PostgreSQL would get a null, and nothing is "not in null".
	active = append([]string{}, active[:min(len(active), 1000)]...)
	rows, err := e.db.Query(ctx, `update attempts set lease_expires_at = now() + $3 where node_id = $1 and id::text = any($2) and status in ('leased', 'running') returning id`,
		nodeID, active, e.cfg.Lease)
	if err != nil {
		return err
	}
	renewed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	rows, err = e.db.Query(ctx, `select id from attempts where node_id = $1 and status in ('leased', 'running') and not id::text = any($2) and leased_at <= now() - $3::interval`,
		nodeID, active, youngerThan)
	if err != nil {
		return err
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range gone {
		if _, err := e.finish(ctx, "", id, outcome{status: "lost", code: "node_restarted", message: "the node restarted while it had the task"}); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if n := e.nodes[nodeID]; n != nil && n.session != nil {
		for _, id := range active {
			if !slices.Contains(renewed, id) {
				n.session.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_CancelTask{CancelTask: &nodev1.CancelTask{LeaseId: id, Reason: "not_yours"}}})
			}
		}
	}
	return nil
}

const metricEvery = 10 * time.Second

// Heartbeat takes a node's report and renews its leases.
func (e *Engine) Heartbeat(ctx context.Context, s *Session, h *nodev1.Heartbeat) error {
	status, limits := orEmptyStatus(h.GetStatus()), orEmpty(h.GetLimits())
	e.mu.Lock()
	n := e.nodes[s.NodeID]
	if n == nil || n.session != s {
		e.mu.Unlock()
		return errors.New("this session has been replaced")
	}
	changed := n.status.GetAccepting() != status.GetAccepting() || !slices.Equal(n.status.GetReasons(), status.GetReasons()) || n.status.GetHealth() != status.GetHealth()
	n.status, n.limits = status, limits
	stopped := slices.Contains(status.GetReasons(), "local_emergency_stop")
	tellStop := stopped && !n.stopped
	n.stopped = stopped
	var caps []byte
	if h.GetCapabilities() != nil {
		n.caps = trimCapabilities(h.GetCapabilities())
		caps = protoJSON(n.caps)
	}
	name, running := n.name, 0
	for _, l := range e.leases {
		if l.NodeID == s.NodeID {
			running++
		}
	}
	metric := time.Since(n.metricAt) >= metricEvery
	if metric {
		n.metricAt = time.Now()
	}
	s.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_HeartbeatAck{HeartbeatAck: &nodev1.HeartbeatAck{SentUnixMs: h.GetSentUnixMs()}}})
	total := n.caps.GetMemoryTotalMb()
	e.mu.Unlock()

	var own []byte
	if err := e.db.QueryRow(ctx, `update nodes set last_seen_at = now(), limits = $2, node_status = $3, capabilities = coalesce($4, capabilities) where id = $1 returning labels`,
		s.NodeID, protoJSON(limits), protoJSON(status), caps).Scan(&own); err != nil {
		return err
	}
	if caps != nil {
		e.mu.Lock()
		labels, err := mergeLabels(n.caps, own)
		if err == nil {
			n.labels = labels
		}
		e.mu.Unlock()
		if err != nil {
			return err
		}
	}
	if metric {
		if _, err := e.db.Exec(ctx, `insert into node_metrics (node_id, at, cpu_percent, memory_used_mb, memory_total_mb, gpu_percent, latency_ms, temperature_c, running_tasks, network_mb)
			values ($1, now(), $2, $3, $4, $5, $6, $7, $8, $9) on conflict do nothing`,
			s.NodeID, status.GetCpuPercent(), int32(status.GetMemoryUsedMb()), int32(total), status.GetGpuPercent(), status.GetLatencyMs(), status.TemperatureC, running, status.GetNetworkMbToday()); err != nil {
			return err
		}
		e.Publish("nodes")
	}
	if tellStop {
		e.notify(ctx, "local_stop", "warning", &s.NodeID, nil, map[string]any{"node": name})
	}
	if changed || caps != nil {
		e.Publish("nodes")
		e.Kick()
	}
	// A task that was sent a moment ago may still be on its way.
	return e.settle(ctx, s.NodeID, h.GetActiveLeaseIds(), 2*e.cfg.Heartbeat+5*time.Second)
}

// Started records that the node has begun a task.
func (e *Engine) Started(ctx context.Context, nodeID, leaseID string) error {
	_, err := e.db.Exec(ctx, `with a as (update attempts set status = 'running', started_at = now() where id::text = $1 and node_id = $2 and status = 'leased' returning id, task_id)
		update tasks t set status = 'running' from a where t.id = a.task_id and t.lease_id = a.id and t.status = 'leased'`, leaseID, nodeID)
	if err == nil {
		e.Publish("jobs")
	}
	return err
}

func validLease(id string) bool { return leaseRe.MatchString(id) }

var leaseRe = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Refused puts a task back because the node cannot take it now.
func (e *Engine) Refused(ctx context.Context, nodeID, leaseID, reason, detail string) error {
	if !validLease(leaseID) {
		return nil
	}
	e.mu.Lock()
	if l := e.leases[leaseID]; l != nil && l.NodeID == nodeID {
		if e.refused[l.TaskID] == nil {
			e.refused[l.TaskID] = map[string]time.Time{}
		}
		e.refused[l.TaskID][nodeID] = time.Now().Add(refusalPause)
	}
	e.mu.Unlock()
	_, err := e.finish(ctx, nodeID, leaseID, outcome{status: "rejected", code: clip(reason, 60), message: detail})
	return err
}

// Released puts a running task back because the owner stopped it.
func (e *Engine) Released(ctx context.Context, nodeID, leaseID, reason string) error {
	if !validLease(leaseID) {
		return nil
	}
	_, err := e.finish(ctx, nodeID, leaseID, outcome{status: "released", code: clip(reason, 60)})
	return err
}

// Result takes the result of a task.
func (e *Engine) Result(ctx context.Context, nodeID string, r *nodev1.SubmitResultRequest) (nodev1.ResultOutcome, error) {
	if !validLease(r.GetLeaseId()) {
		return nodev1.ResultOutcome_RESULT_OUTCOME_STALE, nil
	}
	o := outcome{status: "succeeded", result: r.GetResultJson()}
	if r.GetMetrics() != nil {
		o.metrics = protoJSON(r.GetMetrics())
	}
	if !r.GetSuccess() {
		o.status, o.result = "failed", nil
		o.code, o.message, o.retryable = clip(r.GetErrorCode(), 60), r.GetErrorMessage(), r.GetRetryable()
		if o.code != "invalid_input" {
			e.nodeFailed(nodeID)
		}
	}
	return e.finish(ctx, nodeID, r.GetLeaseId(), o)
}

// Disconnect marks the node as away. Its tasks stay with it until their leases end: it may come back.
func (e *Engine) Disconnect(ctx context.Context, s *Session) {
	ctx = context.WithoutCancel(ctx)
	e.mu.Lock()
	n := e.nodes[s.NodeID]
	mine := n != nil && n.session == s
	name, held := "", 0
	if mine {
		n.session = nil
		name = n.name
		for _, l := range e.leases {
			if l.NodeID == s.NodeID {
				held++
			}
		}
	}
	s.close()
	e.mu.Unlock()
	if !mine {
		return
	}
	e.log.Info("node disconnected", "node", name, "tasks", held)
	var active bool
	_ = e.db.QueryRow(ctx, `select status = 'active' from nodes where id = $1`, s.NodeID).Scan(&active)
	if active {
		e.notify(ctx, "node_offline", "warning", &s.NodeID, nil, map[string]any{"node": name, "tasks": held})
	}
	e.Publish("nodes")
}

// --- Administration -----------------------------------------------------------------------------------------------------

// NodeChange is an administrator's change; nil leaves a field as it is.
type NodeChange struct {
	Name   *string            `json:"name"`
	Labels *map[string]string `json:"labels"`
	Policy *Policy            `json:"policy"`
}

// ChangeNode stores the change and sends the new policy to the node at once.
func (e *Engine) ChangeNode(ctx context.Context, a Actor, id string, c NodeChange) error {
	if c.Name != nil {
		*c.Name = strings.TrimSpace(*c.Name)
		if !nameRe.MatchString(*c.Name) {
			return invalid("the name can have letters, numbers, spaces, dots, lines and at most 63 characters")
		}
	}
	if c.Labels != nil {
		if err := checkLabels(*c.Labels); err != nil {
			return err
		}
	}
	if c.Policy != nil {
		if err := c.Policy.check(); err != nil {
			return err
		}
	}
	var name string
	var labels, policy []byte
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		var l, p []byte
		if c.Labels != nil {
			l = toJSON(*c.Labels)
		}
		if c.Policy != nil {
			p = toJSON(c.Policy)
		}
		err := tx.QueryRow(ctx, `update nodes set name = coalesce($2, name), labels = coalesce($3, labels), policy = coalesce($4, policy) where id::text = $1 and status = 'active'
			returning name, labels, policy`, id, c.Name, l, p).Scan(&name, &labels, &policy)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("node")
		}
		if isUnique(err) {
			return problem(409, "exists", "another node has this name")
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, a, "node.change", id, map[string]any{"name": c.Name, "labels": c.Labels, "policy": c.Policy})
	})
	if err != nil {
		return err
	}
	e.mu.Lock()
	if n := e.nodes[id]; n != nil {
		n.name = name
		var np Policy
		if err := json.Unmarshal(policy, &np); err == nil {
			n.policy = np
		}
		if l, err := mergeLabels(n.caps, labels); err == nil {
			n.labels = l
		}
		if c.Policy != nil && n.session != nil {
			n.session.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_Policy{Policy: n.policy.proto()}})
		}
	}
	e.mu.Unlock()
	e.Publish("nodes")
	e.Kick()
	return nil
}

// SwitchNode pauses, resumes or stops a node.
func (e *Engine) SwitchNode(ctx context.Context, a Actor, id, action string) error {
	var policy []byte
	err := e.db.QueryRow(ctx, `select policy from nodes where id::text = $1 and status = 'active'`, id).Scan(&policy)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("node")
	} else if err != nil {
		return err
	}
	var p Policy
	if err := json.Unmarshal(policy, &p); err != nil {
		return err
	}
	switch action {
	case "pause":
		p.Paused = true
	case "resume":
		p.Paused, p.EmergencyStop = false, false
	case "stop":
		p.EmergencyStop = true
	default:
		return invalid("the action must be pause, resume or stop")
	}
	return e.ChangeNode(ctx, a, id, NodeChange{Policy: &p})
}

// RevokeNode ends a node's membership at once: its certificates stop working and its tasks go to others.
func (e *Engine) RevokeNode(ctx context.Context, a Actor, id string) error {
	var leases []string
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update nodes set status = 'revoked', revoked_at = now() where id::text = $1 and status = 'active'`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return notFound("node")
		}
		if _, err := tx.Exec(ctx, `update node_certificates set status = 'revoked' where node_id = $1`, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `select id from attempts where node_id = $1 and status in ('leased', 'running')`, id)
		if err != nil {
			return err
		}
		if leases, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		return audit(ctx, tx, a, "node.revoke", id, nil)
	})
	if err != nil {
		return err
	}
	e.mu.Lock()
	if n := e.nodes[id]; n != nil {
		if n.session != nil {
			n.session.close()
		}
		delete(e.nodes, id)
	}
	e.mu.Unlock()
	for _, l := range leases {
		if _, err := e.finish(ctx, "", l, outcome{status: "released", code: "node_revoked"}); err != nil {
			return err
		}
	}
	e.Publish("nodes")
	e.Kick()
	return nil
}
