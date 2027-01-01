// Package config reads the controller's settings from environment variables. Every secret can also come from a file
// with the _FILE ending, as with Docker secrets.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config has the controller's settings.
type Config struct {
	DatabaseURL string
	SecretKey   []byte

	HTTPAddr  string
	PublicURL string // the console's address in a browser; https makes the cookie secure
	TLSCert   string // optional certificate for the console and the API
	TLSKey    string
	// TrustProxy believes the last address of X-Forwarded-For, which exactly one proxy in front has added.
	TrustProxy bool

	GRPCAddr  string
	GRPCNames []string // names and addresses that agents use for the controller

	AdminEmail    string
	AdminPassword string

	SSO        *SingleSignOn // nil without single sign-on
	LocalLogin bool          // signing in with a password; only single sign-on can replace it

	SummaryOrigin string // the one other origin that may read /api/v1/summary in a browser; empty for none

	Heartbeat time.Duration
	Lease     time.Duration
	NodeCert  time.Duration

	HistoryDays int // 0 keeps finished jobs until someone deletes them
	MetricsDays int
}

// SingleSignOn has the settings of an OpenID Connect provider.
type SingleSignOn struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Name         string // on the sign-in button; empty for a translated text
}

type reader struct {
	get  func(string) string
	errs []error
}

func (r *reader) text(name, def string) string {
	if v := strings.TrimSpace(r.get(name)); v != "" {
		return v
	}
	return def
}

func (r *reader) secret(name string) string {
	if f := r.get(name + "_FILE"); f != "" {
		raw, err := os.ReadFile(f)
		if err != nil {
			r.errs = append(r.errs, fmt.Errorf("%s_FILE: %w", name, err))
		}
		return strings.TrimSpace(string(raw))
	}
	return strings.TrimSpace(r.get(name))
}

func (r *reader) number(name string, def, low, high int) int {
	v := r.text(name, strconv.Itoa(def))
	n, err := strconv.Atoi(v)
	if err != nil || n < low || n > high {
		r.errs = append(r.errs, fmt.Errorf("%s must be a number from %d to %d", name, low, high))
	}
	return n
}

func (r *reader) yes(name string, def bool) bool {
	switch r.text(name, strconv.FormatBool(def)) {
	case "true":
		return true
	case "false":
	default:
		r.errs = append(r.errs, fmt.Errorf("%s must be true or false", name))
	}
	return false
}

// Load reads and checks the settings; get is os.Getenv.
func Load(get func(string) string) (*Config, error) {
	r := &reader{get: get}
	c := &Config{
		DatabaseURL: r.secret("DAF_DATABASE_URL"), HTTPAddr: r.text("DAF_HTTP_ADDR", "127.0.0.1:8520"),
		PublicURL: strings.TrimRight(r.text("DAF_PUBLIC_URL", "http://localhost:8520"), "/"),
		TLSCert:   r.text("DAF_HTTP_TLS_CERT", ""), TLSKey: r.text("DAF_HTTP_TLS_KEY", ""), TrustProxy: r.yes("DAF_TRUST_PROXY", false),
		GRPCAddr: r.text("DAF_GRPC_ADDR", ":8521"), AdminEmail: r.text("DAF_ADMIN_EMAIL", ""), AdminPassword: r.secret("DAF_ADMIN_PASSWORD"),
		Heartbeat:   time.Duration(r.number("DAF_HEARTBEAT_SECONDS", 5, 1, 60)) * time.Second,
		Lease:       time.Duration(r.number("DAF_LEASE_SECONDS", 30, 3, 3600)) * time.Second,
		NodeCert:    time.Duration(r.number("DAF_NODE_CERT_DAYS", 30, 1, 365)) * 24 * time.Hour,
		HistoryDays: r.number("DAF_HISTORY_DAYS", 90, 0, 36500), MetricsDays: r.number("DAF_METRICS_DAYS", 14, 1, 3650),
	}
	for n := range strings.SplitSeq(r.text("DAF_GRPC_NAMES", "localhost,127.0.0.1"), ",") {
		if n = strings.TrimSpace(n); n != "" {
			c.GRPCNames = append(c.GRPCNames, n)
		}
	}
	if c.DatabaseURL == "" {
		r.errs = append(r.errs, errors.New("DAF_DATABASE_URL is missing"))
	}
	key, err := base64.StdEncoding.DecodeString(r.secret("DAF_SECRET_KEY"))
	if err != nil || len(key) != 32 {
		r.errs = append(r.errs, errors.New("DAF_SECRET_KEY must be 32 random bytes in base64 (openssl rand -base64 32)"))
	}
	c.SecretKey = key
	if u, err := url.Parse(c.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.errs = append(r.errs, errors.New("DAF_PUBLIC_URL must look like https://ai.example.com"))
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		r.errs = append(r.errs, errors.New("DAF_HTTP_TLS_CERT and DAF_HTTP_TLS_KEY are needed together"))
	}
	if c.Lease < 2*c.Heartbeat {
		r.errs = append(r.errs, errors.New("DAF_LEASE_SECONDS must be at least twice DAF_HEARTBEAT_SECONDS"))
	}
	c.SummaryOrigin = r.origin("SUMMARY_ORIGIN")
	c.SSO, c.LocalLogin = r.singleSignOn()
	return c, errors.Join(r.errs...)
}

var originForm = regexp.MustCompile(`^https?://[a-z0-9-]+(\.[a-z0-9-]+)*(:[1-9][0-9]{0,4})?$`)

// origin reads an address in the form in which a browser sends it in the header Origin, because the two are compared as
// they are. So capital letters, a path, a slash at the end and the usual port of the scheme are mistakes.
func (r *reader) origin(name string) string {
	v := r.text(name, "")
	if v == "" {
		return ""
	}
	u, err := url.Parse(v)
	if err == nil && u.Port() != "" {
		_, err = strconv.ParseUint(u.Port(), 10, 16)
	}
	if err != nil || !originForm.MatchString(v) || (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		r.errs = append(r.errs, fmt.Errorf("%s must be one origin such as https://workbench.example.com: small letters, no path, no slash at the end and no usual port", name))
		return ""
	}
	return v
}

// singleSignOn reads the settings that have the same names in every application of the same owner, so without DAF_.
func (r *reader) singleSignOn() (*SingleSignOn, bool) {
	s := &SingleSignOn{Issuer: r.text("OIDC_ISSUER", ""), ClientID: r.text("OIDC_CLIENT_ID", ""), ClientSecret: r.secret("OIDC_CLIENT_SECRET"), Name: r.text("OIDC_PROVIDER_NAME", "")}
	insecure, local := r.yes("OIDC_ALLOW_HTTP", false), r.yes("AUTH_LOCAL_LOGIN", true)
	if s.Issuer == "" && s.ClientID == "" && s.ClientSecret == "" {
		return nil, true // alone; there is only the password
	}
	if s.Issuer == "" || s.ClientID == "" || s.ClientSecret == "" {
		r.errs = append(r.errs, errors.New("OIDC_ISSUER, OIDC_CLIENT_ID and OIDC_CLIENT_SECRET are needed together"))
		return nil, true
	}
	u, err := url.Parse(s.Issuer)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		r.errs = append(r.errs, errors.New("OIDC_ISSUER must look like https://auth.example.com/realms/example"))
		return nil, true
	}
	if host := u.Hostname(); u.Scheme == "http" && !insecure && host != "localhost" && !strings.HasSuffix(host, ".localhost") {
		r.errs = append(r.errs, errors.New("OIDC_ISSUER must use https; OIDC_ALLOW_HTTP=true allows http in a network that you trust"))
	}
	return s, local
}
