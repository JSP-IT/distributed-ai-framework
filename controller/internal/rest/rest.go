// Package rest has the integration API and serves the management console.
package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/JSP-IT/distributed-ai-framework/api"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/core"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/signin"
	"github.com/JSP-IT/distributed-ai-framework/internal/version"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

const (
	cookieName  = "daf_session"
	sessionAge  = 12 * 3600
	summaryPath = "/api/v1/summary"
	smallBody   = 1 << 20
	jobBody     = 64 << 20
	// CSRFHeader must come with every change that uses the session cookie. Other sites cannot send it.
	CSRFHeader = "X-Requested-With"
)

type request struct {
	*http.Request
	w http.ResponseWriter
	p *core.Principal
}

// Route is one operation of the API. Role is the role that it names, and core decides who has it:
// what a viewer may do is for everyone, the rest for that role and administrators. Public needs no sign-in.
type Route struct {
	Method, Path, Role string
	body               int64
	do                 func(*request) (any, error)
}

// Public marks a route that works without signing in.
const Public = "public"

// Server serves the API and the console.
type Server struct {
	e             *core.Engine
	log           *slog.Logger
	secure        bool
	trustProxy    bool
	public        string
	sso           *signin.Provider // nil without single sign-on
	ssoName       string
	local         bool   // signing in with a password
	summaryOrigin string // the start page that may read the summary; empty for none
	index         []byte
	Routes        []Route
}

type created struct {
	status int
	body   any
}

type noContent struct{}

// New makes the HTTP handler.
func New(e *core.Engine, console fs.FS, cfg *config.Config, log *slog.Logger) (*Server, http.Handler) {
	s := &Server{e: e, log: log, secure: strings.HasPrefix(cfg.PublicURL, "https://"), trustProxy: cfg.TrustProxy, public: cfg.PublicURL, local: cfg.LocalLogin, summaryOrigin: cfg.SummaryOrigin}
	s.index, _ = fs.ReadFile(console, "index.html")
	if cfg.SSO != nil {
		s.sso, s.ssoName = signin.New(*cfg.SSO, cfg.PublicURL+callbackPath), cfg.SSO.Name
	}
	s.Routes = s.routes()
	mux := http.NewServeMux()
	for _, r := range s.Routes {
		mux.HandleFunc(r.Method+" "+r.Path, func(w http.ResponseWriter, req *http.Request) { s.serve(w, req, r) })
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		s.problem(w, &core.Problem{Status: 404, Code: "not_found", Message: "there is no such operation"})
	})
	mux.Handle("/", consoleHandler(console))
	return s, s.protect(mux)
}

func (s *Server) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		defer func() {
			if err := recover(); err != nil {
				if err == http.ErrAbortHandler {
					panic(err)
				}
				s.log.Error("request", "path", r.URL.Path, "panic", err, "stack", string(debug.Stack()))
				s.problem(w, &core.Problem{Status: 500, Code: "internal", Message: "internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// address is where the request comes from. With one trusted proxy in front it is the last address of X-Forwarded-For,
// because the proxy adds the one it sees to the end; the ones before it come from the client and can be anything.
func (s *Server) address(r *http.Request) string {
	if v := r.Header.Values("X-Forwarded-For"); s.trustProxy && len(v) > 0 {
		last := v[len(v)-1]
		last = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
		if a, err := netip.ParseAddr(last); err == nil {
			return a.Unmap().String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) principal(r *http.Request) (*core.Principal, error) {
	refused := &core.Problem{Status: 401, Code: "unauthenticated", Message: "sign in or give a valid API token"}
	var p *core.Principal
	var err error
	if a := r.Header.Get("Authorization"); a != "" {
		token, ok := strings.CutPrefix(a, "Bearer ")
		if !ok {
			return nil, refused
		}
		p, err = s.e.ByToken(r.Context(), s.address(r), token)
	} else {
		c, cerr := r.Cookie(cookieName)
		if cerr != nil {
			return nil, refused
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(CSRFHeader) == "" {
			return nil, &core.Problem{Status: 403, Code: "csrf", Message: "the header " + CSRFHeader + " is missing"}
		}
		p, err = s.e.BySession(r.Context(), s.address(r), c.Value)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refused
	}
	return p, err
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, route Route) {
	w.Header().Set("Cache-Control", "no-store")
	if route.Path == summaryPath {
		s.shareSummary(w, r)
	}
	req := &request{Request: r, w: w}
	if route.Role != Public {
		p, err := s.principal(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !p.Can(route.Role) {
			s.problem(w, &core.Problem{Status: 403, Code: "forbidden", Message: "this needs the role " + route.Role})
			return
		}
		req.p = p
	}
	limit := route.body
	if limit == 0 {
		limit = smallBody
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	out, err := route.do(req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch v := out.(type) {
	case nil: // written already
	case noContent:
		w.WriteHeader(http.StatusNoContent)
	case created:
		s.json(w, v.status, v.body)
	default:
		s.json(w, http.StatusOK, v)
	}
}

// shareSummary lets one other origin read this answer with the person's own session, also the one that asks to sign in.
// It is the only place where the API is open to another origin: there is no answer to a preflight request, so other
// methods and headers of other origins stay closed.
func (s *Server) shareSummary(w http.ResponseWriter, r *http.Request) {
	if s.summaryOrigin == "" || r.Method != http.MethodGet {
		return
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	if r.Header.Get("Origin") == s.summaryOrigin {
		h.Set("Access-Control-Allow-Origin", s.summaryOrigin)
		h.Set("Access-Control-Allow-Credentials", "true")
	}
}

func (s *Server) json(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		s.log.Error("response", "error", err)
		s.problem(w, &core.Problem{Status: 500, Code: "internal", Message: "internal error"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var p *core.Problem
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &p):
	case errors.As(err, &tooLarge):
		p = &core.Problem{Status: 413, Code: "too_large", Message: fmt.Sprintf("the request is larger than %d MB", tooLarge.Limit>>20)}
	case r.Context().Err() != nil:
		return // the client has gone
	default:
		s.log.Error("request", "method", r.Method, "path", r.URL.Path, "error", err)
		p = &core.Problem{Status: 500, Code: "internal", Message: "internal error"}
	}
	s.problem(w, p)
}

// problem answers as RFC 9457 says.
func (s *Server) problem(w http.ResponseWriter, p *core.Problem) {
	raw, _ := json.Marshal(map[string]any{"type": "about:blank", "title": http.StatusText(p.Status), "status": p.Status, "code": p.Code, "detail": p.Message})
	w.Header().Set("Content-Type", "application/problem+json")
	if p.Status == 429 {
		w.Header().Set("Retry-After", "900")
	}
	w.WriteHeader(p.Status)
	_, _ = w.Write(raw)
}

func (r *request) read(v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err
		}
		return &core.Problem{Status: 400, Code: "bad_request", Message: "the request is not valid JSON for this operation: " + err.Error()}
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return &core.Problem{Status: 400, Code: "bad_request", Message: "the request has more than one JSON document"}
	}
	return nil
}

func (r *request) q(name string) string { return r.URL.Query().Get(name) }

func (r *request) number(name string, def, low, high int) (int, error) {
	v := r.q(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < low || n > high {
		return 0, &core.Problem{Status: 422, Code: "invalid", Message: fmt.Sprintf("%s must be from %d to %d", name, low, high)}
	}
	return n, nil
}

type list struct {
	Items any `json:"items"`
}

func items(v any, err error) (any, error) { return list{v}, err }

func done(err error) (any, error) { return noContent{}, err }

type idBody struct {
	ID string `json:"id"`
}

func (s *Server) me(p *core.Principal) map[string]any {
	return map[string]any{"id": p.UserID, "name": p.Name, "displayName": p.DisplayName, "email": p.Email, "role": p.Role, "language": p.Language, "maxClassification": p.MaxClassification}
}

func (s *Server) setCookie(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
}

func (s *Server) routes() []Route {
	e := s.e
	const viewer, auditor, operator, admin = "viewer", "auditor", "operator", "admin"
	return []Route{
		// Health and description
		{Method: "GET", Path: "/healthz", Role: Public, do: func(*request) (any, error) { return map[string]string{"status": "ok"}, nil }},
		{Method: "GET", Path: "/readyz", Role: Public, do: func(r *request) (any, error) {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if err := e.DB().Ping(ctx); err != nil {
				return nil, &core.Problem{Status: 503, Code: "not_ready", Message: "the database does not answer"}
			}
			return map[string]string{"status": "ok"}, nil
		}},
		{Method: "GET", Path: "/api/v1/openapi.json", Role: Public, do: func(r *request) (any, error) {
			r.w.Header().Set("Content-Type", "application/json")
			_, err := r.w.Write(api.OpenAPI)
			return nil, err
		}},
		{Method: "GET", Path: "/api/v1/info", Role: viewer, do: func(*request) (any, error) {
			return map[string]any{"name": "distributed-ai-framework", "version": version.Version, "apiVersion": "v1", "modes": []string{"batch", "pipeline"},
				"classifications": scheduler.Classifications(), "categories": workloads.Categories,
				"limits": map[string]int{"items": core.MaxItems, "tasks": core.MaxTasks, "stages": core.MaxStages, "requestBytes": jobBody}}, nil
		}},
		{Method: "GET", Path: "/metrics", Role: viewer, do: s.prometheus},

		// Session
		{Method: "POST", Path: "/api/v1/auth/login", Role: Public, do: func(r *request) (any, error) {
			var b struct{ Email, Password string }
			if err := r.read(&b); err != nil {
				return nil, err
			}
			token, err := e.Login(r.Context(), s.address(r.Request), strings.TrimSpace(b.Email), b.Password)
			if err != nil {
				return nil, err
			}
			p, err := e.BySession(r.Context(), s.address(r.Request), token)
			if err != nil {
				return nil, err
			}
			s.setCookie(r.w, token, sessionAge)
			return s.me(p), nil
		}},
		{Method: "POST", Path: "/api/v1/auth/logout", Role: viewer, do: func(r *request) (any, error) {
			idToken := ""
			if c, err := r.Cookie(cookieName); err == nil {
				if idToken, err = e.Logout(r.Context(), c.Value); err != nil {
					return nil, err
				}
			}
			s.setCookie(r.w, "", -1)
			return s.afterLogout(r, idToken)
		}},
		{Method: "GET", Path: "/api/v1/me", Role: viewer, do: func(r *request) (any, error) { return s.me(r.p), nil }},
		{Method: "PATCH", Path: "/api/v1/me", Role: viewer, do: func(r *request) (any, error) {
			var b struct {
				DisplayName *string `json:"displayName"`
				Language    *string `json:"language"`
			}
			if err := r.read(&b); err != nil {
				return nil, err
			}
			if r.p.UserID == "" {
				return nil, &core.Problem{Status: 403, Code: "forbidden", Message: "an API token has no profile"}
			}
			return done(e.ChangeUser(r.Context(), r.p.Actor, r.p.UserID, core.UserChange{DisplayName: b.DisplayName, Language: b.Language}))
		}},

		// Single sign-on
		{Method: "GET", Path: "/api/v1/auth/methods", Role: Public, do: s.methods},
		{Method: "GET", Path: "/auth/oidc/login", Role: Public, do: s.startSignOn},
		{Method: "GET", Path: callbackPath, Role: Public, do: s.finishSignOn},
		{Method: "POST", Path: "/auth/oidc/backchannel-logout", Role: Public, body: 64 << 10, do: s.signedOutElsewhere},

		// Cluster
		{Method: "GET", Path: "/api/v1/overview", Role: viewer, do: func(r *request) (any, error) { return e.Overview(r.Context()) }},
		{Method: "GET", Path: summaryPath, Role: viewer, do: func(r *request) (any, error) { return e.StartPage(r.Context(), r.p) }},
		{Method: "GET", Path: "/api/v1/events", Role: viewer, do: s.events},
		{Method: "GET", Path: "/api/v1/cluster/metrics", Role: viewer, do: func(r *request) (any, error) {
			h, err := r.number("hours", 1, 1, 2160)
			if err != nil {
				return nil, err
			}
			return items(e.Metrics(r.Context(), "", h))
		}},
		{Method: "GET", Path: "/api/v1/stats", Role: viewer, do: func(r *request) (any, error) {
			h, err := r.number("hours", 24, 1, 2160)
			if err != nil {
				return nil, err
			}
			return e.Stats(r.Context(), h)
		}},
		{Method: "GET", Path: "/api/v1/models", Role: viewer, do: func(*request) (any, error) { return items(e.Models(), nil) }},
		{Method: "GET", Path: "/api/v1/nodes", Role: viewer, do: func(r *request) (any, error) { return items(e.Nodes(r.Context(), r.q("revoked") == "true")) }},
		{Method: "GET", Path: "/api/v1/nodes/{id}", Role: viewer, do: func(r *request) (any, error) { return e.Node(r.Context(), r.PathValue("id")) }},
		{Method: "GET", Path: "/api/v1/nodes/{id}/metrics", Role: viewer, do: func(r *request) (any, error) {
			h, err := r.number("hours", 1, 1, 2160)
			if err != nil {
				return nil, err
			}
			if _, err := e.Node(r.Context(), r.PathValue("id")); err != nil {
				return nil, err
			}
			return items(e.Metrics(r.Context(), r.PathValue("id"), h))
		}},
		{Method: "PATCH", Path: "/api/v1/nodes/{id}", Role: admin, do: func(r *request) (any, error) {
			var c core.NodeChange
			if err := r.read(&c); err != nil {
				return nil, err
			}
			return done(e.ChangeNode(r.Context(), r.p.Actor, r.PathValue("id"), c))
		}},
		{Method: "POST", Path: "/api/v1/nodes/{id}/pause", Role: operator, do: s.switchNode("pause")},
		{Method: "POST", Path: "/api/v1/nodes/{id}/resume", Role: operator, do: s.switchNode("resume")},
		{Method: "POST", Path: "/api/v1/nodes/{id}/stop", Role: operator, do: s.switchNode("stop")},
		{Method: "POST", Path: "/api/v1/nodes/{id}/revoke", Role: admin, do: func(r *request) (any, error) {
			return done(e.RevokeNode(r.Context(), r.p.Actor, r.PathValue("id")))
		}},

		// Enrollment
		{Method: "GET", Path: "/api/v1/enrollment/tokens", Role: admin, do: func(r *request) (any, error) { return items(e.EnrollmentTokens(r.Context())) }},
		{Method: "POST", Path: "/api/v1/enrollment/tokens", Role: admin, do: func(r *request) (any, error) {
			var b struct {
				Label          string `json:"label"`
				ExpiresInHours int    `json:"expiresInHours"`
			}
			if err := r.read(&b); err != nil {
				return nil, err
			}
			if b.ExpiresInHours == 0 {
				b.ExpiresInHours = 24
			}
			id, token, expires, err := e.CreateEnrollmentToken(r.Context(), r.p.Actor, b.Label, time.Duration(b.ExpiresInHours)*time.Hour)
			return created{201, map[string]any{"id": id, "token": token, "expiresAt": expires}}, err
		}},
		{Method: "DELETE", Path: "/api/v1/enrollment/tokens/{id}", Role: admin, do: func(r *request) (any, error) {
			return done(e.RevokeEnrollmentToken(r.Context(), r.p.Actor, r.PathValue("id")))
		}},
		{Method: "GET", Path: "/api/v1/enrollment/requests", Role: admin, do: func(r *request) (any, error) { return items(e.Enrollments(r.Context())) }},
		{Method: "POST", Path: "/api/v1/enrollment/requests/{id}/approve", Role: admin, do: func(r *request) (any, error) {
			id, err := e.Decide(r.Context(), r.p.Actor, r.PathValue("id"), true)
			return map[string]string{"nodeId": id}, err
		}},
		{Method: "POST", Path: "/api/v1/enrollment/requests/{id}/reject", Role: admin, do: func(r *request) (any, error) {
			_, err := e.Decide(r.Context(), r.p.Actor, r.PathValue("id"), false)
			return done(err)
		}},

		// Workloads
		{Method: "GET", Path: "/api/v1/workloads", Role: viewer, do: func(r *request) (any, error) { return items(e.Workloads(r.Context())) }},
		{Method: "POST", Path: "/api/v1/workloads", Role: admin, do: func(r *request) (any, error) {
			var n core.NewWorkload
			if err := r.read(&n); err != nil {
				return nil, err
			}
			return created{201, map[string]string{"name": n.Name, "version": n.Version, "status": "draft"}}, e.CreateWorkload(r.Context(), r.p.Actor, n)
		}},
		{Method: "PUT", Path: "/api/v1/workloads/{name}/{version}/status", Role: admin, do: func(r *request) (any, error) {
			var b struct {
				Status string `json:"status"`
			}
			if err := r.read(&b); err != nil {
				return nil, err
			}
			return done(e.SetWorkloadStatus(r.Context(), r.p.Actor, r.PathValue("name"), r.PathValue("version"), b.Status))
		}},

		// Jobs
		{Method: "POST", Path: "/api/v1/jobs", Role: operator, body: jobBody, do: func(r *request) (any, error) {
			var n core.NewJob
			if err := r.read(&n); err != nil {
				return nil, err
			}
			id, isNew, err := e.Submit(r.Context(), r.p, r.Header.Get("Idempotency-Key"), n)
			if err != nil {
				return nil, err
			}
			if !isNew {
				return idBody{id}, nil
			}
			r.w.Header().Set("Location", "/api/v1/jobs/"+id)
			return created{201, idBody{id}}, nil
		}},
		{Method: "GET", Path: "/api/v1/jobs", Role: viewer, do: func(r *request) (any, error) {
			n, err := r.number("limit", 50, 1, 200)
			if err != nil {
				return nil, err
			}
			return items(e.Jobs(r.Context(), r.p, r.q("status"), r.q("search"), r.q("after"), n))
		}},
		{Method: "GET", Path: "/api/v1/jobs/{id}", Role: viewer, do: func(r *request) (any, error) { return e.Job(r.Context(), r.p, r.PathValue("id")) }},
		{Method: "DELETE", Path: "/api/v1/jobs/{id}", Role: operator, do: func(r *request) (any, error) {
			return done(e.DeleteJob(r.Context(), r.p, r.PathValue("id")))
		}},
		{Method: "POST", Path: "/api/v1/jobs/{id}/cancel", Role: operator, do: func(r *request) (any, error) {
			return done(e.Cancel(r.Context(), r.p, r.PathValue("id")))
		}},
		{Method: "POST", Path: "/api/v1/jobs/{id}/retry", Role: operator, do: func(r *request) (any, error) {
			return done(e.Retry(r.Context(), r.p, r.PathValue("id")))
		}},
		{Method: "GET", Path: "/api/v1/jobs/{id}/tasks", Role: viewer, do: func(r *request) (any, error) {
			n, err := r.number("limit", 100, 1, 1000)
			if err != nil {
				return nil, err
			}
			off, err := r.number("offset", 0, 0, core.MaxTasks)
			if err != nil {
				return nil, err
			}
			return items(e.Tasks(r.Context(), r.p, r.PathValue("id"), r.q("stage"), r.q("status"), n, off))
		}},
		{Method: "GET", Path: "/api/v1/jobs/{id}/results", Role: viewer, do: s.results},
		{Method: "GET", Path: "/api/v1/tasks/{id}", Role: viewer, do: func(r *request) (any, error) {
			return e.TaskDetail(r.Context(), r.p, r.PathValue("id"))
		}},
		{Method: "GET", Path: "/api/v1/queue", Role: viewer, do: func(r *request) (any, error) { return items(e.Queue(r.Context(), r.p)) }},
		{Method: "GET", Path: "/api/v1/attempts", Role: viewer, do: func(r *request) (any, error) {
			n, err := r.number("limit", 100, 1, 500)
			if err != nil {
				return nil, err
			}
			var before *time.Time
			if v := r.q("before"); v != "" {
				t, err := time.Parse(time.RFC3339Nano, v)
				if err != nil {
					return nil, &core.Problem{Status: 422, Code: "invalid", Message: "before must be a time such as 2027-01-15T12:00:00Z"}
				}
				before = &t
			}
			return items(e.Attempts(r.Context(), r.p, r.q("node"), r.q("status"), before, n))
		}},

		// Notifications, audit log and access
		{Method: "GET", Path: "/api/v1/notifications", Role: viewer, do: func(r *request) (any, error) {
			n, err := r.number("limit", 100, 1, 500)
			if err != nil {
				return nil, err
			}
			return items(e.Notifications(r.Context(), r.p, r.q("open") == "true", n))
		}},
		{Method: "POST", Path: "/api/v1/notifications/acknowledge", Role: operator, do: func(r *request) (any, error) {
			return done(e.Acknowledge(r.Context(), r.p.Actor, ""))
		}},
		{Method: "POST", Path: "/api/v1/notifications/{id}/acknowledge", Role: operator, do: func(r *request) (any, error) {
			return done(e.Acknowledge(r.Context(), r.p.Actor, r.PathValue("id")))
		}},
		{Method: "GET", Path: "/api/v1/audit", Role: auditor, do: func(r *request) (any, error) {
			n, err := r.number("limit", 100, 1, 500)
			if err != nil {
				return nil, err
			}
			return items(e.AuditLog(r.Context(), r.p, r.q("action"), r.q("after"), n))
		}},
		{Method: "GET", Path: "/api/v1/users", Role: auditor, do: func(r *request) (any, error) { return items(e.Users(r.Context())) }},
		{Method: "POST", Path: "/api/v1/users", Role: admin, do: func(r *request) (any, error) {
			var n core.NewUser
			if err := r.read(&n); err != nil {
				return nil, err
			}
			id, err := e.CreateUser(r.Context(), r.p.Actor, n)
			return created{201, idBody{id}}, err
		}},
		{Method: "PATCH", Path: "/api/v1/users/{id}", Role: admin, do: func(r *request) (any, error) {
			var c core.UserChange
			if err := r.read(&c); err != nil {
				return nil, err
			}
			return done(e.ChangeUser(r.Context(), r.p.Actor, r.PathValue("id"), c))
		}},
		{Method: "GET", Path: "/api/v1/tokens", Role: auditor, do: func(r *request) (any, error) { return items(e.APITokens(r.Context())) }},
		{Method: "POST", Path: "/api/v1/tokens", Role: admin, do: func(r *request) (any, error) {
			var n core.NewAPIToken
			if err := r.read(&n); err != nil {
				return nil, err
			}
			id, token, err := e.CreateAPIToken(r.Context(), r.p.Actor, n)
			return created{201, map[string]string{"id": id, "token": token}}, err
		}},
		{Method: "DELETE", Path: "/api/v1/tokens/{id}", Role: admin, do: func(r *request) (any, error) {
			return done(e.RevokeAPIToken(r.Context(), r.p.Actor, r.PathValue("id")))
		}},
	}
}

func (s *Server) switchNode(action string) func(*request) (any, error) {
	return func(r *request) (any, error) {
		return done(s.e.SwitchNode(r.Context(), r.p.Actor, r.PathValue("id"), action))
	}
}

// results gives one page as JSON, or everything as JSON Lines with format=jsonl.
func (s *Server) results(r *request) (any, error) {
	limit, err := r.number("limit", 200, 1, 1000)
	if err != nil {
		return nil, err
	}
	offset, err := r.number("offset", 0, 0, core.MaxTasks)
	if err != nil {
		return nil, err
	}
	id, stage := r.PathValue("id"), r.q("stage")
	switch r.q("format") {
	case "", "json":
		return s.e.Results(r.Context(), r.p, id, stage, limit, offset)
	case "jsonl":
	default:
		return nil, &core.Problem{Status: 422, Code: "invalid", Message: "format must be json or jsonl"}
	}
	started := false
	enc := json.NewEncoder(r.w)
	for {
		page, err := s.e.Results(r.Context(), r.p, id, stage, limit, offset)
		if err != nil {
			if started {
				panic(http.ErrAbortHandler) // a broken connection tells the client that something is missing
			}
			return nil, err
		}
		if !started {
			r.w.Header().Set("Content-Type", "application/jsonl")
			r.w.Header().Set("Content-Disposition", `attachment; filename="results-`+page.JobID+`.jsonl"`)
			started = true
		}
		for _, it := range page.Items {
			if err := enc.Encode(it); err != nil {
				return nil, nil
			}
		}
		if page.Next == nil {
			return nil, nil
		}
		offset = *page.Next
	}
}

// events tells which parts have changed, as Server-Sent Events, at most twice a second.
func (s *Server) events(r *request) (any, error) {
	c := http.NewResponseController(r.w)
	_ = c.SetWriteDeadline(time.Time{})
	r.w.Header().Set("Content-Type", "text/event-stream")
	r.w.Header().Set("X-Accel-Buffering", "no")
	sub, stop := s.e.Subscribe()
	defer stop()
	write := func(format string, a ...any) bool {
		_, err := fmt.Fprintf(r.w, format, a...)
		return err == nil && c.Flush() == nil
	}
	if !write(": connected\n\n") {
		return nil, nil
	}
	alive := time.NewTicker(20 * time.Second)
	defer alive.Stop()
	// The role or the session can end while the page is open.
	end := time.NewTimer(10 * time.Minute)
	defer end.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil, nil
		case <-end.C:
			return nil, nil // the browser connects again by itself
		case <-alive.C:
			if !write(": alive\n\n") {
				return nil, nil
			}
		case <-sub.Ready:
			topics := sub.Take()
			if len(topics) == 0 {
				continue // the event before this one had them already
			}
			if i := slices.Index(topics, "session"); i >= 0 {
				// Somebody's session has ended. If it was this one, the page is told and the stream ends.
				if _, err := s.principal(r.Request); err != nil {
					write("event: change\ndata: {\"topics\":[\"session\"]}\n\n")
					return nil, nil
				}
				if topics = slices.Delete(topics, i, i+1); len(topics) == 0 {
					continue
				}
			}
			raw, _ := json.Marshal(map[string]any{"topics": topics})
			if !write("event: change\ndata: %s\n\n", raw) {
				return nil, nil
			}
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
				return nil, nil
			}
		}
	}
}

func (s *Server) prometheus(r *request) (any, error) {
	o, err := s.e.Overview(r.Context())
	if err != nil {
		return nil, err
	}
	r.w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	for _, m := range []struct {
		name, help string
		value      float64
	}{
		{"daf_nodes", "Enrolled nodes", float64(o.Nodes.Total)},
		{"daf_nodes_online", "Connected nodes", float64(o.Nodes.Online)},
		{"daf_nodes_accepting", "Nodes that take new tasks", float64(o.Nodes.Accepting)},
		{"daf_cpu_percent", "Processor use of the connected nodes, weighted by cores", o.Resources.CPUPercent},
		{"daf_memory_available_megabytes", "Available memory of the connected nodes", float64(o.Resources.MemoryAvailableMB)},
		{"daf_slots", "Tasks that the nodes can run at the same time", float64(o.Resources.Slots)},
		{"daf_tasks_queued", "Tasks in the queue", float64(o.Tasks.Queued)},
		{"daf_tasks_running", "Tasks on the nodes", float64(o.Tasks.Running)},
		{"daf_jobs_open", "Jobs that have not finished", float64(o.Jobs.Open)},
		{"daf_notifications_open", "Notifications that nobody has acknowledged", float64(o.OpenNotifications)},
	} {
		if _, err := fmt.Fprintf(r.w, "# HELP %s %s\n# TYPE %s gauge\n%s %g\n", m.name, m.help, m.name, m.name, m.value); err != nil {
			break
		}
	}
	return nil, nil
}

func consoleHandler(files fs.FS) http.Handler {
	index, _ := fs.ReadFile(files, "index.html")
	server := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(files, name); name != "" && err == nil && !info.IsDir() && name != "index.html" && !strings.HasPrefix(name, ".") {
			if strings.HasPrefix(name, "assets/") { // the names have a hash of the content
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			server.ServeHTTP(w, r)
			return
		}
		// Every page of the console is the same document; a missing file is an error. Files are in the root and in assets;
		// a dot further down belongs to a page, such as /workloads/text.summarize/1.0.0.
		if strings.HasPrefix(name, "assets/") || (!strings.Contains(name, "/") && strings.Contains(name, ".")) {
			http.NotFound(w, r)
			return
		}
		if index == nil {
			http.Error(w, "The console has not been built: run npm ci and npm run build in dashboard/.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}
