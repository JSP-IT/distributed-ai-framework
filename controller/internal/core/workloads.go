package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

type pgconnTag = pgconn.CommandTag

func (e *Engine) addBuiltinWorkloads(ctx context.Context) error {
	for _, d := range workloads.Builtin() {
		s, err := workloads.Sign(e.signs, d)
		if err != nil {
			return err
		}
		// The definition of a version never changes. When the text of a built-in one has been corrected without a new
		// version, the stored one stays.
		if _, err := e.db.Exec(ctx, `insert into workloads (name, version, definition, signature, status, builtin, created_by, approved_by, approved_at)
			values ($1, $2, $3, $4, 'approved', true, 'system', 'system', now()) on conflict do nothing`,
			d.Name, d.Version, s.Definition, s.Signature); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) loadDefinitions(ctx context.Context) error {
	rows, err := e.db.Query(ctx, `select definition, signature from workloads where status = 'approved'`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[workloads.Signed])
	if err != nil {
		return err
	}
	defs := map[string]workloads.Signed{}
	for _, s := range list {
		// Someone who can only write to the database cannot approve a definition.
		d, err := workloads.Verify(e.WorkloadKey(), s)
		if err != nil {
			return err
		}
		defs[d.ID()] = s
	}
	e.mu.Lock()
	e.defs = defs
	e.mu.Unlock()
	return nil
}

// Workload is a definition with its state.
type Workload struct {
	Definition json.RawMessage `json:"definition"`
	Status     string          `json:"status"`
	Builtin    bool            `json:"builtin"`
	CreatedBy  string          `json:"createdBy"`
	CreatedAt  time.Time       `json:"createdAt"`
	ApprovedBy string          `json:"approvedBy"`
	ApprovedAt *time.Time      `json:"approvedAt"`
}

// Workloads lists every version, newest first within a name.
func (e *Engine) Workloads(ctx context.Context) ([]Workload, error) {
	rows, err := e.db.Query(ctx, `select definition, status, builtin, created_by, created_at, approved_by, approved_at from workloads
		order by name, string_to_array(version, '.')::int[] desc`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Workload, error) {
		var w Workload
		var raw []byte
		err := r.Scan(&raw, &w.Status, &w.Builtin, &w.CreatedBy, &w.CreatedAt, &w.ApprovedBy, &w.ApprovedAt)
		w.Definition = raw
		return w, err
	})
}

// NewWorkload is a customized definition: an existing handler with its own name, defaults and locked parameters.
type NewWorkload struct {
	Name           string         `json:"name"`
	Version        string         `json:"version"`
	Title          workloads.Text `json:"title"`
	Description    workloads.Text `json:"description"`
	Handler        string         `json:"handler"`
	Defaults       map[string]any `json:"defaults"`
	Locked         []string       `json:"locked"`
	MemoryMB       int            `json:"memoryMb"`
	TimeoutSeconds int            `json:"timeoutSeconds"`
	MaxAttempts    int            `json:"maxAttempts"`
}

// CreateWorkload stores a draft. It cannot be used before an administrator approves it, which signs it.
func (e *Engine) CreateWorkload(ctx context.Context, a Actor, n NewWorkload) error {
	base := workloads.ByHandler(n.Handler)
	if base == nil {
		return invalid("unknown handler %q: a definition can only use the handlers of the agents", n.Handler)
	}
	d := *base
	d.Name, d.Version, d.Title, d.Description, d.Example = n.Name, n.Version, n.Title, n.Description, nil
	d.Defaults, d.Locked = map[string]any{}, n.Locked
	for k, v := range base.Defaults {
		d.Defaults[k] = v
	}
	for k, v := range n.Defaults {
		d.Defaults[k] = v
	}
	if n.MemoryMB != 0 {
		d.MemoryMB = n.MemoryMB
	}
	if n.TimeoutSeconds != 0 {
		d.TimeoutSeconds = n.TimeoutSeconds
	}
	if n.MaxAttempts != 0 {
		d.MaxAttempts = n.MaxAttempts
	}
	if err := d.Check(); err != nil {
		return invalid("%v", err)
	}
	// The defaults alone need not be complete, but each of them must be a parameter that exists.
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(d.ParamsSchema, &schema); err != nil {
		return err
	}
	for k, v := range d.Defaults {
		p, ok := schema.Properties[k]
		if !ok {
			return invalid("the handler %s has no parameter %q", n.Handler, k)
		}
		if err := workloads.ValidateJSON(p, toJSON(v)); err != nil {
			return invalid("the default of %q: %v", k, err)
		}
	}
	return pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `insert into workloads (name, version, definition, status, created_by) values ($1, $2, $3, 'draft', $4) on conflict do nothing`,
			d.Name, d.Version, toJSON(d), a.Name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return problem(409, "exists", "%s already exists; a version never changes, so give a new version number", d.ID())
		}
		return audit(ctx, tx, a, "workload.create", d.ID(), nil)
	})
}

// SetWorkloadStatus approves (and signs) or disables a definition. Running jobs keep the version they started with, but
// a disabled definition is not given to nodes any more.
func (e *Engine) SetWorkloadStatus(ctx context.Context, a Actor, name, version, status string) error {
	if status != "approved" && status != "disabled" {
		return invalid("status must be approved or disabled")
	}
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, `select definition from workloads where name = $1 and version = $2 for update`, name, version).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("workload")
		} else if err != nil {
			return err
		}
		if status == "approved" {
			d, err := workloads.Parse(raw)
			if err != nil {
				return err
			}
			s, err := workloads.Sign(e.signs, d)
			if err != nil {
				return err
			}
			if !bytes.Equal(s.Definition, raw) {
				return errors.New("the stored definition is not in its normal form")
			}
			_, err = tx.Exec(ctx, `update workloads set status = 'approved', signature = $3, approved_by = $4, approved_at = now() where name = $1 and version = $2`,
				name, version, s.Signature, a.Name)
			if err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `update workloads set status = 'disabled' where name = $1 and version = $2`, name, version); err != nil {
			return err
		}
		return audit(ctx, tx, a, "workload."+status, name+"@"+version, nil)
	})
	if err != nil {
		return err
	}
	e.Publish("workloads")
	e.Kick()
	return e.loadDefinitions(ctx)
}

// definition finds an approved definition. Without a version it takes the newest.
func (e *Engine) definition(name, version string) (*workloads.Definition, workloads.Signed, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if version != "" {
		s, ok := e.defs[name+"@"+version]
		if !ok {
			return nil, s, false
		}
		d, err := workloads.Parse(s.Definition)
		return d, s, err == nil
	}
	var best *workloads.Definition
	var signed workloads.Signed
	for _, s := range e.defs {
		d, err := workloads.Parse(s.Definition)
		if err == nil && d.Name == name && (best == nil || newer(d.Version, best.Version)) {
			best, signed = d, s
		}
	}
	return best, signed, best != nil
}

func newer(a, b string) bool {
	var x, y [3]int
	scanVersion(a, &x)
	scanVersion(b, &y)
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func scanVersion(s string, v *[3]int) {
	i := 0
	for _, c := range s {
		if c == '.' {
			i++
		} else if i < 3 {
			v[i] = v[i]*10 + int(c-'0')
		}
	}
}
