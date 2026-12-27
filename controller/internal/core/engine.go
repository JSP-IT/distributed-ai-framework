// Package core has the controller's rules: enrollment, the node registry, jobs, leases and the dispatcher. The REST and
// gRPC layers only translate to and from it.
package core

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JSP-IT/distributed-ai-framework/controller/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/pki"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

// Problem is an error that the caller can correct. Its code is stable and its text is for people.
type Problem struct {
	Status  int
	Code    string
	Message string
}

func (p *Problem) Error() string { return p.Message }

func problem(status int, code, format string, a ...any) *Problem {
	return &Problem{status, code, fmt.Sprintf(format, a...)}
}

func notFound(what string) *Problem { return problem(404, "not_found", "%s not found", what) }

func invalid(format string, a ...any) *Problem { return problem(422, "invalid", format, a...) }

// Engine is the running controller.
type Engine struct {
	db    *pgxpool.Pool
	cfg   *config.Config
	log   *slog.Logger
	ca    *pki.CA
	signs ed25519.PrivateKey
	box   *pki.Box

	mu     sync.Mutex
	nodes  map[string]*nodeState
	leases map[string]*lease
	// refused has the nodes that have just refused a task, until the given time.
	refused map[string]map[string]time.Time
	defs    map[string]workloads.Signed // approved definitions by id

	logins *throttle
	kick   chan struct{}
	bus    bus
}

// New prepares the controller: its authority, its signing key and the built-in workloads.
func New(ctx context.Context, db *pgxpool.Pool, cfg *config.Config, log *slog.Logger) (*Engine, error) {
	box, err := pki.NewBox(cfg.SecretKey)
	if err != nil {
		return nil, err
	}
	e := &Engine{logins: &throttle{fails: map[string][]time.Time{}},
		db: db, cfg: cfg, log: log, box: box, nodes: map[string]*nodeState{}, leases: map[string]*lease{},
		refused: map[string]map[string]time.Time{}, defs: map[string]workloads.Signed{}, kick: make(chan struct{}, 1),
	}
	raw, err := e.secret(ctx, box, "ca", func() ([]byte, error) {
		ca, err := pki.NewCA(time.Now())
		if err != nil {
			return nil, err
		}
		return ca.Marshal()
	})
	if err != nil {
		return nil, err
	}
	if e.ca, err = pki.ParseCA(raw); err != nil {
		return nil, err
	}
	seed, err := e.secret(ctx, box, "workload-signing-key", func() ([]byte, error) {
		s := make([]byte, ed25519.SeedSize)
		_, err := rand.Read(s)
		return s, err
	})
	if err != nil {
		return nil, err
	}
	e.signs = ed25519.NewKeyFromSeed(seed)
	if err := e.addBuiltinWorkloads(ctx); err != nil {
		return nil, err
	}
	if err := e.loadDefinitions(ctx); err != nil {
		return nil, err
	}
	if err := e.addFirstAdmin(ctx); err != nil {
		return nil, err
	}
	return e, e.loadLeases(ctx)
}

// secret reads an encrypted secret, or makes it on the first start.
func (e *Engine) secret(ctx context.Context, box *pki.Box, name string, make func() ([]byte, error)) ([]byte, error) {
	for range 2 {
		var sealed []byte
		err := e.db.QueryRow(ctx, `select value from secrets where name = $1`, name).Scan(&sealed)
		if err == nil {
			return box.Open(name, sealed)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		plain, err := make()
		if err != nil {
			return nil, err
		}
		// Whoever comes first wins; the next round reads what is there.
		if _, err := e.db.Exec(ctx, `insert into secrets (name, value) values ($1, $2) on conflict do nothing`, name, box.Seal(name, plain)); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("the secret " + name + " could not be stored")
}

// CA is the authority for mutual TLS.
func (e *Engine) CA() *pki.CA { return e.ca }

// WorkloadKey is the public key that agents pin.
func (e *Engine) WorkloadKey() ed25519.PublicKey { return e.signs.Public().(ed25519.PublicKey) }

// DB is for tests and for the health check.
func (e *Engine) DB() *pgxpool.Pool { return e.db }

// randomToken gives 256 random bits as text, and the hash that is stored of it.
func randomToken() (token string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

// Tokens are random and long, so a fast hash is enough; passwords use argon2id.
func hashToken(t string) []byte { h := sha256.Sum256([]byte(t)); return h[:] }

func toJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only our own types come here
	}
	return b
}

// --- Audit log and notifications --------------------------------------------------------------------------------------

// Actor is who does something: a person, an API token, a node or the controller itself.
type Actor struct {
	Name    string // user:aino@example.com, token:name, node:name, system
	Address string
}

// System is the controller itself.
var System = Actor{Name: "system"}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconnTag, error)
}

func audit(ctx context.Context, db execer, a Actor, action, target string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := db.Exec(ctx, `insert into audit_log (actor, action, target, detail, address) values ($1, $2, $3, $4, $5)`,
		a.Name, action, target, toJSON(detail), a.Address)
	return err
}

// Audit writes a line outside a transaction.
func (e *Engine) Audit(ctx context.Context, a Actor, action, target string, detail map[string]any) {
	if err := audit(ctx, e.db, a, action, target, detail); err != nil {
		e.log.Error("audit log", "action", action, "error", err)
	}
}

func (e *Engine) notify(ctx context.Context, kind, severity string, nodeID, jobID *string, params map[string]any) {
	_, err := e.db.Exec(ctx, `insert into notifications (kind, severity, params, node_id, job_id) values ($1, $2, $3, $4, $5)`,
		kind, severity, toJSON(params), nodeID, jobID)
	if err != nil {
		e.log.Error("notification", "kind", kind, "error", err)
		return
	}
	e.Publish("notifications")
}

// --- Live updates -----------------------------------------------------------------------------------------------------

// bus tells listeners which parts have changed. It carries no data: the listener asks for it with its own permissions.
type bus struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// Subscription collects the topics that have changed since the last Take.
type Subscription struct {
	Ready  chan struct{}
	mu     sync.Mutex
	topics map[string]bool
}

// Publish marks topics as changed.
func (e *Engine) Publish(topics ...string) {
	e.bus.mu.Lock()
	defer e.bus.mu.Unlock()
	for s := range e.bus.subs {
		s.mu.Lock()
		for _, t := range topics {
			s.topics[t] = true
		}
		s.mu.Unlock()
		select {
		case s.Ready <- struct{}{}:
		default:
		}
	}
}

// Subscribe starts listening; call the function to stop.
func (e *Engine) Subscribe() (*Subscription, func()) {
	s := &Subscription{Ready: make(chan struct{}, 1), topics: map[string]bool{}}
	e.bus.mu.Lock()
	defer e.bus.mu.Unlock()
	if e.bus.subs == nil {
		e.bus.subs = map[*Subscription]struct{}{}
	}
	e.bus.subs[s] = struct{}{}
	return s, func() {
		e.bus.mu.Lock()
		defer e.bus.mu.Unlock()
		delete(e.bus.subs, s)
	}
}

// Take gives the changed topics and forgets them.
func (s *Subscription) Take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := slices.Sorted(maps.Keys(s.topics))
	clear(s.topics)
	return t
}

// Kick asks the dispatcher to look at the queue now.
func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

func newLeaseID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
