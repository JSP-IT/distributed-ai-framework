package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/agent/internal/local"
)

// A computer that was off for too long tells in its log and in its status that the certificate has expired and what to do.
// A valid certificate says nothing of the kind when the controller is only away.
func TestAnExpiredCertificateIsTold(t *testing.T) {
	for name, ends := range map[string]time.Duration{"expired": -time.Hour, "valid": time.Hour} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "agent.yaml")
			text := "controller: 127.0.0.1:1\nname: test\ndataDir: " + filepath.ToSlash(filepath.Join(dir, "data")) + "\nconsent: {accepted: true, by: Owner}\n"
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			a, err := New(path, slog.New(slog.NewTextHandler(&log, nil)))
			if err != nil {
				t.Fatal(err)
			}
			key, _, _, err := local.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			end := time.Now().Add(ends).Truncate(time.Second)
			cert := selfSigned(t, key, end)
			if err := a.dir.SaveIdentity(&local.Identity{NodeID: "n1", KeyPEM: key, CertificatePEM: cert, CAPEM: cert}); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			if err := a.Run(ctx, "", ""); err != nil {
				t.Fatal(err)
			}
			if told := strings.Contains(log.String(), "has expired") && strings.Contains(log.String(), "daf-agent enroll"); told != (ends < 0) {
				t.Fatal(log.String())
			}
			s, err := a.dir.LoadStatus()
			if err != nil || !s.Certificate.Equal(end) {
				t.Fatalf("%+v %v", s, err)
			}
		})
	}
}

func selfSigned(t *testing.T, keyPEM string, end time.Time) string {
	t.Helper()
	block, _ := pem.Decode([]byte(keyPEM))
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	k := key.(*ecdsa.PrivateKey)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: end.Add(-30 * 24 * time.Hour), NotAfter: end, IsCA: true, BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
}
