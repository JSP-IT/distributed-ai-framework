package pki

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"testing"
	"time"
)

func request(t *testing.T, key crypto.Signer) string {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "controller"}, DNSNames: []string{"localhost"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func TestNodeCertificates(t *testing.T) {
	now := time.Now()
	ca, err := NewCA(now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ca.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if ca, err = ParseCA(raw); err != nil { // the way it comes from the database
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _, err := ParseCSR(request(t, key))
	if err != nil {
		t.Fatal(err)
	}
	const id = "0190f0b0-0000-7000-8000-000000000001"
	signed, err := ca.SignNode(csr, id, now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode([]byte(signed.PEM))
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := NodeID(cert); got != id || err != nil {
		t.Error(got, err)
	}
	if cert.IsCA || len(cert.DNSNames) != 0 || cert.Subject.CommonName != id || SerialText(cert.SerialNumber) != signed.Serial {
		t.Errorf("the request must not choose any names: %+v", cert.Subject)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	for usage, ok := range map[x509.ExtKeyUsage]bool{x509.ExtKeyUsageClientAuth: true, x509.ExtKeyUsageServerAuth: false} {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{usage}}); (err == nil) != ok {
			t.Errorf("usage %v: %v", usage, err)
		}
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now.Add(31 * 24 * time.Hour), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Error("it must expire")
	}
	// The certificate of the controller is not one of a node.
	server, _, err := ca.ServerCert([]string{"localhost", "127.0.0.1"}, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = pem.Decode(server)
	if cert, _ = x509.ParseCertificate(b.Bytes); cert.VerifyHostname("127.0.0.1") != nil || cert.VerifyHostname("localhost") != nil || cert.VerifyHostname("example.com") == nil {
		t.Error("wrong names in the certificate of the controller")
	}
	if _, err := NodeID(cert); err == nil {
		t.Error("the certificate of the controller must not be a node")
	}
}

func TestCertificateRequests(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	good := request(t, key)
	b, _ := pem.Decode([]byte(good))
	b.Bytes[len(b.Bytes)-1] ^= 1
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	weak, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	for name, text := range map[string]string{"empty": "", "text": "hello", "broken signature": string(pem.EncodeToMemory(b)), "another kind of key": request(t, ed), "a weaker curve": request(t, weak)} {
		if _, _, err := ParseCSR(text); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestBox(t *testing.T) {
	a, _ := NewBox(bytes.Repeat([]byte{1}, 32))
	b, _ := NewBox(bytes.Repeat([]byte{2}, 32))
	sealed := a.Seal("ca", []byte("secret"))
	if got, err := a.Open("ca", sealed); err != nil || string(got) != "secret" || bytes.Contains(sealed, []byte("secret")) {
		t.Fatal(got, err)
	}
	if _, err := a.Open("signing", sealed); err == nil {
		t.Error("a secret must not work in the place of another")
	}
	if _, err := b.Open("ca", sealed); err == nil {
		t.Error("another key")
	}
	if _, err := a.Open("ca", sealed[:5]); err == nil {
		t.Error("cut")
	}
	if _, err := NewBox([]byte("short")); err == nil {
		t.Error("short key")
	}
}
