package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

// Limits of one job.
const (
	MaxItems  = 10_000
	MaxTasks  = 50_000
	MaxStages = 20
	maxInput  = 8 << 20
	maxResult = 12 << 20
	maxLosses = 5 // a task that has lost this many nodes is probably the reason
)

// Item is one piece of work.
type Item struct {
	ID    string          `json:"id"`
	Input json.RawMessage `json:"input"`
}

// Requirements choose the nodes of a stage.
type Requirements struct {
	Model    string            `json:"model,omitempty"`
	NeedsGPU bool              `json:"needsGpu,omitempty"`
	MemoryMB int               `json:"memoryMb,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	NodeIDs  []string          `json:"nodeIds,omitempty"`
}

// Stage is one kind of work in a job. In a batch job there is one stage, called main.
type Stage struct {
	Name         string         `json:"name"`
	Workload     string         `json:"workload"`
	Version      string         `json:"version"`
	Params       map[string]any `json:"params,omitempty"`
	Requirements Requirements   `json:"requirements"`
	DependsOn    []string       `json:"dependsOn,omitempty"`
	// Scope is item (a task for each item) or job (one task that sees all of them).
	Scope string `json:"scope"`
	// Input is a template with references; see resolve.
	Input any `json:"input,omitempty"`
	// AllowFailedDependencies runs the stage also when a dependency has failed; its result is then null.
	AllowFailedDependencies bool `json:"allowFailedDependencies,omitempty"`
	TimeoutSeconds          int  `json:"timeoutSeconds,omitempty"`
	MaxAttempts             int  `json:"maxAttempts,omitempty"`

	// Filled at submission from the definition, so that a job never changes under way.
	Handler    string `json:"handler"`
	Category   string `json:"category"`
	Capability string `json:"capability"`
}

// NewJob is a request to run something.
type NewJob struct {
	Name                   string  `json:"name"`
	Mode                   string  `json:"mode"`
	Priority               *int    `json:"priority"`
	Classification         string  `json:"classification"`
	AllowExternalProviders bool    `json:"allowExternalProviders"`
	DiscardInputs          bool    `json:"discardInputs"`
	Items                  []Item  `json:"items"`
	Stages                 []Stage `json:"stages"`

	// The short form of a batch job, instead of stages.
	Workload       string         `json:"workload"`
	Version        string         `json:"version"`
	Params         map[string]any `json:"params"`
	Requirements   Requirements   `json:"requirements"`
	TimeoutSeconds int            `json:"timeoutSeconds"`
	MaxAttempts    int            `json:"maxAttempts"`
}

var stageRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// prepare checks the job and fills in the fixed versions and defaults.
func (e *Engine) prepare(n *NewJob) error {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" || len(n.Name) > 200 {
		return invalid("name must have from 1 to 200 characters")
	}
	if n.Mode == "" {
		n.Mode = "batch"
	}
	switch n.Mode {
	case "batch":
		if len(n.Stages) > 0 {
			return invalid("a batch job has a workload instead of stages; use mode pipeline for stages")
		}
		n.Stages = []Stage{{Name: "main", Workload: n.Workload, Version: n.Version, Params: n.Params, Requirements: n.Requirements,
			TimeoutSeconds: n.TimeoutSeconds, MaxAttempts: n.MaxAttempts}}
	case "pipeline":
		if n.Workload != "" || n.Version != "" || n.Params != nil || n.TimeoutSeconds != 0 || n.MaxAttempts != 0 {
			return invalid("in a pipeline the workload, its parameters and limits belong to the stages")
		}
		if len(n.Stages) == 0 || len(n.Stages) > MaxStages {
			return invalid("a pipeline has from 1 to %d stages", MaxStages)
		}
	default:
		return invalid("mode must be batch or pipeline")
	}
	if n.Priority == nil {
		p := 5
		n.Priority = &p
	}
	if *n.Priority < 0 || *n.Priority > 9 {
		return invalid("priority must be from 0 to 9")
	}
	if n.Classification == "" {
		n.Classification = "internal"
	}
	if !scheduler.ValidClassification(n.Classification) {
		return invalid("classification must be one of %s", strings.Join(scheduler.Classifications(), ", "))
	}
	if len(n.Items) == 0 || len(n.Items) > MaxItems {
		return invalid("a job has from 1 to %d items", MaxItems)
	}
	seen := map[string]bool{}
	for i := range n.Items {
		it := &n.Items[i]
		if it.ID == "" {
			it.ID = fmt.Sprint(i + 1)
		}
		if len(it.ID) > 200 || seen[it.ID] {
			return invalid("item %d: ids must be different and have at most 200 characters", i+1)
		}
		seen[it.ID] = true
		if len(it.Input) > maxInput {
			return invalid("item %s: the input is larger than %d MB", it.ID, maxInput>>20)
		}
		var m map[string]any
		if json.Unmarshal(it.Input, &m) != nil || m == nil {
			return invalid("item %s: input must be an object", it.ID)
		}
	}
	names := map[string]*Stage{}
	total := 0
	for i := range n.Stages {
		s := &n.Stages[i]
		if !stageRe.MatchString(s.Name) || names[s.Name] != nil {
			return invalid("stage %d: names must be different and in lower case, for example extract", i+1)
		}
		if err := e.prepareStage(s, names); err != nil {
			return invalid("stage %s: %v", s.Name, err)
		}
		names[s.Name] = s
		if s.Scope == "job" {
			total++
		} else {
			total += len(n.Items)
		}
	}
	if total > MaxTasks {
		return invalid("the job would have %d tasks; the limit is %d", total, MaxTasks)
	}
	// Check what can be checked now: the inputs of the stages that start right away.
	for i := range n.Stages {
		s := &n.Stages[i]
		if len(s.DependsOn) > 0 {
			continue
		}
		d, _, _ := e.definition(s.Workload, s.Version)
		if s.Scope == "job" {
			sc := scope{stages: map[string]any{}, each: []scope{}}
			for _, it := range n.Items {
				sc.each = append(sc.each, itemScope(it.ID, it.Input))
			}
			if _, err := resolveInput(s, d, &sc); err != nil {
				return invalid("stage %s: %v", s.Name, err)
			}
			continue
		}
		for _, it := range n.Items {
			sc := itemScope(it.ID, it.Input)
			if _, err := resolveInput(s, d, &sc); err != nil {
				return invalid("item %s: %v", it.ID, err)
			}
		}
	}
	return nil
}

func (e *Engine) prepareStage(s *Stage, earlier map[string]*Stage) error {
	d, _, ok := e.definition(s.Workload, s.Version)
	if !ok {
		return fmt.Errorf("there is no approved workload %q", strings.TrimSuffix(s.Workload+"@"+s.Version, "@"))
	}
	params, err := d.MergeParams(s.Params)
	if err != nil {
		return fmt.Errorf("params: %w", err)
	}
	s.Version, s.Handler, s.Category, s.Params = d.Version, d.Handler, d.Category, params
	s.Capability = d.NeededCapability(params)
	switch s.Scope {
	case "":
		s.Scope = "item"
	case "item", "job":
	default:
		return errors.New("scope must be item or job")
	}
	// A stage can only depend on stages before it, so there can be no circles.
	for _, dep := range s.DependsOn {
		if earlier[dep] == nil {
			return fmt.Errorf("it depends on %q, which is not a stage before it", dep)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(s.DependsOn)))) != len(s.DependsOn) {
		return errors.New("the same dependency is twice")
	}
	if s.Input == nil {
		if len(s.DependsOn) > 0 || s.Scope == "job" {
			return errors.New("input is missing: tell where the values come from")
		}
		s.Input = "$item"
	}
	if s.TimeoutSeconds == 0 {
		s.TimeoutSeconds = d.TimeoutSeconds
	}
	if s.MaxAttempts == 0 {
		s.MaxAttempts = d.MaxAttempts
	}
	r := &s.Requirements
	if r.MemoryMB == 0 {
		r.MemoryMB = d.MemoryMB
	}
	switch {
	case s.TimeoutSeconds < 1 || s.TimeoutSeconds > 86400:
		return errors.New("timeoutSeconds must be from 1 to 86400")
	case s.MaxAttempts < 1 || s.MaxAttempts > 10:
		return errors.New("maxAttempts must be from 1 to 10")
	case r.MemoryMB < 16 || r.MemoryMB > 1<<20:
		return errors.New("memoryMb must be from 16 to 1048576")
	case len(r.Labels) > 20 || len(r.NodeIDs) > 1000 || len(r.Model) > 300:
		return errors.New("too many requirements")
	case r.Model != "" && s.Capability == "":
		return errors.New("this work uses no model")
	}
	return nil
}

func itemScope(id string, input []byte) scope {
	var v any
	_ = json.Unmarshal(input, &v)
	return scope{item: v, itemID: id, stages: map[string]any{}}
}

func resolveInput(s *Stage, d *workloads.Definition, sc *scope) (json.RawMessage, error) {
	v, err := resolve(s.Input, sc)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxResult {
		return nil, fmt.Errorf("the input is larger than %d MB", maxResult>>20)
	}
	if err := workloads.ValidateJSON(d.InputSchema, raw); err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	return raw, nil
}

// Submit stores a job and its tasks. With an idempotency key the same request gives the same job.
func (e *Engine) Submit(ctx context.Context, p *Principal, key string, n NewJob) (id string, created bool, err error) {
	if len(key) > 200 {
		return "", false, invalid("the idempotency key can have at most 200 characters")
	}
	hash := sha256.Sum256(toJSON(n)) // before the defaults are filled in
	if key != "" {
		// Look first: the same request must give the same answer even if the workload has been disabled since.
		if id, ok, err := e.jobByKey(ctx, p, key, hash[:]); ok || err != nil {
			return id, false, err
		}
	}
	if err := e.prepare(&n); err != nil {
		return "", false, err
	}
	if !scheduler.Permits(p.MaxClassification, n.Classification) {
		return "", false, problem(403, "classification", "you may not submit %s data", n.Classification)
	}
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `insert into jobs (name, mode, spec, priority, classification, allow_external, discard_inputs, submitted_by, idempotency_key, request_hash, item_count)
			values ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9, ''), $10, $11)
			on conflict (submitted_by, idempotency_key) where idempotency_key is not null do nothing returning id`,
			n.Name, n.Mode, toJSON(n.Stages), *n.Priority, n.Classification, n.AllowExternalProviders, n.DiscardInputs, p.Name, key, hash[:], len(n.Items)).Scan(&id)
		if err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"job_items"}, []string{"job_id", "item_index", "item_id", "input"},
			pgx.CopyFromSlice(len(n.Items), func(i int) ([]any, error) {
				return []any{id, i, n.Items[i].ID, []byte(n.Items[i].Input)}, nil
			}))
		if err != nil {
			return err
		}
		scopes := map[string]string{}
		for i := range n.Stages {
			s := &n.Stages[i]
			scopes[s.Name] = s.Scope
			pending, status := 0, "queued"
			for _, dep := range s.DependsOn {
				status = "blocked"
				if s.Scope == "job" && scopes[dep] == "item" {
					pending += len(n.Items)
				} else {
					pending++
				}
			}
			count := len(n.Items)
			if s.Scope == "job" {
				count = 1
			}
			d, _, _ := e.definition(s.Workload, s.Version)
			_, err := tx.CopyFrom(ctx, pgx.Identifier{"tasks"}, []string{"job_id", "stage", "item_index", "status", "pending", "input"},
				pgx.CopyFromSlice(count, func(i int) ([]any, error) {
					if s.Scope == "job" {
						var input any
						if len(s.DependsOn) == 0 {
							sc := scope{stages: map[string]any{}, each: []scope{}}
							for _, it := range n.Items {
								sc.each = append(sc.each, itemScope(it.ID, it.Input))
							}
							raw, err := resolveInput(s, d, &sc)
							if err != nil {
								return nil, err
							}
							input = []byte(raw)
						}
						return []any{id, s.Name, nil, status, pending, input}, nil
					}
					// "$item" is not stored twice: the dispatcher takes it from the item.
					var input any
					if len(s.DependsOn) == 0 && s.Input != "$item" {
						sc := itemScope(n.Items[i].ID, n.Items[i].Input)
						raw, err := resolveInput(s, d, &sc)
						if err != nil {
							return nil, err
						}
						input = []byte(raw)
					}
					return []any{id, s.Name, i, status, pending, input}, nil
				}))
			if err != nil {
				return err
			}
		}
		return audit(ctx, tx, p.Actor, "job.submit", id, map[string]any{"name": n.Name, "classification": n.Classification, "items": len(n.Items)})
	})
	if errors.Is(err, pgx.ErrNoRows) { // the same key at the same moment
		id, _, err = e.jobByKey(ctx, p, key, hash[:])
		return id, false, err
	}
	if err != nil {
		return "", false, err
	}
	e.Publish("jobs", "queue")
	e.Kick()
	return id, true, nil
}

func (e *Engine) jobByKey(ctx context.Context, p *Principal, key string, hash []byte) (string, bool, error) {
	var id string
	var stored []byte
	err := e.db.QueryRow(ctx, `select id, request_hash from jobs where submitted_by = $1 and idempotency_key = $2`, p.Name, key).Scan(&id, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err == nil && string(stored) != string(hash) {
		return "", false, problem(409, "idempotency_conflict", "this idempotency key was used for another request")
	}
	return id, err == nil, err
}

// --- Results ------------------------------------------------------------------------------------------------------------

type outcome struct {
	status    string // succeeded, failed, lost, timed_out, rejected, released
	result    json.RawMessage
	code      string
	message   string
	retryable bool
	metrics   []byte
}

func clip(s string, n int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// finish ends an attempt and moves its task on. It is safe to call again with the same lease: only the first call
// changes anything. nodeID is empty when the controller itself ends the attempt.
func (e *Engine) finish(ctx context.Context, nodeID, leaseID string, o outcome) (nodev1.ResultOutcome, error) {
	const (
		accepted  = nodev1.ResultOutcome_RESULT_OUTCOME_ACCEPTED
		duplicate = nodev1.ResultOutcome_RESULT_OUTCOME_DUPLICATE
		stale     = nodev1.ResultOutcome_RESULT_OUTCOME_STALE
	)
	answer := stale
	var jobDone string
	var jobName, jobID string
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		answer, jobDone = stale, ""
		var taskID string
		// The job is locked first, always, so that the results of one job are handled one at a time.
		err := tx.QueryRow(ctx, `select job_id, task_id from attempts where id = $1 and ($2 = '' or node_id::text = $2)`, leaseID, nodeID).Scan(&jobID, &taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		var specRaw []byte
		if err := tx.QueryRow(ctx, `select spec, name from jobs where id = $1 for update`, jobID).Scan(&specRaw, &jobName); err != nil {
			return err
		}
		var stages []Stage
		if err := json.Unmarshal(specRaw, &stages); err != nil {
			return err
		}
		var attemptStatus, attemptNode, taskStatus, stage string
		var item *int
		var current *string
		var failures, losses int
		err = tx.QueryRow(ctx, `select a.status, a.node_id, t.status, t.stage, t.item_index, t.lease_id, t.failures, t.losses
			from attempts a join tasks t on t.id = a.task_id where a.id = $1 for update of a, t`, leaseID).
			Scan(&attemptStatus, &attemptNode, &taskStatus, &stage, &item, &current, &failures, &losses)
		if err != nil {
			return err
		}
		open := attemptStatus == "leased" || attemptStatus == "running"
		switch {
		case open && current != nil && *current == leaseID:
		case attemptStatus == "lost" && o.status == "succeeded" && taskStatus == "queued":
			// The node was away too long, but nobody else has started yet: its work is still good.
		case attemptStatus == "succeeded" || attemptStatus == "failed":
			answer = duplicate
			return nil
		default:
			return nil
		}
		answer = accepted
		s := stageByName(stages, stage)
		if s == nil {
			return fmt.Errorf("job %s has no stage %s", jobID, stage)
		}
		if o.status == "succeeded" {
			// A node is not trusted to follow the contract.
			d, _, ok := e.definition(s.Workload, s.Version)
			if !ok {
				d, err = e.storedDefinition(ctx, tx, s.Workload, s.Version)
				if err != nil {
					return err
				}
			}
			if len(o.result) > maxResult {
				o = outcome{status: "failed", code: "invalid_output", message: "the result is too large", metrics: o.metrics}
			} else if err := workloads.ValidateJSON(d.OutputSchema, o.result); err != nil {
				o = outcome{status: "failed", code: "invalid_output", message: "output: " + err.Error(), retryable: true, metrics: o.metrics}
			}
		}
		o.message = clip(o.message, 1000)
		if _, err := tx.Exec(ctx, `update attempts set status = $2, finished_at = greatest(started_at, clock_timestamp()), error_code = $3, error_message = $4, metrics = $5 where id = $1`,
			leaseID, o.status, o.code, o.message, o.metrics); err != nil {
			return err
		}
		final := false
		switch o.status {
		case "succeeded":
			_, err = tx.Exec(ctx, `update tasks set status = 'succeeded', result = $2, lease_id = null, finished_at = now(), error_code = '', error_message = '' where id = $1`, taskID, []byte(o.result))
			final = true
		case "rejected", "released":
			// Not the task's fault. It keeps its place in the queue.
			_, err = tx.Exec(ctx, `update tasks set status = 'queued', lease_id = null where id = $1`, taskID)
		default:
			if o.status == "lost" {
				losses++
				final = losses >= maxLosses
			} else {
				failures++
				final = !o.retryable || failures >= s.MaxAttempts
			}
			if final {
				_, err = tx.Exec(ctx, `update tasks set status = 'failed', lease_id = null, finished_at = now(), failures = $2, losses = $3, error_code = $4, error_message = $5 where id = $1`,
					taskID, failures, losses, o.code, o.message)
				break
			}
			var wait time.Duration
			if o.status != "lost" {
				wait = min(time.Minute, time.Second<<failures)
				wait += time.Duration(rand.Int64N(int64(wait / 4)))
			}
			_, err = tx.Exec(ctx, `update tasks set status = 'queued', lease_id = null, failures = $2, losses = $3, error_code = $4, error_message = $5,
				not_before = now() + $6, avoid_nodes = array_append(array_remove(avoid_nodes, $7::uuid), $7::uuid) where id = $1`,
				taskID, failures, losses, o.code, o.message, wait, attemptNode)
		}
		if err != nil || !final {
			return err
		}
		if err := e.propagate(ctx, tx, jobID, stages, s, item, o.status == "succeeded"); err != nil {
			return err
		}
		jobDone, err = e.finishJob(ctx, tx, jobID, stages)
		return err
	})
	if err != nil {
		return stale, err
	}
	e.dropLease(leaseID)
	if answer == nodev1.ResultOutcome_RESULT_OUTCOME_ACCEPTED {
		e.Publish("jobs", "queue", "nodes")
		e.Kick()
	}
	if jobDone == "failed" || jobDone == "partial" {
		e.notify(ctx, "job_"+jobDone, "error", nil, &jobID, map[string]any{"job": jobName})
	}
	return answer, nil
}

func (e *Engine) storedDefinition(ctx context.Context, tx pgx.Tx, name, version string) (*workloads.Definition, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, `select definition from workloads where name = $1 and version = $2`, name, version).Scan(&raw); err != nil {
		return nil, err
	}
	return workloads.Parse(raw)
}

func stageByName(stages []Stage, name string) *Stage {
	for i := range stages {
		if stages[i].Name == name {
			return &stages[i]
		}
	}
	return nil
}

// propagate tells the stages after this one that one of their dependencies has ended.
func (e *Engine) propagate(ctx context.Context, tx pgx.Tx, jobID string, stages []Stage, done *Stage, item *int, ok bool) error {
	for i := range stages {
		next := &stages[i]
		if !slices.Contains(next.DependsOn, done.Name) {
			continue
		}
		// An item's task concerns the same item and the stages of the whole job; a whole job's task concerns everything.
		var only *int
		if next.Scope == "item" && done.Scope == "item" {
			only = item
		}
		if !ok && !next.AllowFailedDependencies {
			rows, err := tx.Query(ctx, `update tasks set status = 'skipped', finished_at = now(), error_code = 'dependency_failed', error_message = $4
				where job_id = $1 and stage = $2 and ($3::int is null or item_index = $3) and status = 'blocked' returning item_index`,
				jobID, next.Name, only, "the stage "+done.Name+" did not succeed")
			if err != nil {
				return err
			}
			skipped, err := pgx.CollectRows(rows, pgx.RowTo[*int])
			if err != nil {
				return err
			}
			for _, it := range skipped {
				if err := e.propagate(ctx, tx, jobID, stages, next, it, false); err != nil {
					return err
				}
			}
			continue
		}
		rows, err := tx.Query(ctx, `update tasks set pending = pending - 1 where job_id = $1 and stage = $2 and ($3::int is null or item_index = $3) and status = 'blocked'
			returning id, item_index, pending`, jobID, next.Name, only)
		if err != nil {
			return err
		}
		type ready struct {
			ID      string
			Item    *int
			Pending int
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ready])
		if err != nil {
			return err
		}
		for _, r := range list {
			if r.Pending > 0 {
				continue
			}
			if err := e.unblock(ctx, tx, jobID, stages, next, r.ID, r.Item); err != nil {
				return err
			}
		}
	}
	return nil
}

// unblock collects the results a task depends on into its input and puts the task in the queue.
func (e *Engine) unblock(ctx context.Context, tx pgx.Tx, jobID string, stages []Stage, s *Stage, taskID string, item *int) error {
	d, err := e.storedDefinition(ctx, tx, s.Workload, s.Version)
	if err != nil {
		return err
	}
	sc, err := loadScope(ctx, tx, jobID, stages, s, item)
	if err != nil {
		return err
	}
	raw, err := resolveInput(s, d, sc)
	if err != nil {
		if _, err := tx.Exec(ctx, `update tasks set status = 'failed', finished_at = now(), error_code = 'invalid_input', error_message = $2 where id = $1`, taskID, clip(err.Error(), 1000)); err != nil {
			return err
		}
		return e.propagate(ctx, tx, jobID, stages, s, item, false)
	}
	_, err = tx.Exec(ctx, `update tasks set status = 'queued', input = $2, queued_at = now(), not_before = now() where id = $1`, taskID, []byte(raw))
	return err
}

func loadScope(ctx context.Context, tx pgx.Tx, jobID string, stages []Stage, s *Stage, item *int) (*scope, error) {
	rows, err := tx.Query(ctx, `select item_index, item_id, input from job_items where job_id = $1 and ($2::int is null or item_index = $2) order by item_index`, jobID, item)
	if err != nil {
		return nil, err
	}
	type itemRow struct {
		Index int
		ID    string
		Input []byte
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[itemRow])
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `select stage, item_index, result from tasks
		where job_id = $1 and stage = any($2) and ($3::int is null or item_index is null or item_index = $3) order by item_index`, jobID, s.DependsOn, item)
	if err != nil {
		return nil, err
	}
	type resultRow struct {
		Stage  string
		Item   *int
		Result []byte
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByPos[resultRow])
	if err != nil {
		return nil, err
	}
	each := make([]scope, len(items))
	at := map[int]int{}
	for i, it := range items {
		each[i] = itemScope(it.ID, it.Input)
		at[it.Index] = i
	}
	whole := scope{stages: map[string]any{}, each: each}
	for _, dep := range s.DependsOn {
		if d := stageByName(stages, dep); d != nil && d.Scope == "item" {
			whole.stages[dep] = make([]any, len(items))
		}
	}
	for _, r := range results {
		var v any
		if r.Result != nil {
			if err := json.Unmarshal(r.Result, &v); err != nil {
				return nil, err
			}
		}
		if r.Item == nil {
			whole.stages[r.Stage] = v
			for i := range each {
				each[i].stages[r.Stage] = v
			}
			continue
		}
		i := at[*r.Item]
		each[i].stages[r.Stage] = v
		whole.stages[r.Stage].([]any)[i] = v
	}
	if item != nil {
		if len(each) != 1 {
			return nil, errors.New("the item of the task is missing")
		}
		return &each[0], nil
	}
	return &whole, nil
}

// Summary is written when a job ends.
type Summary struct {
	Tasks        map[string]int `json:"tasks"` // by status
	Attempts     int            `json:"attempts"`
	Lost         int            `json:"lost"`
	ByNode       map[string]int `json:"byNode"` // succeeded tasks by node name
	InputTokens  int            `json:"inputTokens"`
	OutputTokens int            `json:"outputTokens"`
	// WorkMS is the time that the nodes used together; compare it with the job's own duration.
	WorkMS float64        `json:"workMs"`
	Mock   bool           `json:"mock"`
	Labels map[string]int `json:"labels,omitempty"` // counts of a classification
}

// finishJob ends the job when none of its tasks is open. It returns the final status or "".
func (e *Engine) finishJob(ctx context.Context, tx pgx.Tx, jobID string, stages []Stage) (string, error) {
	rows, err := tx.Query(ctx, `select status, count(*)::int from tasks where job_id = $1 group by status`, jobID)
	if err != nil {
		return "", err
	}
	type row struct {
		Status string
		Count  int
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return "", err
	}
	sum := Summary{Tasks: map[string]int{}, ByNode: map[string]int{}}
	total := 0
	for _, c := range counts {
		if slices.Contains([]string{"blocked", "queued", "leased", "running"}, c.Status) {
			return "", nil
		}
		sum.Tasks[c.Status] = c.Count
		total += c.Count
	}
	status := "partial"
	switch {
	case sum.Tasks["cancelled"] > 0:
		status = "cancelled"
	case sum.Tasks["succeeded"] == total:
		status = "succeeded"
	case sum.Tasks["succeeded"] == 0:
		status = "failed"
	}
	err = tx.QueryRow(ctx, `select count(*)::int, count(*) filter (where status = 'lost')::int, coalesce(sum((metrics->>'inputTokens')::numeric), 0)::int,
		coalesce(sum((metrics->>'outputTokens')::numeric), 0)::int, coalesce(sum((metrics->>'durationMs')::float8), 0), coalesce(bool_or((metrics->>'mock')::bool), false)
		from attempts where job_id = $1`, jobID).Scan(&sum.Attempts, &sum.Lost, &sum.InputTokens, &sum.OutputTokens, &sum.WorkMS, &sum.Mock)
	if err != nil {
		return "", err
	}
	if err := countInto(ctx, tx, sum.ByNode, `select n.name, count(*)::int from attempts a join nodes n on n.id = a.node_id where a.job_id = $1 and a.status = 'succeeded' group by n.name`, jobID); err != nil {
		return "", err
	}
	for i := range stages {
		if stages[i].Handler == "document.classify@1" {
			sum.Labels = map[string]int{}
			if err := countInto(ctx, tx, sum.Labels, `select result->>'label', count(*)::int from tasks where job_id = $1 and stage = $2 and status = 'succeeded' group by 1`, jobID, stages[i].Name); err != nil {
				return "", err
			}
			break
		}
	}
	if _, err := tx.Exec(ctx, `update jobs set status = $2, finished_at = now(), summary = $3 where id = $1`, jobID, status, toJSON(sum)); err != nil {
		return "", err
	}
	return status, discard(ctx, tx, jobID)
}

// discard removes the inputs of a finished job that asked for it.
func discard(ctx context.Context, tx pgx.Tx, jobID string) error {
	for _, q := range []string{
		`update job_items i set input = null from jobs j where i.job_id = $1 and j.id = $1 and j.discard_inputs`,
		`update tasks t set input = null from jobs j where t.job_id = $1 and j.id = $1 and j.discard_inputs`,
	} {
		if _, err := tx.Exec(ctx, q, jobID); err != nil {
			return err
		}
	}
	return nil
}

func countInto(ctx context.Context, tx pgx.Tx, into map[string]int, q string, args ...any) error {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return err
	}
	var name string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&name, &n}, func() error { into[name] = n; return nil })
	return err
}

// --- Cancel and retry -------------------------------------------------------------------------------------------------

// jobFor finds a job that the caller may see; a hidden job looks like one that does not exist.
func lockJob(ctx context.Context, tx pgx.Tx, p *Principal, id string) (status string, stages []Stage, discarded bool, err error) {
	var spec []byte
	var class string
	err = tx.QueryRow(ctx, `select status, spec, classification, discard_inputs from jobs where id::text = $1 for update`, id).Scan(&status, &spec, &class, &discarded)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !scheduler.Permits(p.MaxClassification, class)) {
		return "", nil, false, notFound("job")
	}
	if err == nil {
		err = json.Unmarshal(spec, &stages)
	}
	return status, stages, discarded, err
}

// Cancel stops a job: waiting tasks at once, running ones by telling their nodes.
func (e *Engine) Cancel(ctx context.Context, p *Principal, id string) error {
	var leases []string
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		status, stages, _, err := lockJob(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if status != "queued" && status != "running" {
			return problem(409, "job_finished", "the job has already finished")
		}
		rows, err := tx.Query(ctx, `update attempts set status = 'cancelled', finished_at = now() where job_id = $1 and status in ('leased', 'running') returning id`, id)
		if err != nil {
			return err
		}
		if leases, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update tasks set status = 'cancelled', finished_at = now(), lease_id = null where job_id = $1 and status in ('blocked', 'queued', 'leased', 'running')`, id); err != nil {
			return err
		}
		if _, err := e.finishJob(ctx, tx, id, stages); err != nil {
			return err
		}
		return audit(ctx, tx, p.Actor, "job.cancel", id, nil)
	})
	if err != nil {
		return err
	}
	for _, l := range leases {
		e.cancelLease(l, "job_cancelled")
	}
	e.Publish("jobs", "queue", "nodes")
	e.Kick()
	return nil
}

// Retry runs the failed and skipped tasks of a finished job again. Results that exist are kept.
func (e *Engine) Retry(ctx context.Context, p *Principal, id string) error {
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		status, stages, discarded, err := lockJob(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if status != "failed" && status != "partial" {
			return problem(409, "nothing_to_retry", "only a job with failed tasks can be run again")
		}
		if discarded {
			return problem(409, "inputs_discarded", "the inputs of this job were discarded when it ended")
		}
		// Everything that did not succeed is blocked first; then each stage in order gets its count of open dependencies.
		if _, err := tx.Exec(ctx, `update tasks set status = 'blocked', failures = 0, losses = 0, avoid_nodes = '{}', error_code = '', error_message = '', finished_at = null
			where job_id = $1 and status in ('failed', 'skipped')`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update jobs set status = 'running', finished_at = null, summary = null where id = $1`, id); err != nil {
			return err
		}
		for i := range stages {
			s := &stages[i]
			rows, err := tx.Query(ctx, `update tasks t set pending = (select count(*) from tasks d where d.job_id = t.job_id and d.stage = any($3) and d.status <> 'succeeded'
				and (t.item_index is null or d.item_index is null or d.item_index = t.item_index))
				where t.job_id = $1 and t.stage = $2 and t.status = 'blocked' returning t.id, t.item_index, t.pending`, id, s.Name, append([]string{}, s.DependsOn...))
			if err != nil {
				return err
			}
			type row struct {
				ID      string
				Item    *int
				Pending int
			}
			list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
			if err != nil {
				return err
			}
			for _, r := range list {
				if r.Pending == 0 {
					if err := e.unblock(ctx, tx, id, stages, s, r.ID, r.Item); err != nil {
						return err
					}
				}
			}
		}
		if _, err := e.finishJob(ctx, tx, id, stages); err != nil {
			return err
		}
		return audit(ctx, tx, p.Actor, "job.retry", id, nil)
	})
	if err == nil {
		e.Publish("jobs", "queue")
		e.Kick()
	}
	return err
}

// DeleteJob removes a finished job with its inputs and results.
func (e *Engine) DeleteJob(ctx context.Context, p *Principal, id string) error {
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		status, _, _, err := lockJob(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if status == "queued" || status == "running" {
			return problem(409, "job_open", "cancel the job before deleting it")
		}
		if _, err := tx.Exec(ctx, `delete from jobs where id = $1`, id); err != nil {
			return err
		}
		return audit(ctx, tx, p.Actor, "job.delete", id, nil)
	})
	if err == nil {
		e.Publish("jobs")
	}
	return err
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
