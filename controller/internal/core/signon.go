package core

import (
	"cmp"
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/JSP-IT/distributed-ai-framework/controller/internal/signin"
)

const idTokenName = "id-token" // what the encryption of the stored ID tokens is bound to

// roleOf gives the role with the most rights of those that the provider names. Names that are not ours are ignored.
func roleOf(names []string) (role string) {
	for _, r := range Roles { // from the least to the most
		for _, n := range names {
			if strings.EqualFold(n, r) {
				role = r
			}
		}
	}
	return role
}

// SignOn starts a session for a person whom the provider of single sign-on has recognised. The name, the email address and
// the role come from the provider every time; a closed account stays closed. A chosen language is saved, and a suggested one
// is only for a new account.
func (e *Engine) SignOn(ctx context.Context, address string, who *signin.Person, chosen, suggested string) (token string, err error) {
	role := roleOf(who.Roles)
	if role == "" {
		return "", problem(403, "no_access", "the sign-in service gives this person no role in this application")
	}
	if a, err := mail.ParseAddress(who.Email); err != nil || a.Address != who.Email || len(who.Email) > 254 {
		return "", problem(403, "no_email", "the sign-in service gives no email address")
	}
	name := cmp.Or(strings.TrimSpace(who.Name), who.Email)
	for len(name) > 200 {
		r := []rune(name)
		name = string(r[:len(r)-1])
	}
	token, hash := randomToken()
	sealed := e.box.Seal(idTokenName, []byte(who.IDToken))
	ended := false
	sign := func(tx pgx.Tx) error {
		var u struct {
			id, email, role string
			disabled        bool
		}
		read := func(where, value string) error {
			return tx.QueryRow(ctx, `select id, email, role, disabled from users where `+where+` for update`, value).Scan(&u.id, &u.email, &u.role, &u.disabled)
		}
		actor := Actor{Name: "user:" + who.Email, Address: address}
		found := read(`oidc_subject = $1`, who.Subject)
		if errors.Is(found, pgx.ErrNoRows) {
			if found = read(`lower(email) = lower($1)`, who.Email); found == nil {
				if !who.EmailVerified {
					return problem(403, "email_taken", "the email address belongs to an account here, and the sign-in service has not verified it")
				}
				if !u.disabled {
					if err := audit(ctx, tx, actor, "user.link", u.id, nil); err != nil {
						return err
					}
				}
			}
		}
		switch {
		case errors.Is(found, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx, `insert into users (email, display_name, role, language, password_hash, oidc_subject, last_login_at) values ($1, $2, $3, $4, '', $5, now()) returning id`,
				who.Email, name, role, cmp.Or(chosen, suggested, "en"), who.Subject).Scan(&u.id); err != nil {
				return err
			}
			if err := audit(ctx, tx, actor, "user.create", u.id, map[string]any{"role": role, "singleSignOn": true}); err != nil {
				return err
			}
		case found != nil:
			return found
		case u.disabled:
			return problem(403, "disabled", "this account has been closed")
		default:
			if _, err := tx.Exec(ctx, `update users set email = $2, display_name = $3, role = $4, language = coalesce(nullif($5, ''), language), oidc_subject = $6, last_login_at = now() where id = $1`,
				u.id, who.Email, name, role, chosen, who.Subject); isUnique(err) {
				return problem(403, "email_taken", "the email address belongs to another account here")
			} else if err != nil {
				return err
			}
			if u.role != role || u.email != who.Email {
				if err := audit(ctx, tx, actor, "user.change", u.id, map[string]any{"role": role, "emailBefore": u.email, "singleSignOn": true}); err != nil {
					return err
				}
			}
			if u.role != role { // as when an administrator changes it here
				tag, err := tx.Exec(ctx, `delete from sessions where user_id = $1`, u.id)
				if err != nil {
					return err
				}
				ended = tag.RowsAffected() > 0
			}
		}
		if _, err := tx.Exec(ctx, `insert into sessions (token_hash, user_id, expires_at, oidc_session, id_token) values ($1, $2, now() + $3, nullif($4, ''), $5)`,
			hash, u.id, sessionLength, who.SessionID, sealed); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "login", u.id, map[string]any{"singleSignOn": true})
	}
	if err = pgx.BeginFunc(ctx, e.db, sign); isUnique(err) {
		err = pgx.BeginFunc(ctx, e.db, sign) // the same new person came twice at the same moment, and is there now
	}
	if err != nil {
		return "", err
	}
	if ended {
		e.Publish("session")
	}
	return token, nil
}

// EndSignOn ends the sessions that came from one session at the provider or, without it, all from single sign-on of the
// subject. Sessions that began with a password stay.
func (e *Engine) EndSignOn(ctx context.Context, session, subject string) error {
	tag, err := e.db.Exec(ctx, `delete from sessions where id_token is not null and
		(($1 <> '' and oidc_session = $1) or ($1 = '' and user_id in (select id from users where oidc_subject = $2)))`, session, subject)
	if err == nil && tag.RowsAffected() > 0 {
		e.Publish("session")
	}
	return err
}
