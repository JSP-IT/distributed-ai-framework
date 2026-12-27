package config

import (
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
	for name, change := range map[string]map[string]string{
		"DAF_DATABASE_URL":        {"DAF_DATABASE_URL": ""},
		"DAF_SECRET_KEY":          {"DAF_SECRET_KEY": "c2hvcnQ="},
		"DAF_HTTP_TLS_CERT":       {"DAF_HTTP_TLS_CERT": "a.pem"},
		"DAF_LEASE_SECONDS must":  {"DAF_LEASE_SECONDS": "5"},
		"DAF_HEARTBEAT_SECONDS":   {"DAF_HEARTBEAT_SECONDS": "often"},
		"DAF_TRUST_PROXY":         {"DAF_TRUST_PROXY": "1"},
		"DAF_PUBLIC_URL":          {"DAF_PUBLIC_URL": "ai.example.com"},
		"DAF_DATABASE_URL_FILE: ": {"DAF_DATABASE_URL_FILE": "/does/not/exist"},
	} {
		if _, err := load(change); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
