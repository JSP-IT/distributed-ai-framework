// Package pki has the controller's own certificate authority for mutual TLS, and the encryption of secrets at rest.
package pki

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"time"
)

// Box encrypts secrets with the controller's secret key (AES-256-GCM).
type Box struct{ aead cipher.AEAD }

// NewBox needs a key of 32 bytes.
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("the secret key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(b)
	return &Box{aead}, err
}

// Seal encrypts. The name is part of the check, so that one secret cannot be put in the place of another.
func (b *Box) Seal(name string, plain []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return b.aead.Seal(nonce, nonce, plain, []byte(name))
}

// Open decrypts.
func (b *Box) Open(name string, sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("the stored secret is broken")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(name))
	if err != nil {
		return nil, errors.New("the stored secrets cannot be opened with this DAF_SECRET_KEY")
	}
	return plain, nil
}

// CA signs the certificates of the controller and of the approved nodes.
type CA struct {
	Cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// NewCA makes an authority that is valid for ten years.
func NewCA(now time.Time) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "Distributed AI Framework CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return &CA{cert, key}, err
}

// Marshal gives the certificate and the key as PEM, to be stored encrypted.
func (c *CA) Marshal() ([]byte, error) {
	k, err := x509.MarshalPKCS8PrivateKey(c.key)
	if err != nil {
		return nil, err
	}
	return append(c.PEM(), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k})...), nil
}

// ParseCA reads what Marshal wrote.
func ParseCA(raw []byte) (*CA, error) {
	b, rest := pem.Decode(raw)
	k, _ := pem.Decode(rest)
	if b == nil || k == nil {
		return nil, errors.New("the stored authority is broken")
	}
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(k.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("the stored authority has an unknown key type")
	}
	return &CA{cert, ec}, nil
}

// PEM is the public certificate.
func (c *CA) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Cert.Raw})
}

// Fingerprint is part of every enrollment token: with it the agent recognises the controller on the first contact.
func (c *CA) Fingerprint() string { return Fingerprint(c.Cert.Raw) }

// Fingerprint is the SHA-256 of a certificate or a key.
func Fingerprint(der []byte) string { h := sha256.Sum256(der); return hex.EncodeToString(h[:]) }

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err)
	}
	return n.Add(n, big.NewInt(1))
}

// ServerCert makes a new key and a certificate for the controller's own names.
func (c *CA) ServerCert(names []string, now time.Time, valid time.Duration) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	t := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "controller"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(valid),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			t.IPAddresses = append(t.IPAddresses, ip)
		} else {
			t.DNSNames = append(t.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, c.Cert, key.Public(), c.key)
	if err != nil {
		return nil, nil, err
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), c.PEM()...)
	return certPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), nil
}

// ParseCSR reads a certificate request, checks that the sender has the key, and gives the key's fingerprint. Everything
// else in the request is ignored: the names in a certificate come from the controller only.
func ParseCSR(csrPEM string) (*x509.CertificateRequest, string, error) {
	b, _ := pem.Decode([]byte(csrPEM))
	if b == nil || b.Type != "CERTIFICATE REQUEST" {
		return nil, "", errors.New("the certificate request is not valid")
	}
	csr, err := x509.ParseCertificateRequest(b.Bytes)
	if err != nil {
		return nil, "", errors.New("the certificate request is not valid")
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, "", errors.New("the certificate request has a wrong signature")
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, "", errors.New("the key must be ECDSA P-256")
	}
	return csr, Fingerprint(csr.RawSubjectPublicKeyInfo), nil
}

// NodeCert is a signed certificate of a node.
type NodeCert struct {
	PEM         string
	Serial      string
	Fingerprint string
	NotBefore   time.Time
	NotAfter    time.Time
}

const nodeURIHost = "node"

// SignNode gives a node its certificate. The node's id is in the certificate, so a node can never speak for another.
func (c *CA) SignNode(csr *x509.CertificateRequest, nodeID string, now time.Time, valid time.Duration) (NodeCert, error) {
	t := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: nodeID},
		URIs:      []*url.URL{{Scheme: "daf", Host: nodeURIHost, Path: "/" + nodeID}},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(valid),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, t, c.Cert, csr.PublicKey, c.key)
	if err != nil {
		return NodeCert{}, err
	}
	return NodeCert{
		PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), Serial: SerialText(t.SerialNumber),
		Fingerprint: Fingerprint(der), NotBefore: t.NotBefore, NotAfter: t.NotAfter,
	}, nil
}

// SerialText is how serial numbers are stored.
func SerialText(n *big.Int) string { return n.Text(16) }

// NodeID reads the node's id from a certificate that has been verified already.
func NodeID(cert *x509.Certificate) (string, error) {
	for _, u := range cert.URIs {
		if u.Scheme == "daf" && u.Host == nodeURIHost && len(u.Path) > 1 {
			return u.Path[1:], nil
		}
	}
	return "", fmt.Errorf("the certificate is not a node's certificate")
}
