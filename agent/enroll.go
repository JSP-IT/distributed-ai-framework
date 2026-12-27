package agent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/JSP-IT/distributed-ai-framework/agent/internal/config"
	"github.com/JSP-IT/distributed-ai-framework/agent/internal/local"
	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

const tokenPrefix = "dafe1."

func serverName(c *config.Config) string {
	if c.ServerName != "" {
		return c.ServerName
	}
	host, _, err := net.SplitHostPort(c.Controller)
	if err != nil {
		return c.Controller
	}
	return host
}

// firstContact trusts a controller whose authority has the fingerprint in the token, and gives that authority.
// Another controller is a reason to stop at once, not to try again: wrong is called.
func firstContact(fingerprint, name string, found *string, wrong func(error)) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: name,
		InsecureSkipVerify: true, // replaced by the check below, which is stricter than the normal one
		VerifyConnection: func(s tls.ConnectionState) error {
			for _, c := range s.PeerCertificates {
				h := sha256.Sum256(c.Raw)
				if hex.EncodeToString(h[:]) != fingerprint || !c.IsCA {
					continue
				}
				pool := x509.NewCertPool()
				pool.AddCert(c)
				if _, err := s.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: pool, DNSName: name}); err != nil {
					return err
				}
				*found = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
				return nil
			}
			err := errors.New("this is not the controller that made the enrollment token")
			wrong(err)
			return err
		},
	}
}

func dial(c *config.Config, t *tls.Config, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	return grpc.NewClient("dns:///"+c.Controller, append(opts, grpc.WithTransportCredentials(credentials.NewTLS(t)), grpc.WithNoProxy(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessage), grpc.MaxCallSendMsgSize(maxMessage)))...)
}

// waitForToken reads the enrollment token from a file that can appear later, because the token is made when the controller
// is already running. The token itself never goes to the log.
func (a *Agent) waitForToken(ctx context.Context, file string) (string, error) {
	for n := 0; ; n++ {
		raw, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("the enrollment token: %w", err)
		}
		if token := strings.TrimSpace(string(raw)); token != "" { // an empty file is still being written
			return token, nil
		}
		if n%60 == 0 {
			a.log.Info("waiting for the file that has the enrollment token", "node", a.cfg.Name, "file", file)
		}
		a.writeStatus("waiting for the enrollment token", id0)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// enroll asks for membership with a one-time token. The answer comes later, from an administrator.
func (a *Agent) enroll(ctx context.Context, token string) (*local.Enrollment, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0]+"." != tokenPrefix || len(parts[1]) != 64 {
		return nil, errors.New("this is not an enrollment token")
	}
	key, csr, fingerprint, err := local.NewKey()
	if err != nil {
		return nil, err
	}
	e := &local.Enrollment{KeyPEM: key, Fingerprint: fingerprint}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	conn, err := dial(a.cfg, firstContact(parts[1], serverName(a.cfg), &e.CAPEM, stop))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := nodev1.NewEnrollmentServiceClient(conn).Enroll(ctx, &nodev1.EnrollRequest{
		Token: token, NodeName: a.cfg.Name, CsrPem: csr, Capabilities: a.capabilities(), ConsentBy: a.cfg.Consent.By,
	}, grpc.WaitForReady(true))
	if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(cause, ctx.Err()) {
		return nil, cause
	}
	if err != nil {
		return nil, fmt.Errorf("enrollment: %s", status.Convert(err).Message())
	}
	e.ID, e.PollSecret = res.GetEnrollmentId(), res.GetPollSecret()
	return e, a.dir.SaveEnrollment(e)
}

// waitForApproval asks until the administrator has decided.
func (a *Agent) waitForApproval(ctx context.Context, e *local.Enrollment) (*local.Identity, error) {
	pool, err := local.Pool(e.CAPEM)
	if err != nil {
		return nil, err
	}
	conn, err := dial(a.cfg, &tls.Config{MinVersion: tls.VersionTLS13, ServerName: serverName(a.cfg), RootCAs: pool})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	client := nodev1.NewEnrollmentServiceClient(conn)
	a.log.Info("waiting for an administrator to approve this node", "node", a.cfg.Name, "keyFingerprint", e.Fingerprint)
	for {
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		res, err := client.GetEnrollment(call, &nodev1.GetEnrollmentRequest{EnrollmentId: e.ID, PollSecret: e.PollSecret})
		cancel()
		switch {
		case status.Code(err) == codes.NotFound:
			_ = a.dir.SaveEnrollment(nil)
			return nil, errors.New("the controller does not know this request any more; ask for a new token")
		case err != nil:
			a.log.Debug("the controller does not answer", "error", err)
		case res.GetStatus() == nodev1.EnrollmentStatus_ENROLLMENT_STATUS_REJECTED:
			_ = a.dir.SaveEnrollment(nil)
			return nil, errors.New("the administrator has rejected this node")
		case res.GetStatus() == nodev1.EnrollmentStatus_ENROLLMENT_STATUS_APPROVED:
			id := &local.Identity{NodeID: res.GetNodeId(), KeyPEM: e.KeyPEM, CertificatePEM: res.GetCertificatePem(), CAPEM: e.CAPEM, WorkloadPublicKey: res.GetWorkloadPublicKey()}
			if _, err := id.Certificate(); err != nil {
				return nil, fmt.Errorf("the certificate from the controller does not fit: %w", err)
			}
			if err := a.dir.SaveIdentity(id); err != nil {
				return nil, err
			}
			a.log.Info("this node has been approved", "nodeId", id.NodeID)
			return id, a.dir.SaveEnrollment(nil)
		}
		a.writeStatus("waiting for approval", id0)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

var id0 = &local.Identity{}
