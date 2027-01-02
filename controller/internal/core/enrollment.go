package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/pki"
)

func isUnique(err error) bool {
	var p *pgconn.PgError
	return errors.As(err, &p) && p.Code == "23505"
}

// TokenPrefix starts every enrollment token.
const TokenPrefix = "dafe1."

// EnrollmentToken is a one-time permission to ask for membership.
type EnrollmentToken struct {
	ID        string     `json:"id"`
	Label     string     `json:"label"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	UsedAt    *time.Time `json:"usedAt"`
	RevokedAt *time.Time `json:"revokedAt"`
}

// CreateEnrollmentToken gives a token that works once. It is shown only now.
func (e *Engine) CreateEnrollmentToken(ctx context.Context, a Actor, label string, valid time.Duration) (id, token string, expires time.Time, err error) {
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 200 {
		return "", "", expires, invalid("label must have from 1 to 200 characters")
	}
	if valid < time.Minute || valid > 30*24*time.Hour {
		return "", "", expires, invalid("a token can be valid from one minute to 30 days")
	}
	secret, hash := randomToken()
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `insert into enrollment_tokens (label, token_hash, created_by, expires_at) values ($1, $2, $3, now() + $4) returning id, expires_at`,
			label, hash, a.Name, valid).Scan(&id, &expires); err != nil {
			return err
		}
		return audit(ctx, tx, a, "enrollment.token_create", id, map[string]any{"label": label})
	})
	// The fingerprint tells the agent which controller to trust, before anything secret is sent.
	return id, TokenPrefix + e.ca.Fingerprint() + "." + secret, expires, err
}

// EnrollmentTokens lists the tokens, without the secrets.
func (e *Engine) EnrollmentTokens(ctx context.Context) ([]EnrollmentToken, error) {
	rows, err := e.db.Query(ctx, `select id, label, created_by, created_at, expires_at, used_at, revoked_at from enrollment_tokens order by created_at desc limit 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[EnrollmentToken])
}

// RevokeEnrollmentToken makes an unused token useless.
func (e *Engine) RevokeEnrollmentToken(ctx context.Context, a Actor, id string) error {
	tag, err := e.db.Exec(ctx, `update enrollment_tokens set revoked_at = now() where id::text = $1 and used_at is null and revoked_at is null`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound("unused token")
	}
	e.Audit(ctx, a, "enrollment.token_revoke", id, nil)
	return nil
}

// Enroll records a node's request. It gives no rights: an administrator decides.
func (e *Engine) Enroll(ctx context.Context, address string, r *nodev1.EnrollRequest) (id, secret string, err error) {
	name, consent := strings.TrimSpace(r.GetNodeName()), strings.TrimSpace(r.GetConsentBy())
	if !nameRe.MatchString(name) {
		return "", "", invalid("the node's name is not valid")
	}
	if consent == "" || len(consent) > 200 {
		return "", "", invalid("the consent of the device's owner is missing")
	}
	_, fingerprint, err := pki.ParseCSR(r.GetCsrPem())
	if err != nil {
		return "", "", invalid("%v", err)
	}
	parts := strings.Split(r.GetToken(), ".")
	refused := problem(401, "token", "the enrollment token is not valid, has expired or has been used")
	if len(parts) != 3 {
		return "", "", refused
	}
	secret, hash := randomToken()
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		var tokenID string
		err := tx.QueryRow(ctx, `update enrollment_tokens set used_at = now() where token_hash = $1 and used_at is null and revoked_at is null and expires_at > now() returning id`,
			hashToken(parts[2])).Scan(&tokenID)
		if errors.Is(err, pgx.ErrNoRows) {
			return refused
		} else if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `insert into enrollments (token_id, node_name, csr_pem, key_fingerprint, capabilities, consent_by, remote_address, poll_hash)
			values ($1, $2, $3, $4, $5, $6, $7, $8) returning id`,
			tokenID, name, r.GetCsrPem(), fingerprint, protoJSON(trimCapabilities(r.GetCapabilities())), consent, address, hash).Scan(&id)
		if err != nil {
			return err
		}
		// With the request, so that a quick decision finds the notification and closes it.
		if _, err := tx.Exec(ctx, `insert into notifications (kind, severity, params) values ('enrollment_waiting', 'info', $1)`, toJSON(map[string]any{"node": name})); err != nil {
			return err
		}
		return audit(ctx, tx, Actor{Name: "node:" + name, Address: address}, "enrollment.request", id, map[string]any{"consentBy": consent, "keyFingerprint": fingerprint})
	})
	if err != nil {
		return "", "", err
	}
	e.Publish("enrollments", "notifications")
	return id, secret, nil
}

// Enrollment is a request with its decision.
type Enrollment struct {
	ID             string          `json:"id"`
	NodeName       string          `json:"nodeName"`
	TokenLabel     string          `json:"tokenLabel"`
	KeyFingerprint string          `json:"keyFingerprint"`
	Capabilities   json.RawMessage `json:"capabilities"`
	ConsentBy      string          `json:"consentBy"`
	RemoteAddress  string          `json:"remoteAddress"`
	Status         string          `json:"status"`
	NodeID         *string         `json:"nodeId"`
	DecidedBy      string          `json:"decidedBy"`
	DecidedAt      *time.Time      `json:"decidedAt"`
	CreatedAt      time.Time       `json:"createdAt"`
}

// Enrollments lists the requests, the waiting ones first.
func (e *Engine) Enrollments(ctx context.Context) ([]Enrollment, error) {
	rows, err := e.db.Query(ctx, `select e.id, e.node_name, t.label, e.key_fingerprint, e.capabilities, e.consent_by, e.remote_address, e.status, e.node_id, e.decided_by, e.decided_at, e.created_at
		from enrollments e join enrollment_tokens t on t.id = e.token_id order by e.status = 'pending' desc, e.created_at desc limit 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Enrollment])
}

// Decide approves or rejects a request. Approving makes the node and its first certificate.
func (e *Engine) Decide(ctx context.Context, a Actor, id string, approve bool) (nodeID string, err error) {
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		var name, csrPEM, consent, status string
		var caps []byte
		err := tx.QueryRow(ctx, `select node_name, csr_pem, consent_by, status, capabilities from enrollments where id::text = $1 for update`, id).Scan(&name, &csrPEM, &consent, &status, &caps)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("enrollment request")
		} else if err != nil {
			return err
		}
		if status != "pending" {
			return problem(409, "decided", "the request has already been decided")
		}
		if _, err := tx.Exec(ctx, `update notifications set acknowledged_by = $1, acknowledged_at = now()
			where kind = 'enrollment_waiting' and acknowledged_at is null and params->>'node' = $2`, a.Name, name); err != nil {
			return err
		}
		if !approve {
			if _, err := tx.Exec(ctx, `update enrollments set status = 'rejected', decided_by = $2, decided_at = now() where id = $1`, id, a.Name); err != nil {
				return err
			}
			return audit(ctx, tx, a, "enrollment.reject", id, map[string]any{"node": name})
		}
		csr, _, err := pki.ParseCSR(csrPEM)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `insert into nodes (name, capabilities, consent_by, approved_by) values ($1, $2, $3, $4) returning id`, name, caps, consent, a.Name).Scan(&nodeID)
		if isUnique(err) {
			return problem(409, "exists", "an active node is already called %s; rename or revoke it first", name)
		} else if err != nil {
			return err
		}
		c, err := e.issue(ctx, tx, csr, nodeID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update enrollments set status = 'approved', node_id = $2, certificate_pem = $3, decided_by = $4, decided_at = now() where id = $1`, id, nodeID, c.PEM, a.Name); err != nil {
			return err
		}
		return audit(ctx, tx, a, "enrollment.approve", id, map[string]any{"node": name, "nodeId": nodeID})
	})
	if err == nil {
		e.Publish("enrollments", "nodes", "notifications")
	}
	return nodeID, err
}

// EnrollmentDecision is what the waiting agent asks for.
func (e *Engine) EnrollmentDecision(ctx context.Context, id, secret string) (status, nodeID, certificate string, err error) {
	var node *string
	err = e.db.QueryRow(ctx, `select status, node_id, certificate_pem from enrollments where id::text = $1 and poll_hash = $2`, id, hashToken(secret)).Scan(&status, &node, &certificate)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", notFound("enrollment request")
	}
	if node != nil {
		nodeID = *node
	}
	return status, nodeID, certificate, err
}
