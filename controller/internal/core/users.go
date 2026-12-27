package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/argon2"

	"github.com/JSP-IT/distributed-ai-framework/scheduler"
)

// Roles are the roles that a person or an API token can have. A viewer reads. An auditor reads also the audit log, the
// people and the tokens, and changes nothing. An operator reads and runs jobs. An administrator may do everything.
var Roles = []string{"viewer", "auditor", "operator", "admin"}

// may has the operations that each role may use, by the role that an operation names. The roles are not steps of a
// ladder: an auditor is beside the operator, so never compare them, ask Can.
var may = map[string][]string{
	"viewer":   {"viewer"},
	"auditor":  {"viewer", "auditor"},
	"operator": {"viewer", "operator"},
	"admin":    {"viewer", "auditor", "operator", "admin"},
}

// Principal is a signed-in person or an API token.
type Principal struct {
	Actor
	UserID      string // empty for a token
	Email       string
	DisplayName string
	Role        string
	Language    string
	// MaxClassification limits the data that the principal may submit and read.
	MaxClassification string
}

// Can tells whether the principal may use the operations that name the given role.
func (p *Principal) Can(role string) bool { return slices.Contains(may[p.Role], role) }

const (
	argonTime, argonMemory, argonThreads = 2, 19 * 1024, 1
	sessionLength                        = 12 * time.Hour
)

// HashPassword uses argon2id.
func HashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
	b := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads, b(salt), b(key))
}

// Few passwords are checked at the same time, so that sign-ins cannot use up the memory of a small computer.
var hashing = make(chan struct{}, 4)

func checkPassword(stored, password string) bool {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	var memory, rounds uint32
	var threads uint8
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &rounds, &threads); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(argon2.IDKey([]byte(password), salt, rounds, memory, threads, uint32(len(want))), want) == 1
}

func checkNewPassword(p string) error {
	if len([]rune(p)) < 12 || len(p) > 500 {
		return invalid("the password must have at least 12 characters")
	}
	return nil
}

func (e *Engine) addFirstAdmin(ctx context.Context) error {
	if !e.cfg.LocalLogin { // the first administrator comes from single sign-on
		return nil
	}
	var any bool
	if err := e.db.QueryRow(ctx, `select exists(select 1 from users)`).Scan(&any); err != nil || any {
		return err
	}
	if e.cfg.AdminEmail == "" || e.cfg.AdminPassword == "" {
		e.log.Warn("there are no users yet: set DAF_ADMIN_EMAIL and DAF_ADMIN_PASSWORD, or run daf-controller create-admin")
		return nil
	}
	_, err := e.CreateUser(ctx, System, NewUser{Email: e.cfg.AdminEmail, DisplayName: "Administrator", Role: "admin", Password: e.cfg.AdminPassword})
	return err
}

// User is an account, without its password.
type User struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	DisplayName string     `json:"displayName"`
	Role        string     `json:"role"`
	Language    string     `json:"language"`
	Disabled    bool       `json:"disabled"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastLoginAt *time.Time `json:"lastLoginAt"`
	// SingleSignOn tells that the provider of single sign-on decides the name, the email address and the role.
	SingleSignOn bool `json:"singleSignOn"`
}

// NewUser is a new account.
type NewUser struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	Language    string `json:"language"`
	Password    string `json:"password"`
}

// Users lists the accounts.
func (e *Engine) Users(ctx context.Context) ([]User, error) {
	rows, err := e.db.Query(ctx, `select id, email, display_name, role, language, disabled, created_at, last_login_at, oidc_subject is not null from users order by lower(display_name)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[User])
}

var managedElsewhere = problem(409, "managed_elsewhere", "people sign in only through single sign-on here, so accounts and passwords are managed there")

// CreateUser adds an account.
func (e *Engine) CreateUser(ctx context.Context, a Actor, n NewUser) (id string, err error) {
	if !e.cfg.LocalLogin {
		return "", managedElsewhere
	}
	addr, err := mail.ParseAddress(n.Email)
	if err != nil || addr.Address != n.Email || len(n.Email) > 254 {
		return "", invalid("the email address is not valid")
	}
	if n.DisplayName = strings.TrimSpace(n.DisplayName); n.DisplayName == "" || len(n.DisplayName) > 200 {
		return "", invalid("displayName must have from 1 to 200 characters")
	}
	if n.Language == "" {
		n.Language = "en"
	}
	if !slices.Contains(Roles, n.Role) || (n.Language != "en" && n.Language != "fi") {
		return "", invalid("role must be viewer, auditor, operator or admin, and language en or fi")
	}
	if err := checkNewPassword(n.Password); err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `insert into users (email, display_name, role, language, password_hash) values ($1, $2, $3, $4, $5) returning id`,
			n.Email, n.DisplayName, n.Role, n.Language, HashPassword(n.Password)).Scan(&id)
		if isUnique(err) {
			return problem(409, "exists", "the email address is already in use")
		} else if err != nil {
			return err
		}
		return audit(ctx, tx, a, "user.create", id, map[string]any{"role": n.Role})
	})
	return id, err
}

// UserChange changes an account; nil leaves a field as it is.
type UserChange struct {
	DisplayName *string `json:"displayName"`
	Role        *string `json:"role"`
	Language    *string `json:"language"`
	Disabled    *bool   `json:"disabled"`
	Password    *string `json:"password"`
}

// ChangeUser changes an account. Changes of role, password or state end its sessions.
func (e *Engine) ChangeUser(ctx context.Context, a Actor, id string, c UserChange) error {
	if c.Role != nil && !slices.Contains(Roles, *c.Role) {
		return invalid("role must be viewer, auditor, operator or admin")
	}
	if c.Language != nil && *c.Language != "en" && *c.Language != "fi" {
		return invalid("language must be en or fi")
	}
	if c.DisplayName != nil {
		if *c.DisplayName = strings.TrimSpace(*c.DisplayName); *c.DisplayName == "" || len(*c.DisplayName) > 200 {
			return invalid("displayName must have from 1 to 200 characters")
		}
	}
	var hash *string
	if c.Password != nil {
		if !e.cfg.LocalLogin {
			return managedElsewhere
		}
		if err := checkNewPassword(*c.Password); err != nil {
			return err
		}
		h := HashPassword(*c.Password)
		hash = &h
	}
	const countAdmins = `select count(*)::int from users where role = 'admin' and not disabled`
	ended := false
	err := pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		// Locks every administrator, so that two of them cannot remove each other at the same moment.
		if _, err := tx.Exec(ctx, `select 1 from users where role = 'admin' order by id for update`); err != nil {
			return err
		}
		var before, admins int
		if err := tx.QueryRow(ctx, countAdmins).Scan(&before); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `update users set display_name = coalesce($2, display_name), role = coalesce($3, role), language = coalesce($4, language),
			disabled = coalesce($5, disabled), password_hash = coalesce($6, password_hash) where id::text = $1`, id, c.DisplayName, c.Role, c.Language, c.Disabled, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return notFound("user")
		}
		if err := tx.QueryRow(ctx, countAdmins).Scan(&admins); err != nil {
			return err
		}
		if admins == 0 && before > 0 { // single sign-on may have left none
			return problem(409, "last_admin", "there must be at least one administrator")
		}
		if c.Role != nil || c.Disabled != nil || c.Password != nil {
			if _, err := tx.Exec(ctx, `delete from sessions where user_id = $1`, id); err != nil {
				return err
			}
			ended = true
		}
		return audit(ctx, tx, a, "user.change", id, map[string]any{"role": c.Role, "disabled": c.Disabled, "password": c.Password != nil})
	})
	if err == nil && ended {
		e.Publish("session")
	}
	return err
}

// throttle slows down guessing: five wrong passwords for an account or an address, then a pause.
type throttle struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

const (
	throttleMax    = 5
	throttleWindow = 15 * time.Minute
)

func (t *throttle) blocked(keys ...string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cut := time.Now().Add(-throttleWindow)
	for k, v := range t.fails {
		if v[len(v)-1].Before(cut) {
			delete(t.fails, k)
		}
	}
	for _, k := range keys {
		limit := throttleMax
		if strings.HasPrefix(k, "ip:") {
			limit *= 4 // many people can share an address
		}
		n := 0
		for _, at := range t.fails[k] {
			if at.After(cut) {
				n++
			}
		}
		if n >= limit {
			return true
		}
	}
	return false
}

func (t *throttle) fail(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		t.fails[k] = append(t.fails[k], time.Now())
		if len(t.fails[k]) > 50 {
			t.fails[k] = t.fails[k][1:]
		}
	}
}

func (t *throttle) clear(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.fails, key)
}

var dummyHash = sync.OnceValue(func() string { return HashPassword("no such account") })

// Login checks a password and starts a session.
func (e *Engine) Login(ctx context.Context, address, email, password string) (token string, err error) {
	if !e.cfg.LocalLogin {
		return "", problem(403, "local_login_off", "sign in with single sign-on")
	}
	account, ip := "account:"+strings.ToLower(email), "ip:"+address
	if e.logins.blocked(account, ip) {
		return "", problem(429, "too_many_attempts", "too many wrong passwords; try again in 15 minutes")
	}
	var id, hash string
	err = e.db.QueryRow(ctx, `select id, password_hash from users where lower(email) = lower($1) and not disabled`, email).Scan(&id, &hash)
	missing := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !missing {
		return "", err
	}
	missing = missing || hash == "" // somebody from single sign-on has no password
	if missing {
		hash = dummyHash() // the answer takes as long as for an account that exists
	}
	wrong := func() (string, error) {
		e.logins.fail(account, ip)
		e.Audit(ctx, Actor{Name: "anonymous", Address: address}, "login.failed", "", nil)
		return "", problem(401, "login", "the email address or the password is wrong")
	}
	if !checkPassword(hash, password) || missing {
		return wrong()
	}
	token, th := randomToken()
	// The check takes a while. A password that has been changed or removed meanwhile does not start a session any more.
	tag, err := e.db.Exec(ctx, `insert into sessions (token_hash, user_id, expires_at)
		select $1, id, now() + $3 from users where id = $2 and password_hash = $4 and not disabled for share`, th, id, sessionLength, hash)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return wrong()
	}
	e.logins.clear(account)
	if _, err := e.db.Exec(ctx, `update users set last_login_at = now() where id = $1`, id); err != nil {
		return "", err
	}
	e.Audit(ctx, Actor{Name: "user:" + email, Address: address}, "login", id, nil)
	return token, nil
}

// Logout ends a session. For one that came from single sign-on it gives the ID token, with which the provider's session
// can be ended too.
func (e *Engine) Logout(ctx context.Context, token string) (idToken string, err error) {
	var sealed []byte
	err = e.db.QueryRow(ctx, `delete from sessions where token_hash = $1 returning id_token`, hashToken(token)).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && sealed == nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := e.box.Open(idTokenName, sealed)
	return string(plain), err
}

// Viewers and auditors read results of internal and public data only.
func userClassification(role string) string {
	if role == "operator" || role == "admin" {
		return "restricted"
	}
	return "internal"
}

// BySession finds the person of a session cookie.
func (e *Engine) BySession(ctx context.Context, address, token string) (*Principal, error) {
	p := &Principal{}
	err := e.db.QueryRow(ctx, `select u.id, u.email, u.display_name, u.role, u.language from sessions s join users u on u.id = s.user_id
		where s.token_hash = $1 and s.expires_at > now() and not u.disabled`, hashToken(token)).Scan(&p.UserID, &p.Email, &p.DisplayName, &p.Role, &p.Language)
	if err != nil {
		return nil, err
	}
	p.Actor = Actor{Name: "user:" + p.Email, Address: address}
	p.MaxClassification = userClassification(p.Role)
	return p, nil
}

// APITokenPrefix starts every API token, so that secret scanners can recognise one.
const APITokenPrefix = "daf_"

// ByToken finds the API token of a program.
func (e *Engine) ByToken(ctx context.Context, address, token string) (*Principal, error) {
	p := &Principal{Language: "en"}
	err := e.db.QueryRow(ctx, `update api_tokens set last_used_at = now() where token_hash = $1 and revoked_at is null and (expires_at is null or expires_at > now())
		returning name, role, max_classification`, hashToken(strings.TrimPrefix(token, APITokenPrefix))).Scan(&p.DisplayName, &p.Role, &p.MaxClassification)
	if err != nil {
		return nil, err
	}
	p.Actor = Actor{Name: "token:" + p.DisplayName, Address: address}
	return p, nil
}

// APIToken is a program's access, without the secret.
type APIToken struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Role              string     `json:"role"`
	MaxClassification string     `json:"maxClassification"`
	CreatedBy         string     `json:"createdBy"`
	CreatedAt         time.Time  `json:"createdAt"`
	ExpiresAt         *time.Time `json:"expiresAt"`
	LastUsedAt        *time.Time `json:"lastUsedAt"`
	RevokedAt         *time.Time `json:"revokedAt"`
}

// NewAPIToken is a new access for a program.
type NewAPIToken struct {
	Name              string `json:"name"`
	Role              string `json:"role"`
	MaxClassification string `json:"maxClassification"`
	ExpiresInDays     int    `json:"expiresInDays"` // 0: does not expire
}

// APITokens lists the tokens.
func (e *Engine) APITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := e.db.Query(ctx, `select id, name, role, max_classification, created_by, created_at, expires_at, last_used_at, revoked_at from api_tokens order by created_at desc`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[APIToken])
}

// CreateAPIToken makes a token. It is shown only now.
func (e *Engine) CreateAPIToken(ctx context.Context, a Actor, n NewAPIToken) (id, token string, err error) {
	if n.Name = strings.TrimSpace(n.Name); n.Name == "" || len(n.Name) > 100 {
		return "", "", invalid("name must have from 1 to 100 characters")
	}
	if n.MaxClassification == "" {
		n.MaxClassification = "internal"
	}
	if !slices.Contains(Roles, n.Role) || !scheduler.ValidClassification(n.MaxClassification) || n.ExpiresInDays < 0 || n.ExpiresInDays > 3650 {
		return "", "", invalid("role, maxClassification or expiresInDays is not valid")
	}
	token, hash := randomToken()
	err = pgx.BeginFunc(ctx, e.db, func(tx pgx.Tx) error {
		// The name is who the token's jobs belong to, so two valid tokens cannot share it.
		var taken bool
		if err := tx.QueryRow(ctx, `select exists(select 1 from api_tokens where lower(name) = lower($1))`, n.Name).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return problem(409, "exists", "another token has or had this name")
		}
		if err := tx.QueryRow(ctx, `insert into api_tokens (name, token_hash, role, max_classification, created_by, expires_at)
			values ($1, $2, $3, $4, $5, case when $6 > 0 then now() + make_interval(days => $6) end) returning id`,
			n.Name, hash, n.Role, n.MaxClassification, a.Name, n.ExpiresInDays).Scan(&id); err != nil {
			return err
		}
		return audit(ctx, tx, a, "token.create", id, map[string]any{"name": n.Name, "role": n.Role})
	})
	return id, APITokenPrefix + token, err
}

// RevokeAPIToken ends a token at once.
func (e *Engine) RevokeAPIToken(ctx context.Context, a Actor, id string) error {
	tag, err := e.db.Exec(ctx, `update api_tokens set revoked_at = now() where id::text = $1 and revoked_at is null`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound("token")
	}
	e.Audit(ctx, a, "token.revoke", id, nil)
	return nil
}
