package config

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	good := map[string]string{"DAF_DATABASE_URL": "postgres://x", "DAF_SECRET_KEY": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	load := func(change map[string]string) (*Config, error) {
		return Load(func(k string) string {
			if v, ok := change[k]; ok {
				return v
			}
			return good[k]
		})
	}
	c, err := load(nil)
	if err != nil || c.HTTPAddr != "127.0.0.1:8520" || c.GRPCAddr != ":8521" || c.Lease != 30*time.Second || c.Heartbeat != 5*time.Second || len(c.GRPCNames) != 2 || c.TrustProxy {
		t.Fatalf("%+v %v", c, err)
	}
	file := filepath.Join(t.TempDir(), "url")
	if err := os.WriteFile(file, []byte("postgres://from-a-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err = load(map[string]string{"DAF_DATABASE_URL_FILE": file}); err != nil || c.DatabaseURL != "postgres://from-a-file" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err = load(map[string]string{"DAF_TRUST_PROXY": "true"}); err != nil || !c.TrustProxy {
		t.Fatalf("%+v %v", c, err)
	}
	if c.SummaryOrigin != "" {
		t.Error("nobody else reads the summary without the setting")
	}
	for origin, want := range map[string]bool{"https://workbench.example.com": true, "http://localhost:8500": true, "https://intra:8443": true,
		"*": false, "null": false, "workbench.example.com": false, "https://workbench.example.com/": false, "https://workbench.example.com/start": false, "https://Workbench.example.com": false,
		"https://workbench.example.com:443": false, "http://workbench.example.com:80": false, "https://a@workbench.example.com": false, "https://*.example.com": false,
		"https://a.example.com,https://b.example.com": false, "https://a.example.com https://b.example.com": false, "https://a.example.com:99999": false, "ftp://a.example.com": false} {
		c, err := load(map[string]string{"SUMMARY_ORIGIN": origin})
		if (err == nil) != want || (want && c.SummaryOrigin != origin) || (!want && !strings.Contains(err.Error(), "SUMMARY_ORIGIN must be one origin")) {
			t.Errorf("SUMMARY_ORIGIN=%s: %v", origin, err)
		}
	}
	sso := func(more map[string]string) map[string]string {
		all := map[string]string{"OIDC_ISSUER": "https://auth.example.com/realms/x", "OIDC_CLIENT_ID": "daf", "OIDC_CLIENT_SECRET": "s"}
		maps.Copy(all, more)
		return all
	}
	if c, err = load(map[string]string{"AUTH_LOCAL_LOGIN": "false", "OIDC_PROVIDER_NAME": "X"}); err != nil || c.SSO != nil || !c.LocalLogin {
		t.Fatalf("without a provider the password stays: %+v %v", c, err)
	}
	if c, err = load(sso(map[string]string{"AUTH_LOCAL_LOGIN": "false", "OIDC_CLIENT_SECRET": "", "OIDC_CLIENT_SECRET_FILE": file})); err != nil || c.SSO == nil || c.SSO.ClientSecret != "postgres://from-a-file" || c.LocalLogin {
		t.Fatalf("%+v %v", c, err)
	}
	for issuer, want := range map[string]bool{"http://localhost:8080/realms/x": true, "http://auth.workbench.localhost": true, "https://auth.internal": true,
		"http://auth.internal": false, "http://notlocalhost": false, "http://localhost.example.com": false, "auth.example.com": false, "ftp://localhost": false} {
		if _, err := load(sso(map[string]string{"OIDC_ISSUER": issuer})); (err == nil) != want {
			t.Errorf("%s: %v", issuer, err)
		}
	}
	if _, err = load(sso(map[string]string{"OIDC_ISSUER": "http://auth.internal", "OIDC_ALLOW_HTTP": "true"})); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]map[string]string{
		"DAF_DATABASE_URL":        {"DAF_DATABASE_URL": ""},
		"DAF_SECRET_KEY":          {"DAF_SECRET_KEY": "c2hvcnQ="},
		"DAF_HTTP_TLS_CERT":       {"DAF_HTTP_TLS_CERT": "a.pem"},
		"DAF_LEASE_SECONDS must":  {"DAF_LEASE_SECONDS": "5"},
		"DAF_HEARTBEAT_SECONDS":   {"DAF_HEARTBEAT_SECONDS": "often"},
		"OIDC_ISSUER, ":           {"OIDC_ISSUER": "https://auth.example.com"},
		"OIDC_CLIENT_ID and":      {"OIDC_CLIENT_ID": "daf", "OIDC_CLIENT_SECRET": "s"},
		"AUTH_LOCAL_LOGIN":        {"AUTH_LOCAL_LOGIN": "no"},
		"DAF_TRUST_PROXY":         {"DAF_TRUST_PROXY": "1"},
		"DAF_PUBLIC_URL":          {"DAF_PUBLIC_URL": "ai.example.com"},
		"DAF_DATABASE_URL_FILE: ": {"DAF_DATABASE_URL_FILE": "/does/not/exist"},
	} {
		if _, err := load(change); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
