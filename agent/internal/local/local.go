// Package local keeps the agent's files: its identity, the owner's switches and the status that the owner can read.
package local

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Dir is the agent's data folder.
type Dir string

// Prepare makes the folder. Only the agent's own user can read it.
func (d Dir) Prepare() error { return os.MkdirAll(string(d), 0o700) }

func (d Dir) path(name string) string { return filepath.Join(string(d), name) }

// Write replaces a file in one step, so that a power cut cannot leave half of it.
func (d Dir) write(name string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(string(d), "."+name+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(mode), keepOwner(string(d), f), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), d.path(name))
}

// Identity is the node's membership. The private key never leaves the device.
type Identity struct {
	NodeID            string `json:"nodeId"`
	KeyPEM            string `json:"key"`
	CertificatePEM    string `json:"certificate"`
	CAPEM             string `json:"ca"`
	WorkloadPublicKey []byte `json:"workloadPublicKey"`
}

// LoadIdentity returns nil when the node is not enrolled.
func (d Dir) LoadIdentity() (*Identity, error) {
	raw, err := os.ReadFile(d.path("identity.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		return nil, fmt.Errorf("identity.json: %w", err)
	}
	return &id, nil
}

// SaveIdentity stores the membership.
func (d Dir) SaveIdentity(id *Identity) error {
	raw, err := json.Marshal(id)
	if err != nil {
		return err
	}
	return d.write("identity.json", raw, 0o600)
}

// Forget removes the membership and an unfinished enrollment.
func (d Dir) Forget() error {
	return errors.Join(ignoreMissing(os.Remove(d.path("identity.json"))), ignoreMissing(os.Remove(d.path("enrollment.json"))))
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Certificate gives the key pair for TLS.
func (id *Identity) Certificate() (*tls.Certificate, error) {
	c, err := tls.X509KeyPair([]byte(id.CertificatePEM), []byte(id.KeyPEM))
	return &c, err
}

// Expires tells when the certificate ends; zero without one.
func (id *Identity) Expires() time.Time {
	c, err := id.Certificate()
	if err != nil {
		return time.Time{}
	}
	return c.Leaf.NotAfter
}

// Pool has the only authority that the agent trusts.
func Pool(caPEM string) (*x509.CertPool, error) {
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("the controller's authority certificate is not valid")
	}
	return p, nil
}

// NewKey makes a key and a certificate request.
func NewKey() (keyPEM, csrPEM, fingerprint string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", "", err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "node"}}, key)
	if err != nil {
		return "", "", "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return "", "", "", err
	}
	h := sha256.Sum256(pub)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k})),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr})), hex.EncodeToString(h[:]), nil
}

// Enrollment is a request that waits for the administrator, so that a restart does not need a new token.
type Enrollment struct {
	ID          string `json:"id"`
	PollSecret  string `json:"pollSecret"`
	KeyPEM      string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	CAPEM       string `json:"ca"`
}

// LoadEnrollment returns nil when nothing is waiting.
func (d Dir) LoadEnrollment() (*Enrollment, error) {
	raw, err := os.ReadFile(d.path("enrollment.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e Enrollment
	return &e, json.Unmarshal(raw, &e)
}

// SaveEnrollment stores the waiting request; nil removes it.
func (d Dir) SaveEnrollment(e *Enrollment) error {
	if e == nil {
		return ignoreMissing(os.Remove(d.path("enrollment.json")))
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return d.write("enrollment.json", raw, 0o600)
}

// Control has the owner's switches. The commands of daf-agent write it and the running agent reads it every second.
type Control struct {
	Paused  bool `json:"paused"`
	Stopped bool `json:"stopped"`
}

// LoadControl reads the switches. A file that cannot be read counts as a stop: the owner may have wanted one.
func (d Dir) LoadControl() Control {
	raw, err := os.ReadFile(d.path("control.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Control{}
	}
	var c Control
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return Control{Stopped: true}
	}
	return c
}

// SaveControl stores the switches.
func (d Dir) SaveControl(c Control) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return d.write("control.json", raw, 0o600)
}

// Status is what the owner sees with daf-agent status.
type Status struct {
	At          time.Time    `json:"at"`
	Version     string       `json:"version"`
	Name        string       `json:"name"`
	Controller  string       `json:"controller"`
	NodeID      string       `json:"nodeId"`
	Connection  string       `json:"connection"` // connected, connecting, waiting for approval
	Accepting   bool         `json:"accepting"`
	Reasons     []string     `json:"reasons"`
	Isolation   string       `json:"isolation"`
	CPUPercent  float64      `json:"cpuPercent"`
	MemoryMB    uint32       `json:"memoryAvailableMb"`
	NetworkMB   float64      `json:"networkMbToday"`
	Limits      any          `json:"limits"`
	Tasks       []TaskStatus `json:"tasks"`
	Certificate time.Time    `json:"certificateExpiresAt"`
}

// TaskStatus is a running task: what it is, never its content.
type TaskStatus struct {
	Workload       string    `json:"workload"`
	Classification string    `json:"classification"`
	JobID          string    `json:"jobId"`
	Since          time.Time `json:"since"`
}

// SaveStatus writes the status file.
func (d Dir) SaveStatus(s *Status) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return d.write("status.json", raw, 0o600)
}

// LoadStatus reads it.
func (d Dir) LoadStatus() (*Status, error) {
	raw, err := os.ReadFile(d.path("status.json"))
	if err != nil {
		return nil, err
	}
	var s Status
	return &s, json.Unmarshal(raw, &s)
}

// Traffic remembers how much of the day's network limit has been used, also over a restart.
type Traffic struct {
	Day   string `json:"day"`
	Bytes int64  `json:"bytes"`
}

// LoadTraffic reads the counter.
func (d Dir) LoadTraffic() Traffic {
	var t Traffic
	if raw, err := os.ReadFile(d.path("traffic.json")); err == nil {
		_ = json.NewDecoder(bytes.NewReader(raw)).Decode(&t)
	}
	return t
}

// SaveTraffic stores the counter.
func (d Dir) SaveTraffic(t Traffic) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return d.write("traffic.json", raw, 0o600)
}
