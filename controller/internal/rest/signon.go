package rest

import (
	"bytes"
	"cmp"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2"

	"github.com/JSP-IT/distributed-ai-framework/controller/internal/core"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/signin"
)

const (
	callbackPath = "/auth/oidc/callback"
	// A sign-in that is under way has a cookie of its own, so that several pages can sign in at the same time.
	underwayCookie = "daf_signin_"
	// The person has just signed out: the page says so and does not lead straight back to the provider.
	signedOutCookie = "daf_signed_out"
	// The page has just led to the provider by itself. If it is shown again already, going there does not help.
	sentCookie = "daf_signin_sent"
)

// underway is what the callback needs of the beginning. Only the browser that began has it.
type underway struct {
	State     string `json:"s"`
	Nonce     string `json:"n"`
	Verifier  string `json:"v"`
	Next      string `json:"p"`
	Chosen    string `json:"l,omitempty"`
	Suggested string `json:"u,omitempty"`
}

// laxCookie is for the way to the provider and back. The provider is another site, and a strict cookie would not come along.
func (s *Server) laxCookie(w http.ResponseWriter, name, value, path string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, MaxAge: age, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
}

func has(r *request, cookie string) bool {
	_, err := r.Cookie(cookie)
	return err == nil
}

// localPath accepts only a page of this console as the place to go after signing in.
func localPath(v string) string {
	u, err := url.Parse(v)
	if err != nil || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.Contains(v, "\\") || u.Host != "" || strings.HasPrefix(u.Path, "/auth/") {
		return "/"
	}
	return v
}

func language(values ...string) string {
	for _, v := range values {
		if v == "en" || v == "fi" {
			return v
		}
	}
	return ""
}

var noSingleSignOn = &core.Problem{Status: 404, Code: "not_found", Message: "single sign-on is not in use"}

// methods tells the console how people sign in here, and whether its page should lead straight to the provider.
func (s *Server) methods(r *request) (any, error) {
	out := has(r, signedOutCookie) && s.sso != nil
	return map[string]any{"password": s.local, "singleSignOn": s.sso != nil, "providerName": s.ssoName, "signedOut": out,
		"redirect": s.sso != nil && !s.local && !out && !has(r, sentCookie)}, nil
}

func (s *Server) startSignOn(r *request) (any, error) {
	if s.sso == nil {
		return nil, noSingleSignOn
	}
	// The common start page of several applications keeps the person's language in this cookie.
	shared := ""
	if c, err := r.Cookie("workbench_preferences"); err == nil {
		if q, err := url.ParseQuery(c.Value); err == nil {
			shared = q.Get("language")
		}
	}
	u := underway{State: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Next: localPath(r.q("next")),
		Chosen: language(r.q("lang")), Suggested: language(r.q("ui_locales"), shared)}
	to, err := s.sso.AuthURL(r.Context(), u.State, u.Nonce, u.Verifier, cmp.Or(u.Chosen, u.Suggested))
	if err != nil {
		s.log.Warn("single sign-on", "error", err)
		return s.signInPage(r, http.StatusServiceUnavailable, "sign_in_unavailable")
	}
	raw, _ := json.Marshal(u)
	s.laxCookie(r.w, underwayCookie+u.State[:8], base64.RawURLEncoding.EncodeToString(raw), callbackPath, 600)
	if r.q("auto") == "1" {
		s.laxCookie(r.w, sentCookie, "1", "/", 60)
	}
	return redirect(r, to)
}

func (s *Server) finishSignOn(r *request) (any, error) {
	if s.sso == nil {
		return nil, noSingleSignOn
	}
	state := r.q("state")
	var u underway
	if len(state) >= 8 {
		if c, err := r.Cookie(underwayCookie + state[:8]); err == nil {
			raw, _ := base64.RawURLEncoding.DecodeString(c.Value)
			_ = json.Unmarshal(raw, &u)
			s.laxCookie(r.w, c.Name, "", callbackPath, -1) // it works once
		}
	}
	if u.State == "" || subtle.ConstantTimeCompare([]byte(u.State), []byte(state)) != 1 {
		return s.signInPage(r, http.StatusBadRequest, "sign_in_expired")
	}
	if e := r.q("error"); e != "" || r.q("code") == "" {
		s.log.Warn("single sign-on: the provider refused", "code", e)
		return s.signInPage(r, http.StatusBadRequest, "sign_in_failed")
	}
	who, err := s.sso.Exchange(r.Context(), r.q("code"), u.Verifier, u.Nonce)
	if err != nil {
		s.log.Warn("single sign-on", "error", err)
		if errors.Is(err, signin.ErrUnavailable) {
			return s.signInPage(r, http.StatusServiceUnavailable, "sign_in_unavailable")
		}
		return s.signInPage(r, http.StatusBadRequest, "sign_in_failed")
	}
	token, err := s.e.SignOn(r.Context(), s.address(r.Request), who, u.Chosen, u.Suggested)
	var p *core.Problem
	if errors.As(err, &p) {
		return s.signInPage(r, p.Status, p.Code)
	} else if err != nil {
		return nil, err
	}
	if c, err := r.Cookie(cookieName); err == nil { // the session that this one replaces
		if _, err := s.e.Logout(r.Context(), c.Value); err != nil {
			s.log.Warn("the earlier session", "error", err)
		}
	}
	// The strict cookie does not come along with the page after this answer, because the way began at another site. The page
	// has nothing personal, and its own requests have the cookie.
	s.setCookie(r.w, token, sessionAge)
	s.laxCookie(r.w, signedOutCookie, "", "/", -1)
	s.laxCookie(r.w, sentCookie, "", "/", -1)
	return redirect(r, u.Next)
}

// signedOutElsewhere is OpenID Connect Back-Channel Logout: the provider tells that a session has ended. The signature of
// the token is the authorization.
func (s *Server) signedOutElsewhere(r *request) (any, error) {
	if s.sso == nil {
		return nil, noSingleSignOn
	}
	refuse := func(status int, code string) (any, error) {
		s.json(r.w, status, map[string]string{"error": code})
		return nil, nil
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("logout_token") == "" {
		return refuse(http.StatusBadRequest, "invalid_request")
	}
	session, subject, err := s.sso.SignedOut(r.Context(), r.PostForm.Get("logout_token"))
	if errors.Is(err, signin.ErrUnavailable) {
		s.log.Warn("sign-out from the provider", "error", err)
		return refuse(http.StatusServiceUnavailable, "unavailable")
	} else if err != nil {
		s.log.Warn("sign-out from the provider", "error", err)
		return refuse(http.StatusBadRequest, "invalid_request")
	}
	if err := s.e.EndSignOn(r.Context(), session, subject); err != nil {
		return nil, err
	}
	r.w.WriteHeader(http.StatusOK)
	return nil, nil
}

// afterLogout tells the console where to end the provider's session too.
func (s *Server) afterLogout(r *request, idToken string) (any, error) {
	if s.sso == nil {
		return noContent{}, nil
	}
	s.laxCookie(r.w, signedOutCookie, "1", "/", 300)
	if idToken != "" {
		if to := s.sso.EndURL(r.Context(), idToken, s.public+"/"); to != "" {
			return map[string]string{"location": to}, nil
		}
	}
	return noContent{}, nil
}

func redirect(r *request, to string) (any, error) {
	r.w.Header().Set("Location", to)
	r.w.WriteHeader(http.StatusFound)
	return nil, nil
}

// signInPage is the console with the reason why signing in did not work; the console has the texts in both languages.
func (s *Server) signInPage(r *request, status int, code string) (any, error) {
	if s.index == nil {
		http.Error(r.w, code, status)
		return nil, nil
	}
	r.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	r.w.WriteHeader(status)
	_, _ = r.w.Write(bytes.Replace(s.index, []byte("<head>"), []byte(`<head><meta name="signin-problem" content="`+code+`" />`), 1))
	return nil, nil
}
