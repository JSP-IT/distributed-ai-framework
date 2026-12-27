// Package signin talks with an OpenID Connect provider, such as Keycloak, for single sign-on. The protocol and the checks
// of the tokens are those of go-oidc and x/oauth2.
package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/JSP-IT/distributed-ai-framework/controller/internal/config"
)

var (
	// ErrUnavailable means that the provider did not answer; it may still be starting.
	ErrUnavailable = errors.New("the sign-in service does not answer")
	// ErrInvalid means that a code or a token was refused.
	ErrInvalid = errors.New("the sign-in is not valid")
)

const (
	timeout = 10 * time.Second
	leeway  = 30 * time.Second // the clocks of two computers differ a little
	// The specification of Back-Channel Logout gives the event this name.
	logoutEvent = "http://schemas.openid.net/event/backchannel-logout"
)

// Person is what a checked ID token tells.
type Person struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Roles         []string // in this application, as the provider gives them
	SessionID     string   // the provider's session, by which it later tells of a sign-out
	IDToken       string   // needed for signing out from the provider
}

// Provider is one OpenID Connect provider. It is asked for its addresses on first use, and again until it answers, so the
// controller can start before it.
type Provider struct {
	cfg      config.SingleSignOn
	callback string
	client   *http.Client

	mu         sync.Mutex
	provider   *oidc.Provider
	keys       *keyTransport
	endSession string
}

// New prepares single sign-on; callback is the controller's own address that the provider sends people back to.
func New(cfg config.SingleSignOn, callback string) *Provider {
	return &Provider{cfg: cfg, callback: callback, client: &http.Client{Timeout: timeout}}
}

func (p *Provider) discover(ctx context.Context) (*oidc.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil {
		return p.provider, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	keys := &keyTransport{base: http.DefaultTransport}
	// The provider keeps this client for fetching its keys.
	found, err := oidc.NewProvider(oidc.ClientContext(ctx, &http.Client{Transport: keys, Timeout: timeout}), p.cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var more struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := found.Claims(&more); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	p.provider, p.keys, p.endSession = found, keys, more.EndSession
	return found, nil
}

func (p *Provider) oauth(found *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, RedirectURL: p.callback, Endpoint: found.Endpoint(),
		Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
}

func (p *Provider) verifier(found *oidc.Provider) *oidc.IDTokenVerifier {
	return found.Verifier(&oidc.Config{ClientID: p.cfg.ClientID, Now: func() time.Time { return time.Now().Add(-leeway) }})
}

// AuthURL is where the browser goes to sign in. The language is for the provider's page and can be empty.
func (p *Provider) AuthURL(ctx context.Context, state, nonce, verifier, language string) (string, error) {
	found, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if language != "" {
		options = append(options, oauth2.SetAuthURLParam("ui_locales", language))
	}
	return p.oauth(found).AuthCodeURL(state, options...), nil
}

// Exchange turns the code of the callback into a checked person.
func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (*Person, error) {
	found, err := p.discover(ctx)
	if err != nil {
		return nil, err
	}
	tokens, err := p.oauth(found).Exchange(oidc.ClientContext(ctx, p.client), code, oauth2.VerifierOption(verifier))
	var refused *oauth2.RetrieveError
	switch {
	case errors.As(err, &refused) && refused.Response != nil && refused.Response.StatusCode < 500:
		return nil, fmt.Errorf("%w: the code was refused: %s", ErrInvalid, refused.ErrorCode)
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	raw, _ := tokens.Extra("id_token").(string)
	if raw == "" {
		return nil, fmt.Errorf("%w: there is no ID token", ErrInvalid)
	}
	failures := p.keys.failures.Load()
	token, err := p.verifier(found).Verify(ctx, raw)
	if err != nil {
		return nil, p.why(failures, err)
	}
	if nonce == "" || token.Nonce != nonce {
		return nil, fmt.Errorf("%w: the nonce does not fit", ErrInvalid)
	}
	var c struct {
		Email          string          `json:"email"`
		Verified       json.RawMessage `json:"email_verified"`
		Name           string          `json:"name"`
		Username       string          `json:"preferred_username"`
		SessionID      string          `json:"sid"`
		ResourceAccess map[string]struct {
			Roles []string `json:"roles"`
		} `json:"resource_access"`
	}
	if err := token.Claims(&c); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if token.Subject == "" {
		return nil, fmt.Errorf("%w: there is no subject", ErrInvalid)
	}
	out := &Person{Subject: token.Subject, Email: strings.TrimSpace(c.Email), Name: strings.TrimSpace(c.Name), Roles: c.ResourceAccess[p.cfg.ClientID].Roles, SessionID: c.SessionID, IDToken: raw}
	out.EmailVerified = string(c.Verified) == "true" || string(c.Verified) == `"true"` // some providers send a text
	if out.Name == "" {
		out.Name = c.Username
	}
	return out, nil
}

// why tells keys that could not be fetched from a token that is wrong, which the verifier's error does not do.
func (p *Provider) why(failures int64, err error) error {
	if p.keys.failures.Load() != failures {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return fmt.Errorf("%w: %v", ErrInvalid, err)
}

// SignedOut checks a logout token of OpenID Connect Back-Channel Logout and tells whose sessions have ended: those of one
// session at the provider, or without it all of the subject's.
func (p *Provider) SignedOut(ctx context.Context, raw string) (session, subject string, err error) {
	found, err := p.discover(ctx)
	if err != nil {
		return "", "", err
	}
	failures := p.keys.failures.Load()
	token, err := p.verifier(found).VerifyLogout(ctx, raw)
	if err != nil {
		return "", "", p.why(failures, err)
	}
	var c struct {
		Events map[string]json.RawMessage `json:"events"`
	}
	if err := token.Claims(&c); err != nil || !strings.HasPrefix(string(c.Events[logoutEvent]), "{") {
		return "", "", fmt.Errorf("%w: the logout event is not an object", ErrInvalid)
	}
	if token.IssuedAt.IsZero() || token.IssuedAt.After(time.Now().Add(leeway)) {
		return "", "", fmt.Errorf("%w: the logout token has no time or is from the future", ErrInvalid)
	}
	return token.SessionID, token.Subject, nil
}

// EndURL is where the browser goes to end the provider's session too. It is empty when the provider has no such page.
func (p *Provider) EndURL(ctx context.Context, idToken, back string) string {
	if _, err := p.discover(ctx); err != nil || p.endSession == "" {
		return ""
	}
	u, err := url.Parse(p.endSession)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_id", p.cfg.ClientID)
	q.Set("id_token_hint", idToken)
	q.Set("post_logout_redirect_uri", back)
	u.RawQuery = q.Encode()
	return u.String()
}
