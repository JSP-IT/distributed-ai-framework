// Package rpc serves the node agents over gRPC with mutual TLS.
package rpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/controller/internal/core"
)

const maxMessage = 16 << 20

type server struct {
	nodev1.UnimplementedEnrollmentServiceServer
	nodev1.UnimplementedNodeServiceServer
	e         *core.Engine
	log       *slog.Logger
	heartbeat time.Duration
}

// New makes the gRPC server. The controller's own certificate is made when needed and renewed long before it expires.
func New(e *core.Engine, names []string, heartbeat time.Duration, log *slog.Logger) (*grpc.Server, error) {
	pool := x509.NewCertPool()
	pool.AddCert(e.CA().Cert)
	certs := &serverCert{e: e, names: names}
	if _, err := certs.get(nil); err != nil {
		return nil, err
	}
	s := &server{e: e, log: log, heartbeat: heartbeat}
	g := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS13, GetCertificate: certs.get, ClientCAs: pool,
			// Enrollment comes without a certificate; everything else is refused without one in authenticate.
			ClientAuth: tls.VerifyClientCertIfGiven,
		})),
		grpc.MaxRecvMsgSize(maxMessage), grpc.MaxSendMsgSize(maxMessage), grpc.MaxConcurrentStreams(256),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 20 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second, PermitWithoutStream: true}),
		grpc.UnaryInterceptor(s.unary), grpc.StreamInterceptor(s.stream),
	)
	nodev1.RegisterEnrollmentServiceServer(g, s)
	nodev1.RegisterNodeServiceServer(g, s)
	return g, nil
}

type serverCert struct {
	e       *core.Engine
	names   []string
	mu      sync.Mutex
	current *tls.Certificate
}

const serverCertValid = 90 * 24 * time.Hour

func (c *serverCert) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.current != nil && now.Before(c.current.Leaf.NotAfter.Add(-serverCertValid/3)) {
		return c.current, nil
	}
	certPEM, keyPEM, err := c.e.CA().ServerCert(c.names, now, serverCertValid)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	c.current = &cert
	return c.current, nil
}

type nodeKey struct{}

type node struct{ id, name string }

// The methods that work without a client certificate. Any new method needs one unless it is added here.
var open = map[string]bool{
	nodev1.EnrollmentService_Enroll_FullMethodName: true, nodev1.EnrollmentService_GetEnrollment_FullMethodName: true,
}

func (s *server) authenticate(ctx context.Context) (context.Context, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "no peer")
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 || len(info.State.PeerCertificates) == 0 {
		return nil, status.Error(codes.Unauthenticated, "a client certificate is needed")
	}
	id, name, err := s.e.Authenticate(ctx, info.State.PeerCertificates[0])
	if err != nil {
		return nil, s.toStatus(err)
	}
	return context.WithValue(ctx, nodeKey{}, node{id, name}), nil
}

func (s *server) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	if !open[info.FullMethod] {
		var err error
		if ctx, err = s.authenticate(ctx); err != nil {
			return nil, err
		}
	}
	res, err := next(ctx, req)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return res, nil
}

type authenticated struct {
	grpc.ServerStream
	ctx context.Context
}

func (a authenticated) Context() context.Context { return a.ctx }

func (s *server) stream(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	ctx, err := s.authenticate(ss.Context())
	if err != nil {
		return err
	}
	if err := next(srv, authenticated{ss, ctx}); err != nil {
		return s.toStatus(err)
	}
	return nil
}

func (s *server) toStatus(err error) error {
	var p *core.Problem
	if errors.As(err, &p) {
		code := codes.InvalidArgument
		switch p.Status {
		case 401:
			code = codes.Unauthenticated
		case 403:
			code = codes.PermissionDenied
		case 404:
			code = codes.NotFound
		}
		return status.Error(code, p.Message)
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	s.log.Error("node request", "error", err)
	return status.Error(codes.Internal, "internal error")
}

func address(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok {
		if host, _, err := net.SplitHostPort(p.Addr.String()); err == nil {
			return host
		}
	}
	return ""
}

func (s *server) Enroll(ctx context.Context, r *nodev1.EnrollRequest) (*nodev1.EnrollResponse, error) {
	id, secret, err := s.e.Enroll(ctx, address(ctx), r)
	return &nodev1.EnrollResponse{EnrollmentId: id, PollSecret: secret}, err
}

func (s *server) GetEnrollment(ctx context.Context, r *nodev1.GetEnrollmentRequest) (*nodev1.GetEnrollmentResponse, error) {
	st, nodeID, cert, err := s.e.EnrollmentDecision(ctx, r.GetEnrollmentId(), r.GetPollSecret())
	if err != nil {
		return nil, err
	}
	out := &nodev1.GetEnrollmentResponse{Status: nodev1.EnrollmentStatus_ENROLLMENT_STATUS_PENDING}
	switch st {
	case "approved":
		out = &nodev1.GetEnrollmentResponse{Status: nodev1.EnrollmentStatus_ENROLLMENT_STATUS_APPROVED, NodeId: nodeID,
			CertificatePem: cert, CaPem: string(s.e.CA().PEM()), WorkloadPublicKey: s.e.WorkloadKey()}
	case "rejected":
		out.Status = nodev1.EnrollmentStatus_ENROLLMENT_STATUS_REJECTED
	}
	return out, nil
}

func (s *server) SubmitResult(ctx context.Context, r *nodev1.SubmitResultRequest) (*nodev1.SubmitResultResponse, error) {
	o, err := s.e.Result(ctx, ctx.Value(nodeKey{}).(node).id, r)
	return &nodev1.SubmitResultResponse{Outcome: o}, err
}

func (s *server) RenewCertificate(ctx context.Context, r *nodev1.RenewCertificateRequest) (*nodev1.RenewCertificateResponse, error) {
	n := ctx.Value(nodeKey{}).(node)
	cert, err := s.e.Renew(ctx, n.id, n.name, r.GetCsrPem())
	return &nodev1.RenewCertificateResponse{CertificatePem: cert, CaPem: string(s.e.CA().PEM())}, err
}

func (s *server) Session(stream grpc.BidiStreamingServer[nodev1.NodeMessage, nodev1.ControllerMessage]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	n := ctx.Value(nodeKey{}).(node)
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if first.GetHello() == nil {
		return status.Error(codes.InvalidArgument, "the first message must be hello")
	}
	session, err := s.e.Connect(ctx, n.id, first.GetHello())
	if err != nil {
		return err
	}
	defer s.e.Disconnect(ctx, session)

	incoming := make(chan *nodev1.NodeMessage)
	failed := make(chan error, 1)
	go func() {
		for {
			m, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case incoming <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	// Messages go out in their own goroutine, so that a slow node does not delay the handling of its own reports.
	go func() {
		for {
			select {
			case m := <-session.Out:
				if err := stream.Send(m); err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	// A connection that is half dead gives no error for a long time; missing heartbeats tell it sooner.
	silence := time.NewTimer(4 * s.heartbeat)
	defer silence.Stop()
	for {
		select {
		case m := <-incoming:
			silence.Reset(4 * s.heartbeat)
			if err := s.handle(ctx, session, n, m); err != nil {
				return err
			}
		case err := <-failed:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-session.Closed:
			return status.Error(codes.Aborted, "the session has ended; connect again")
		case <-silence.C:
			return status.Error(codes.DeadlineExceeded, "no heartbeats")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *server) handle(ctx context.Context, session *core.Session, n node, m *nodev1.NodeMessage) error {
	switch m := m.GetMessage().(type) {
	case *nodev1.NodeMessage_Heartbeat:
		return s.e.Heartbeat(ctx, session, m.Heartbeat)
	case *nodev1.NodeMessage_TaskStarted:
		return s.e.Started(ctx, n.id, m.TaskStarted.GetLeaseId())
	case *nodev1.NodeMessage_TaskRejected:
		return s.e.Refused(ctx, n.id, m.TaskRejected.GetLeaseId(), m.TaskRejected.GetReason(), m.TaskRejected.GetDetail())
	case *nodev1.NodeMessage_TaskReleased:
		return s.e.Released(ctx, n.id, m.TaskReleased.GetLeaseId(), m.TaskReleased.GetReason())
	}
	return status.Error(codes.InvalidArgument, "unexpected message")
}
