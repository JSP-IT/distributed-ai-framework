package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
)

// lease is a task that a node holds. The database has the same rows; this copy is for quick decisions.
type lease struct {
	ID       string
	TaskID   string
	JobID    string
	NodeID   string
	MemoryMB int
}

const (
	refusalPause = 15 * time.Second
	graceAfter   = 30 * time.Second // after a task's own time limit, for a node that did not stop it
)

func (e *Engine) loadLeases(ctx context.Context) error {
	// The controller has been away. Give the nodes one lease time to come back before their tasks go to others.
	rows, err := e.db.Query(ctx, `update attempts set lease_expires_at = greatest(lease_expires_at, now() + $1) where status in ('leased', 'running')
		returning id, task_id, job_id, node_id, memory_mb`, e.cfg.Lease)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[lease])
	if err != nil {
		return err
	}
	for _, l := range list {
		e.leases[l.ID] = &l
	}
	return nil
}

func (e *Engine) dropLease(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.leases, id)
}

// cancelLease forgets a lease and tells its node to stop.
func (e *Engine) cancelLease(id, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.leases[id]
	delete(e.leases, id)
	if l == nil {
		return
	}
	if n := e.nodes[l.NodeID]; n != nil && n.session != nil {
		n.session.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_CancelTask{CancelTask: &nodev1.CancelTask{LeaseId: id, Reason: reason}}})
	}
}

// Run dispatches tasks until the context ends. Only one controller may run on a database: a lock makes sure of it.
func (e *Engine) Run(ctx context.Context) error {
	conn, err := e.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `select pg_try_advisory_lock(72370002)`).Scan(&got); err != nil {
		return err
	}
	if !got {
		return errors.New("another controller is already using this database")
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `select pg_advisory_unlock(72370002)`) }()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	clean := time.NewTicker(time.Hour)
	defer clean.Stop()
	e.cleanup(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-clean.C:
			e.cleanup(ctx)
			continue
		case <-e.kick:
		case <-tick.C:
			// The lock lives with its connection. Without it this controller must stop.
			if err := conn.Ping(ctx); err != nil && ctx.Err() == nil {
				return errors.New("the connection to the database was lost")
			}
			if err := e.expire(ctx); err != nil && ctx.Err() == nil {
				e.log.Error("expired leases", "error", err)
			}
		}
		if err := e.dispatch(ctx); err != nil && ctx.Err() == nil {
			e.log.Error("dispatch", "error", err)
		}
	}
}

// expire frees the tasks of nodes that have not renewed their leases, and of tasks that have run too long.
func (e *Engine) expire(ctx context.Context) error {
	rows, err := e.db.Query(ctx, `select a.id, a.node_id, n.name, a.deadline_at < now() from attempts a join nodes n on n.id = a.node_id
		where a.status in ('leased', 'running') and (a.lease_expires_at < now() or a.deadline_at < now())`)
	if err != nil {
		return err
	}
	type row struct {
		ID, NodeID, Node string
		TooLong          bool
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return err
	}
	lost := map[string]int{}
	names := map[string]string{}
	for _, r := range list {
		o := outcome{status: "lost", code: "node_lost", message: "the node " + r.Node + " stopped answering"}
		if r.TooLong {
			o = outcome{status: "timed_out", code: "timeout", message: "the node did not finish in time", retryable: true}
			e.cancelLease(r.ID, "timeout")
			e.nodeFailed(r.NodeID)
		} else {
			lost[r.NodeID]++
			names[r.NodeID] = r.Node
		}
		if _, err := e.finish(ctx, "", r.ID, o); err != nil {
			return err
		}
	}
	for id, n := range lost {
		e.log.Warn("tasks of a lost node go back to the queue", "node", names[id], "tasks", n)
		e.notify(ctx, "tasks_recovered", "warning", &id, nil, map[string]any{"node": names[id], "tasks": n})
	}
	return nil
}

type queued struct {
	TaskID     string
	JobID      string
	Stage      string
	Priority   int
	QueuedAt   time.Time
	Avoid      []string
	Class      string
	External   bool
	Spec       []byte
	stage      Stage
	schedulerT scheduler.Task
}

const queuedColumns = `t.id, t.job_id, t.stage, j.priority, t.queued_at, t.avoid_nodes::text[], j.classification, j.allow_external, j.spec`

func collectQueued(rows pgx.Rows) ([]queued, error) {
	specs := map[string][]Stage{}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (queued, error) {
		var q queued
		if err := r.Scan(&q.TaskID, &q.JobID, &q.Stage, &q.Priority, &q.QueuedAt, &q.Avoid, &q.Class, &q.External, &q.Spec); err != nil {
			return q, err
		}
		stages, ok := specs[q.JobID]
		if !ok {
			if err := json.Unmarshal(q.Spec, &stages); err != nil {
				return q, err
			}
			specs[q.JobID] = stages
		}
		q.Spec = nil
		s := stageByName(stages, q.Stage)
		if s == nil {
			return q, errors.New("a task has an unknown stage")
		}
		q.stage = *s
		q.schedulerT = scheduler.Task{
			ID: q.TaskID, JobID: q.JobID, Priority: q.Priority, QueuedAt: q.QueuedAt, Handler: s.Handler, Category: s.Category,
			Capability: s.Capability, Model: s.Requirements.Model, Classification: q.Class, AllowExternal: q.External,
			MemoryMB: s.Requirements.MemoryMB, NeedsGPU: s.Requirements.NeedsGPU, Labels: s.Requirements.Labels,
			NodeIDs: s.Requirements.NodeIDs, AvoidNodes: q.Avoid,
		}
		return q, nil
	})
}

// dispatch gives waiting tasks to nodes with room.
func (e *Engine) dispatch(ctx context.Context) error {
	free := 0
	for _, n := range e.schedulerNodes() {
		if n.Online && n.Accepting {
			free += max(0, n.MaxTasks-n.RunningTasks)
		}
	}
	if free == 0 {
		return nil
	}
	// The best tasks of every stage of every job: work that no node can do must not hide the rest of the queue.
	rows, err := e.db.Query(ctx, `select `+queuedColumns+` from (
			select *, row_number() over (partition by job_id, stage order by queued_at, item_index) as place from tasks
			where status = 'queued' and not_before <= now()
		) t join jobs j on j.id = t.job_id where t.place <= $1
		order by j.priority + extract(epoch from now() - t.queued_at) / 300 desc, t.queued_at, t.item_index limit 2000`, min(free*2, 500))
	if err != nil {
		return err
	}
	list, err := collectQueued(rows)
	if err != nil {
		return err
	}
	byID := make(map[string]*queued, len(list))
	tasks := make([]scheduler.Task, 0, len(list))
	now := time.Now()
	e.mu.Lock()
	for id, nodes := range e.refused {
		for n, until := range nodes {
			if now.After(until) {
				delete(nodes, n)
			}
		}
		if len(nodes) == 0 {
			delete(e.refused, id)
		}
	}
	for i := range list {
		q := &list[i]
		// A definition that has been disabled is not given out any more.
		if _, ok := e.defs[q.stage.Workload+"@"+q.stage.Version]; !ok {
			continue
		}
		q.schedulerT.RefusedBy = sortedKeys(e.refused[q.TaskID])
		byID[q.TaskID] = q
		tasks = append(tasks, q.schedulerT)
	}
	e.mu.Unlock()
	plan := scheduler.Schedule(now, tasks, e.schedulerNodes())
	for _, a := range plan.Assignments {
		if err := e.assign(ctx, byID[a.TaskID], a.NodeID); err != nil {
			return err
		}
	}
	if len(plan.Assignments) > 0 {
		e.Publish("jobs", "queue", "nodes")
	}
	return nil
}

func (e *Engine) assign(ctx context.Context, q *queued, nodeID string) error {
	_, signed, ok := e.definition(q.stage.Workload, q.stage.Version)
	if !ok {
		return nil
	}
	var input []byte
	var attempt int
	id := newLeaseID()
	timeout := time.Duration(q.stage.TimeoutSeconds) * time.Second
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		// The job first, as everywhere: a cancellation at the same moment waits or wins, and never half.
		if _, err := tx.Exec(ctx, `select 1 from jobs where id = $1 for update`, q.JobID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `update tasks t set status = 'leased', lease_id = $2, attempt_count = attempt_count + 1 where id = $1 and status = 'queued'
			returning attempt_count, coalesce(input, (select input from job_items i where i.job_id = t.job_id and i.item_index = t.item_index))`, q.TaskID, id).Scan(&attempt, &input)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into attempts (id, task_id, job_id, node_id, number, workload, status, memory_mb, lease_expires_at, deadline_at)
			values ($1, $2, $3, $4, $5, $6, 'leased', $7, now() + $8, now() + $9)`,
			id, q.TaskID, q.JobID, nodeID, attempt, q.stage.Workload+"@"+q.stage.Version, q.stage.Requirements.MemoryMB, e.cfg.Lease, timeout+graceAfter); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `update jobs set status = 'running', started_at = coalesce(started_at, now()) where id = $1 and status in ('queued', 'running')`, q.JobID)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // cancelled a moment ago
	}
	if err != nil {
		return err
	}
	e.mu.Lock()
	n := e.nodes[nodeID]
	sent := n != nil && n.session != nil
	if sent {
		e.leases[id] = &lease{id, q.TaskID, q.JobID, nodeID, q.stage.Requirements.MemoryMB}
		sent = n.session.send(&nodev1.ControllerMessage{Message: &nodev1.ControllerMessage_Assignment{Assignment: &nodev1.Assignment{
			LeaseId: id, TaskId: q.TaskID, JobId: q.JobID, InputJson: input, ParamsJson: toJSON(q.stage.Params),
			Definition: &nodev1.SignedDefinition{DefinitionJson: signed.Definition, Signature: signed.Signature},
			Model:      q.stage.Requirements.Model, Classification: q.Class, AllowExternalProviders: q.External,
			TimeoutSeconds: uint32(q.stage.TimeoutSeconds), MemoryMb: uint32(q.stage.Requirements.MemoryMB),
			NeedsGpu: q.stage.Requirements.NeedsGPU, Attempt: uint32(attempt),
		}}})
	}
	e.mu.Unlock()
	if !sent {
		_, err := e.finish(ctx, "", id, outcome{status: "released", code: "node_gone"})
		return err
	}
	return nil
}

// schedulerNodes gives the scheduler's view of the nodes that are connected.
func (e *Engine) schedulerNodes() []scheduler.Node {
	e.mu.Lock()
	defer e.mu.Unlock()
	running := map[string][2]int{}
	for _, l := range e.leases {
		r := running[l.NodeID]
		running[l.NodeID] = [2]int{r[0] + 1, r[1] + l.MemoryMB}
	}
	out := make([]scheduler.Node, 0, len(e.nodes))
	for _, id := range sortedKeys(e.nodes) {
		n := e.nodes[id]
		if n.session == nil {
			continue
		}
		v := n.view()
		v.RunningTasks, v.FreeMemoryMB = running[id][0], v.FreeMemoryMB-running[id][1]
		// What the machine really has left counts too, except for the memory that our own tasks use already.
		v.FreeMemoryMB = min(v.FreeMemoryMB, int(n.status.GetMemoryAvailableMb())+int(n.status.GetTaskMemoryMb())-running[id][1])
		out = append(out, v)
	}
	return out
}

// view turns the reports of a node into what the scheduler needs. The caller holds the lock.
func (n *nodeState) view() scheduler.Node {
	v := scheduler.Node{
		ID: n.id, Online: true, Accepting: n.status.GetAccepting() && !n.policy.Paused && !n.policy.EmergencyStop, Critical: n.status.GetHealth() == "critical",
		Labels: n.labels, Handlers: map[string]bool{}, AllowedCategories: n.limits.GetAllowedCategories(),
		MaxClassification: n.limits.GetMaxClassification(), HasGPU: len(n.caps.GetGpus()) > 0 && n.limits.GetAllowGpu(),
		MaxTasks: int(n.limits.GetMaxConcurrentTasks()), FreeMemoryMB: int(n.limits.GetMaxMemoryMb()),
		CPUPercent: n.status.GetCpuPercent(), LatencyMS: n.status.GetLatencyMs(),
	}
	// The node applies the policy itself. The controller checks its own part again, so that restricted data cannot go to
	// a node that reports something wrong.
	if p := n.policy.classification(); !scheduler.Permits(p, v.MaxClassification) {
		v.MaxClassification = p
	}
	if len(n.policy.AllowedCategories) > 0 {
		if len(v.AllowedCategories) == 0 {
			v.AllowedCategories = n.policy.AllowedCategories
		} else {
			both := slices.DeleteFunc(slices.Clone(v.AllowedCategories), func(c string) bool { return !slices.Contains(n.policy.AllowedCategories, c) })
			if len(both) == 0 {
				both = []string{"-"} // nothing in common: no category fits
			}
			v.AllowedCategories = both
		}
	}
	for _, h := range n.caps.GetHandlers() {
		v.Handlers[h.GetName()+"@"+h.GetVersion()] = true
	}
	for _, r := range n.caps.GetRuntimes() {
		p := scheduler.Provider{External: r.GetExternal(), Healthy: r.GetHealthy(), MaxClassification: r.GetMaxClassification(), Models: map[string][]string{}}
		for _, m := range r.GetModels() {
			p.Models[m.GetName()] = m.GetCapabilities()
		}
		v.Providers = append(v.Providers, p)
	}
	cut := time.Now().Add(-10 * time.Minute)
	n.failures = slices.DeleteFunc(n.failures, func(t time.Time) bool { return t.Before(cut) })
	v.RecentFailures = len(n.failures)
	return v
}

func (e *Engine) nodeFailed(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n := e.nodes[id]; n != nil && len(n.failures) < 100 {
		n.failures = append(n.failures, time.Now())
	}
}

// cleanup removes what the settings say is old.
func (e *Engine) cleanup(ctx context.Context) {
	type step struct {
		sql string
		arg any
	}
	steps := []step{
		{`delete from node_metrics where at < now() - make_interval(days => $1)`, e.cfg.MetricsDays},
		{`delete from sessions where expires_at < now() - make_interval(days => $1)`, 0},
		{`delete from notifications where created_at < now() - make_interval(days => $1)`, 90},
		{`update enrollments set status = 'rejected', decided_by = 'system', decided_at = now() where status = 'pending' and created_at < now() - make_interval(days => $1)`, 7},
	}
	if e.cfg.HistoryDays > 0 {
		steps = append(steps, step{`delete from jobs where finished_at < now() - make_interval(days => $1)`, e.cfg.HistoryDays})
	}
	for _, s := range steps {
		if _, err := e.db.Exec(ctx, s.sql, s.arg); err != nil && ctx.Err() == nil {
			e.log.Error("cleanup", "error", err)
		}
	}
}
