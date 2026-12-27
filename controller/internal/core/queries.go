package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/JSP-IT/distributed-ai-framework/scheduler"
)

// levels are the classifications that the principal may read.
func (p *Principal) levels() []string {
	var out []string
	for _, c := range scheduler.Classifications() {
		if scheduler.Permits(p.MaxClassification, c) {
			out = append(out, c)
		}
	}
	return out
}

func query[T any](ctx context.Context, e *Engine, sql string, args ...any) ([]T, error) {
	rows, err := e.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

// Overview is the first page of the console.
type Overview struct {
	Nodes struct {
		Total     int `json:"total"`
		Online    int `json:"online"`
		Accepting int `json:"accepting"`
	} `json:"nodes"`
	Resources struct {
		CPUCores          int     `json:"cpuCores"`
		CPUPercent        float64 `json:"cpuPercent"`
		MemoryTotalMB     int     `json:"memoryTotalMb"`
		MemoryAvailableMB int     `json:"memoryAvailableMb"`
		GPUs              int     `json:"gpus"`
		GPUMemoryMB       int     `json:"gpuMemoryMb"`
		Slots             int     `json:"slots"`
		RunningTasks      int     `json:"runningTasks"`
	} `json:"resources"`
	Tasks struct {
		Queued  int `json:"queued"`
		Blocked int `json:"blocked"`
		Running int `json:"running"`
	} `json:"tasks"`
	Jobs struct {
		Open      int `json:"open"`
		Succeeded int `json:"succeeded"` // last 24 hours
		Partial   int `json:"partial"`
		Failed    int `json:"failed"`
	} `json:"jobs"`
	OpenNotifications  int `json:"openNotifications"`
	PendingEnrollments int `json:"pendingEnrollments"`
}

// Overview counts everything once.
func (e *Engine) Overview(ctx context.Context) (*Overview, error) {
	var o Overview
	err := e.db.QueryRow(ctx, `select
		(select count(*)::int from nodes where status = 'active'),
		(select count(*)::int from tasks where status = 'queued'), (select count(*)::int from tasks where status = 'blocked'),
		(select count(*)::int from tasks where status in ('leased', 'running')),
		(select count(*)::int from jobs where status in ('queued', 'running')),
		(select count(*)::int from jobs where status = 'succeeded' and finished_at > now() - interval '24 hours'),
		(select count(*)::int from jobs where status = 'partial' and finished_at > now() - interval '24 hours'),
		(select count(*)::int from jobs where status = 'failed' and finished_at > now() - interval '24 hours'),
		(select count(*)::int from notifications where acknowledged_at is null),
		(select count(*)::int from enrollments where status = 'pending')`).
		Scan(&o.Nodes.Total, &o.Tasks.Queued, &o.Tasks.Blocked, &o.Tasks.Running, &o.Jobs.Open, &o.Jobs.Succeeded, &o.Jobs.Partial, &o.Jobs.Failed, &o.OpenNotifications, &o.PendingEnrollments)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	r := &o.Resources
	var used float64
	for _, n := range e.nodes {
		if n.session == nil {
			continue
		}
		o.Nodes.Online++
		v := n.view()
		if v.Accepting {
			o.Nodes.Accepting++
			r.Slots += v.MaxTasks
		}
		cores := int(n.caps.GetCpu().GetLogicalCores())
		r.CPUCores += cores
		used += n.status.GetCpuPercent() * float64(cores)
		r.MemoryTotalMB += int(n.caps.GetMemoryTotalMb())
		r.MemoryAvailableMB += int(n.status.GetMemoryAvailableMb())
		r.GPUs += len(n.caps.GetGpus())
		for _, g := range n.caps.GetGpus() {
			r.GPUMemoryMB += int(g.GetMemoryMb())
		}
	}
	if r.CPUCores > 0 {
		r.CPUPercent = used / float64(r.CPUCores)
	}
	r.RunningTasks = o.Tasks.Running
	return &o, nil
}

// Node is a node with everything that is known of it.
type Node struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Status               string          `json:"status"`
	Labels               json.RawMessage `json:"labels"`
	Policy               json.RawMessage `json:"policy"`
	Capabilities         json.RawMessage `json:"capabilities"`
	Limits               json.RawMessage `json:"limits"`
	NodeStatus           json.RawMessage `json:"nodeStatus"`
	ConsentBy            string          `json:"consentBy"`
	ApprovedBy           string          `json:"approvedBy"`
	EnrolledAt           time.Time       `json:"enrolledAt"`
	LastSeenAt           *time.Time      `json:"lastSeenAt"`
	RevokedAt            *time.Time      `json:"revokedAt"`
	CertificateExpiresAt *time.Time      `json:"certificateExpiresAt"`
	RunningTasks         int             `json:"runningTasks"`
	Connected            bool            `json:"connected"`
}

const nodeQuery = `select n.id, n.name, n.status, n.labels, n.policy, n.capabilities, n.limits, n.node_status, n.consent_by, n.approved_by, n.enrolled_at, n.last_seen_at, n.revoked_at,
	(select max(c.not_after) from node_certificates c where c.node_id = n.id and c.status in ('issued', 'active')),
	(select count(*)::int from attempts a where a.node_id = n.id and a.status in ('leased', 'running')), false from nodes n`

func (e *Engine) markConnected(list []Node) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range list {
		n := e.nodes[list[i].ID]
		list[i].Connected = n != nil && n.session != nil
	}
}

// Nodes lists the nodes; revoked ones only when asked.
func (e *Engine) Nodes(ctx context.Context, revoked bool) ([]Node, error) {
	list, err := query[Node](ctx, e, nodeQuery+` where $1 or n.status = 'active' order by n.status, lower(n.name)`, revoked)
	e.markConnected(list)
	return list, err
}

// Node finds one node.
func (e *Engine) Node(ctx context.Context, id string) (*Node, error) {
	list, err := query[Node](ctx, e, nodeQuery+` where n.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, notFound("node")
	}
	e.markConnected(list)
	return &list[0], nil
}

// Metric is one point of the history.
type Metric struct {
	At            time.Time `json:"at"`
	CPUPercent    float64   `json:"cpuPercent"`
	MemoryUsedMB  float64   `json:"memoryUsedMb"`
	MemoryTotalMB float64   `json:"memoryTotalMb"`
	GPUPercent    float64   `json:"gpuPercent"`
	LatencyMS     float64   `json:"latencyMs"`
	TemperatureC  *float64  `json:"temperatureC"`
	RunningTasks  float64   `json:"runningTasks"`
	Nodes         int       `json:"nodes"`
}

// Metrics gives at most about 120 points for a node, or for the whole cluster without an id. In the cluster, the
// processor is an average and the memory and tasks are sums.
func (e *Engine) Metrics(ctx context.Context, nodeID string, hours int) ([]Metric, error) {
	if hours < 1 || hours > 24*90 {
		return nil, invalid("hours must be from 1 to 2160")
	}
	step := max(metricEvery, time.Duration(hours)*time.Hour/120)
	return query[Metric](ctx, e, `with per_node as (
			select date_bin($1, at, 'epoch') as slot, node_id, avg(cpu_percent) cpu, avg(memory_used_mb) used, avg(memory_total_mb) total, avg(gpu_percent) gpu, avg(latency_ms) latency,
				max(temperature_c)::float8 temperature, avg(running_tasks) tasks
			from node_metrics where at > now() - make_interval(hours => $2) and ($3 = '' or node_id::text = $3) group by 1, 2)
		select slot, avg(cpu)::float8, sum(used)::float8, sum(total)::float8, avg(gpu)::float8, avg(latency)::float8, max(temperature), sum(tasks)::float8, count(*)::int from per_node group by slot order by slot`,
		step, hours, nodeID)
}

// ModelInfo is a model with the nodes that have it now.
type ModelInfo struct {
	Name         string      `json:"name"`
	Capabilities []string    `json:"capabilities"`
	SizeMB       uint32      `json:"sizeMb"`
	Places       []ModelHome `json:"places"`
}

// ModelHome is a provider on a node.
type ModelHome struct {
	NodeID            string `json:"nodeId"`
	NodeName          string `json:"nodeName"`
	Provider          string `json:"provider"`
	Type              string `json:"type"`
	External          bool   `json:"external"`
	Healthy           bool   `json:"healthy"`
	MaxClassification string `json:"maxClassification"`
}

// Models lists the models of the connected nodes.
func (e *Engine) Models() []ModelInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	byName := map[string]*ModelInfo{}
	for _, id := range sortedKeys(e.nodes) {
		n := e.nodes[id]
		if n.session == nil {
			continue
		}
		for _, r := range n.caps.GetRuntimes() {
			for _, m := range r.GetModels() {
				info := byName[m.GetName()]
				if info == nil {
					info = &ModelInfo{Name: m.GetName(), Capabilities: []string{}}
					byName[m.GetName()] = info
				}
				for _, c := range m.GetCapabilities() {
					if !slices.Contains(info.Capabilities, c) {
						info.Capabilities = append(info.Capabilities, c)
					}
				}
				info.SizeMB = max(info.SizeMB, m.GetSizeMb())
				info.Places = append(info.Places, ModelHome{n.id, n.name, r.GetId(), r.GetType(), r.GetExternal(), r.GetHealthy(), r.GetMaxClassification()})
			}
		}
	}
	out := []ModelInfo{}
	for _, k := range sortedKeys(byName) {
		out = append(out, *byName[k])
	}
	return out
}

// Job is a job without its inputs.
type Job struct {
	ID                     string          `json:"id"`
	Name                   string          `json:"name"`
	Mode                   string          `json:"mode"`
	Status                 string          `json:"status"`
	Priority               int             `json:"priority"`
	Classification         string          `json:"classification"`
	AllowExternalProviders bool            `json:"allowExternalProviders"`
	DiscardInputs          bool            `json:"discardInputs"`
	SubmittedBy            string          `json:"submittedBy"`
	ItemCount              int             `json:"itemCount"`
	Stages                 json.RawMessage `json:"stages"`
	Summary                json.RawMessage `json:"summary"`
	CreatedAt              time.Time       `json:"createdAt"`
	StartedAt              *time.Time      `json:"startedAt"`
	FinishedAt             *time.Time      `json:"finishedAt"`
	// Counts has the number of tasks by stage and status.
	Counts json.RawMessage `json:"counts"`
}

const jobQuery = `select j.id, j.name, j.mode, j.status, j.priority, j.classification, j.allow_external, j.discard_inputs, j.submitted_by, j.item_count, j.spec, j.summary, j.created_at, j.started_at, j.finished_at,
	(select coalesce(jsonb_object_agg(stage, by_status), '{}') from (select stage, jsonb_object_agg(status, n) as by_status from
		(select stage, status, count(*) n from tasks t where t.job_id = j.id group by 1, 2) x group by stage) y) from jobs j`

// Jobs lists jobs, newest first. Continue a list with the id of its last job.
func (e *Engine) Jobs(ctx context.Context, p *Principal, status, search, after string, limit int) ([]Job, error) {
	return query[Job](ctx, e, jobQuery+` where j.classification = any($1) and ($2 = '' or j.status = any(string_to_array($2, ','))) and ($3 = '' or j.name ilike '%' || $3 || '%')
		and ($4 = '' or j.id < (select id from jobs where id::text = $4)) order by j.id desc limit $5`,
		p.levels(), status, strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search), after, limit)
}

// Job finds one job.
func (e *Engine) Job(ctx context.Context, p *Principal, id string) (*Job, error) {
	list, err := query[Job](ctx, e, jobQuery+` where j.id::text = $1 and j.classification = any($2)`, id, p.levels())
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, notFound("job")
	}
	return &list[0], nil
}

// Task is a task in a list.
type Task struct {
	ID           string     `json:"id"`
	Stage        string     `json:"stage"`
	ItemIndex    *int       `json:"itemIndex"`
	ItemID       *string    `json:"itemId"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	NodeID       *string    `json:"nodeId"`
	NodeName     *string    `json:"nodeName"`
	ErrorCode    string     `json:"errorCode"`
	ErrorMessage string     `json:"errorMessage"`
	QueuedAt     time.Time  `json:"queuedAt"`
	FinishedAt   *time.Time `json:"finishedAt"`
}

const taskQuery = `select t.id, t.stage, t.item_index, i.item_id, t.status, t.attempt_count, a.node_id, n.name, t.error_code, t.error_message, t.queued_at, t.finished_at
	from tasks t left join job_items i on i.job_id = t.job_id and i.item_index = t.item_index
	left join lateral (select node_id from attempts a where a.task_id = t.id and a.status in ('leased', 'running', 'succeeded', 'failed') order by number desc limit 1) a on true
	left join nodes n on n.id = a.node_id`

// Tasks lists the tasks of a job in the order of its items.
func (e *Engine) Tasks(ctx context.Context, p *Principal, jobID, stage, status string, limit, offset int) ([]Task, error) {
	if _, err := e.Job(ctx, p, jobID); err != nil {
		return nil, err
	}
	return query[Task](ctx, e, taskQuery+` where t.job_id = $1 and ($2 = '' or t.stage = $2) and ($3 = '' or t.status = any(string_to_array($3, ',')))
		order by t.item_index nulls last, t.id limit $4 offset $5`, jobID, stage, status, limit, offset)
}

// Attempt is one time that a node had a task.
type Attempt struct {
	ID           string          `json:"id"`
	TaskID       string          `json:"taskId"`
	JobID        string          `json:"jobId"`
	JobName      string          `json:"jobName"`
	NodeID       string          `json:"nodeId"`
	NodeName     string          `json:"nodeName"`
	Number       int             `json:"number"`
	Workload     string          `json:"workload"`
	Status       string          `json:"status"`
	LeasedAt     time.Time       `json:"leasedAt"`
	StartedAt    *time.Time      `json:"startedAt"`
	FinishedAt   *time.Time      `json:"finishedAt"`
	ErrorCode    string          `json:"errorCode"`
	ErrorMessage string          `json:"errorMessage"`
	Metrics      json.RawMessage `json:"metrics"`
}

const attemptQuery = `select a.id, a.task_id, a.job_id, j.name, a.node_id, n.name, a.number, a.workload, a.status, a.leased_at, a.started_at, a.finished_at, a.error_code, a.error_message, a.metrics
	from attempts a join jobs j on j.id = a.job_id join nodes n on n.id = a.node_id where j.classification = any($1)`

// Attempts is the execution history, newest first.
func (e *Engine) Attempts(ctx context.Context, p *Principal, nodeID, status string, before *time.Time, limit int) ([]Attempt, error) {
	return query[Attempt](ctx, e, attemptQuery+` and ($2 = '' or a.node_id::text = $2) and ($3 = '' or a.status = any(string_to_array($3, ','))) and ($4::timestamptz is null or a.leased_at < $4)
		order by a.leased_at desc limit $5`, p.levels(), nodeID, status, before, limit)
}

// TaskDetail has the data of a task and its whole history.
type TaskDetail struct {
	Task
	JobID   string                      `json:"jobId"`
	Input   json.RawMessage             `json:"input"`
	Result  json.RawMessage             `json:"result"`
	History []Attempt                   `json:"history"`
	Waiting map[string]scheduler.Reason `json:"waiting"` // for a task in the queue: node name -> why not
}

// TaskDetail finds one task.
func (e *Engine) TaskDetail(ctx context.Context, p *Principal, id string) (*TaskDetail, error) {
	var d TaskDetail
	err := e.db.QueryRow(ctx, `select t.job_id, coalesce(t.input, i.input), t.result from tasks t join jobs j on j.id = t.job_id
		left join job_items i on i.job_id = t.job_id and i.item_index = t.item_index where t.id::text = $1 and j.classification = any($2)`, id, p.levels()).Scan(&d.JobID, &d.Input, &d.Result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("task")
	} else if err != nil {
		return nil, err
	}
	list, err := query[Task](ctx, e, taskQuery+` where t.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, notFound("task")
	}
	d.Task = list[0]
	if d.History, err = query[Attempt](ctx, e, attemptQuery+` and a.task_id = $2 order by a.number`, p.levels(), id); err != nil {
		return nil, err
	}
	if d.Status == "queued" {
		q, err := e.queuedTasks(ctx, p, `and t.id = $2`, id)
		if err != nil {
			return nil, err
		}
		if len(q) == 1 {
			d.Waiting = map[string]scheduler.Reason{}
			names := e.nodeNames()
			for _, n := range e.schedulerNodes() {
				if r := scheduler.Check(&q[0].schedulerT, &n); r != "" {
					d.Waiting[names[n.ID]] = r
				}
			}
		}
	}
	return &d, nil
}

func (e *Engine) nodeNames() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	names := map[string]string{}
	for id, n := range e.nodes {
		names[id] = n.name
	}
	return names
}

func (e *Engine) queuedTasks(ctx context.Context, p *Principal, where string, args ...any) ([]queued, error) {
	rows, err := e.db.Query(ctx, `select `+queuedColumns+` from tasks t join jobs j on j.id = t.job_id where t.status = 'queued' and j.classification = any($1) `+where,
		append([]any{p.levels()}, args...)...)
	if err != nil {
		return nil, err
	}
	list, err := collectQueued(rows)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range list {
		list[i].schedulerT.RefusedBy = sortedKeys(e.refused[list[i].TaskID])
	}
	return list, nil
}

// QueueEntry is a waiting group: the tasks of one stage of a job, with the reasons why its first task still waits.
type QueueEntry struct {
	JobID    string                   `json:"jobId"`
	JobName  string                   `json:"jobName"`
	Stage    string                   `json:"stage"`
	Workload string                   `json:"workload"`
	Priority int                      `json:"priority"`
	Waiting  int                      `json:"waiting"`
	Oldest   time.Time                `json:"oldest"`
	Reasons  map[scheduler.Reason]int `json:"reasons"` // how many connected nodes have each reason
	Nodes    int                      `json:"nodes"`   // connected nodes
}

// Queue explains the queue.
func (e *Engine) Queue(ctx context.Context, p *Principal) ([]QueueEntry, error) {
	type row struct {
		JobID, JobName, Stage string
		Priority, Waiting     int
		Oldest                time.Time
		First                 string
	}
	list, err := query[row](ctx, e, `select t.job_id, j.name, t.stage, j.priority, count(*)::int, min(t.queued_at), (array_agg(t.id order by t.queued_at, t.item_index))[1]
		from tasks t join jobs j on j.id = t.job_id where t.status = 'queued' and j.classification = any($1) group by 1, 2, 3, 4
		order by j.priority + extract(epoch from now() - min(t.queued_at)) / 300 desc limit 200`, p.levels())
	if err != nil {
		return nil, err
	}
	var first []string
	for _, r := range list {
		first = append(first, r.First)
	}
	tasks, err := e.queuedTasks(ctx, p, `and t.id = any($2::uuid[])`, first)
	if err != nil {
		return nil, err
	}
	byID := map[string]*queued{}
	for i := range tasks {
		byID[tasks[i].TaskID] = &tasks[i]
	}
	nodes := e.schedulerNodes()
	out := []QueueEntry{}
	for _, r := range list {
		q := QueueEntry{JobID: r.JobID, JobName: r.JobName, Stage: r.Stage, Priority: r.Priority, Waiting: r.Waiting, Oldest: r.Oldest, Reasons: map[scheduler.Reason]int{}, Nodes: len(nodes)}
		if t := byID[r.First]; t != nil {
			q.Workload = t.stage.Workload + "@" + t.stage.Version
			for i := range nodes {
				if reason := scheduler.Check(&t.schedulerT, &nodes[i]); reason != "" {
					q.Reasons[reason]++
				}
			}
		}
		out = append(out, q)
	}
	return out, nil
}

// Result is the result of one item, or of the whole job for a stage that runs once.
type Result struct {
	ItemIndex    *int            `json:"itemIndex"`
	ItemID       *string         `json:"itemId"`
	Stage        string          `json:"stage"`
	Status       string          `json:"status"`
	Result       json.RawMessage `json:"result"`
	ErrorCode    string          `json:"errorCode"`
	ErrorMessage string          `json:"errorMessage"`
	NodeName     *string         `json:"nodeName"`
	Provider     *string         `json:"provider"`
	Model        *string         `json:"model"`
	Mock         bool            `json:"mock"`
}

// Results is the aggregated outcome of a job.
type Results struct {
	JobID    string          `json:"jobId"`
	Status   string          `json:"status"`
	Complete bool            `json:"complete"` // false: more will come
	Stages   []string        `json:"stages"`
	Summary  json.RawMessage `json:"summary"`
	Items    []Result        `json:"items"`
	Next     *int            `json:"nextOffset"`
}

// Results gives the results in the order of the items. Without a stage it gives the last stages, the ones that no other
// stage uses.
func (e *Engine) Results(ctx context.Context, p *Principal, jobID, stage string, limit, offset int) (*Results, error) {
	j, err := e.Job(ctx, p, jobID)
	if err != nil {
		return nil, err
	}
	var stages []Stage
	if err := json.Unmarshal(j.Stages, &stages); err != nil {
		return nil, err
	}
	want := []string{}
	if stage != "" {
		if stageByName(stages, stage) == nil {
			return nil, notFound("stage")
		}
		want = append(want, stage)
	} else {
		for _, s := range stages {
			if !slices.ContainsFunc(stages, func(o Stage) bool { return slices.Contains(o.DependsOn, s.Name) }) {
				want = append(want, s.Name)
			}
		}
	}
	r := &Results{JobID: j.ID, Status: j.Status, Complete: j.Status != "queued" && j.Status != "running", Stages: want, Summary: j.Summary}
	r.Items, err = query[Result](ctx, e, `select t.item_index, i.item_id, t.stage, t.status, t.result, t.error_code, t.error_message, n.name, a.metrics->>'provider', a.metrics->>'model', coalesce((a.metrics->>'mock')::bool, false)
		from tasks t left join job_items i on i.job_id = t.job_id and i.item_index = t.item_index
		left join lateral (select node_id, metrics from attempts a where a.task_id = t.id and a.status = 'succeeded' limit 1) a on true left join nodes n on n.id = a.node_id
		where t.job_id = $1 and t.stage = any($2) order by array_position($2, t.stage), t.item_index limit $3 offset $4`, jobID, want, limit+1, offset)
	if len(r.Items) > limit {
		r.Items = r.Items[:limit]
		next := offset + limit
		r.Next = &next
	}
	return r, err
}

// Stats is the performance page.
type Stats struct {
	Throughput []ThroughputPoint `json:"throughput"`
	Workloads  []WorkloadStats   `json:"workloads"`
	Nodes      []NodeStats       `json:"nodes"`
}

// ThroughputPoint counts the attempts that ended in a time slot.
type ThroughputPoint struct {
	At        time.Time `json:"at"`
	Succeeded int       `json:"succeeded"`
	Failed    int       `json:"failed"`
	Lost      int       `json:"lost"`
}

// WorkloadStats tells how long a workload takes.
type WorkloadStats struct {
	Workload     string  `json:"workload"`
	Succeeded    int     `json:"succeeded"`
	Failed       int     `json:"failed"`
	AverageMS    float64 `json:"averageMs"`
	P95MS        float64 `json:"p95Ms"`
	WaitMS       float64 `json:"waitMs"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
}

// NodeStats tells what a node has done.
type NodeStats struct {
	NodeID    string  `json:"nodeId"`
	NodeName  string  `json:"nodeName"`
	Succeeded int     `json:"succeeded"`
	Failed    int     `json:"failed"`
	Lost      int     `json:"lost"`
	AverageMS float64 `json:"averageMs"`
	BusyMS    float64 `json:"busyMs"`
}

// Stats counts the last hours.
func (e *Engine) Stats(ctx context.Context, hours int) (*Stats, error) {
	if hours < 1 || hours > 24*90 {
		return nil, invalid("hours must be from 1 to 2160")
	}
	step := max(time.Minute, time.Duration(hours)*time.Hour/48)
	var s Stats
	var err error
	s.Throughput, err = query[ThroughputPoint](ctx, e, `select slot, count(*) filter (where a.status = 'succeeded')::int, count(*) filter (where a.status in ('failed', 'timed_out'))::int, count(*) filter (where a.status = 'lost')::int
		from generate_series(date_bin($1, now() - make_interval(hours => $2), 'epoch'), now(), $1) slot left join attempts a on a.finished_at >= slot and a.finished_at < slot + $1 group by slot order by slot`, step, hours)
	if err != nil {
		return nil, err
	}
	s.Workloads, err = query[WorkloadStats](ctx, e, `select a.workload, count(*) filter (where a.status = 'succeeded')::int, count(*) filter (where a.status in ('failed', 'timed_out'))::int,
		coalesce(avg((a.metrics->>'durationMs')::float8) filter (where a.status = 'succeeded'), 0),
		coalesce(percentile_cont(0.95) within group (order by (a.metrics->>'durationMs')::float8) filter (where a.status = 'succeeded'), 0),
		coalesce(avg(extract(epoch from a.leased_at - t.queued_at) * 1000) filter (where a.number = 1), 0)::float8,
		coalesce(sum((a.metrics->>'inputTokens')::numeric), 0)::bigint, coalesce(sum((a.metrics->>'outputTokens')::numeric), 0)::bigint
		from attempts a join tasks t on t.id = a.task_id where a.finished_at > now() - make_interval(hours => $1) group by 1 order by 2 desc`, hours)
	if err != nil {
		return nil, err
	}
	s.Nodes, err = query[NodeStats](ctx, e, `select n.id, n.name, count(*) filter (where a.status = 'succeeded')::int, count(*) filter (where a.status in ('failed', 'timed_out'))::int, count(*) filter (where a.status = 'lost')::int,
		coalesce(avg((a.metrics->>'durationMs')::float8) filter (where a.status = 'succeeded'), 0), coalesce(sum((a.metrics->>'durationMs')::float8), 0)
		from attempts a join nodes n on n.id = a.node_id where a.finished_at > now() - make_interval(hours => $1) group by 1, 2 order by 3 desc`, hours)
	return &s, err
}

// Notification is something that a person should know.
type Notification struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	Severity       string          `json:"severity"`
	Params         json.RawMessage `json:"params"`
	NodeID         *string         `json:"nodeId"`
	JobID          *string         `json:"jobId"`
	CreatedAt      time.Time       `json:"createdAt"`
	AcknowledgedBy string          `json:"acknowledgedBy"`
	AcknowledgedAt *time.Time      `json:"acknowledgedAt"`
}

// Notifications lists them, newest first.
func (e *Engine) Notifications(ctx context.Context, p *Principal, open bool, limit int) ([]Notification, error) {
	return query[Notification](ctx, e, `select n.id, n.kind, n.severity, n.params, n.node_id, n.job_id, n.created_at, n.acknowledged_by, n.acknowledged_at from notifications n
		left join jobs j on j.id = n.job_id where (j.id is null or j.classification = any($1)) and (not $2 or n.acknowledged_at is null) order by n.id desc limit $3`, p.levels(), open, limit)
}

// Acknowledge marks one notification, or all of them with an empty id.
func (e *Engine) Acknowledge(ctx context.Context, a Actor, id string) error {
	tag, err := e.db.Exec(ctx, `update notifications set acknowledged_at = now(), acknowledged_by = $2 where acknowledged_at is null and ($1 = '' or id::text = $1)`, id, a.Name)
	if err != nil {
		return err
	}
	if id != "" && tag.RowsAffected() == 0 {
		return notFound("open notification")
	}
	e.Publish("notifications")
	return nil
}

// AuditEntry is a line of the audit log.
type AuditEntry struct {
	ID      string          `json:"id"`
	At      time.Time       `json:"at"`
	Actor   string          `json:"actor"`
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	Detail  json.RawMessage `json:"detail"`
	Address string          `json:"address"`
}

// AuditLog lists it, newest first. Continue with the id of the last line. The line of a job that the principal may not
// see stays, because a log with silent gaps misleads, but it does not tell the job's name or classification.
func (e *Engine) AuditLog(ctx context.Context, p *Principal, action, after string, limit int) ([]AuditEntry, error) {
	return query[AuditEntry](ctx, e, `select id, at, actor, action, target,
		case when action = 'job.submit' and not coalesce(detail->>'classification' = any($4), false) then '{"withheld": true}'::jsonb else detail end, address from audit_log
		where ($1 = '' or starts_with(action, $1)) and ($2 = '' or id < (select id from audit_log where id::text = $2)) order by id desc limit $3`, action, after, limit, p.levels())
}
