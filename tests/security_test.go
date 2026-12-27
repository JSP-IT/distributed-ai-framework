package tests

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/JSP-IT/distributed-ai-framework/api"
	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

// --- A node that a test plays by hand, to send what a real agent never would -----------------------------------------

type fakeNode struct {
	c    *cluster
	id   string
	ca   *x509.CertPool
	cert *tls.Certificate
}

func newKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "administrator"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func certificate(t *testing.T, key *ecdsa.PrivateKey, text string) *tls.Certificate {
	t.Helper()
	b, _ := pem.Decode([]byte(text))
	if b == nil {
		t.Fatalf("no certificate in %q", text)
	}
	return &tls.Certificate{Certificate: [][]byte{b.Bytes}, PrivateKey: key}
}

func (c *cluster) dial(ca *x509.CertPool, cert *tls.Certificate) *grpc.ClientConn {
	c.t.Helper()
	cfg := &tls.Config{ServerName: "localhost", RootCAs: ca, InsecureSkipVerify: ca == nil} // only the first contact of a test
	if cert != nil {
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }
	}
	conn, err := grpc.NewClient(c.grpc, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (c *cluster) fake(name string) *fakeNode {
	c.t.Helper()
	key, csr := newKey(c.t)
	client := nodev1.NewEnrollmentServiceClient(c.dial(nil, nil))
	res, err := client.Enroll(c.t.Context(), &nodev1.EnrollRequest{Token: c.token(name), NodeName: name, CsrPem: csr, ConsentBy: "test", Capabilities: fakeCapabilities()})
	if err != nil {
		c.t.Fatal(err)
	}
	c.approve(name)
	got, err := client.GetEnrollment(c.t.Context(), &nodev1.GetEnrollmentRequest{EnrollmentId: res.EnrollmentId, PollSecret: res.PollSecret})
	if err != nil {
		c.t.Fatal(err)
	}
	f := &fakeNode{c: c, id: got.NodeId, ca: x509.NewCertPool(), cert: certificate(c.t, key, got.CertificatePem)}
	f.ca.AppendCertsFromPEM([]byte(got.CaPem))
	return f
}

func fakeCapabilities() *nodev1.Capabilities {
	return &nodev1.Capabilities{Mode: "standard", Os: &nodev1.OperatingSystem{Family: "linux"}, Cpu: &nodev1.Cpu{Arch: "amd64", LogicalCores: 4}, MemoryTotalMb: 8000,
		Handlers: []*nodev1.Handler{{Name: "text.summarize", Version: "1", Category: "language"}},
		Runtimes: []*nodev1.Runtime{{Id: "mock", Type: "mock", Healthy: true, MaxClassification: "internal", Models: []*nodev1.Model{{Name: "mock", Capabilities: []string{"generate"}}}}}}
}

func (f *fakeNode) service() nodev1.NodeServiceClient {
	return nodev1.NewNodeServiceClient(f.c.dial(f.ca, f.cert))
}

func (f *fakeNode) hello() *nodev1.Hello {
	return &nodev1.Hello{Capabilities: fakeCapabilities(), Limits: &nodev1.EffectiveLimits{MaxCpuPercent: 100, MaxMemoryMb: 4000, MaxConcurrentTasks: 4, MaxClassification: "internal"},
		Status: &nodev1.NodeStatus{Accepting: true, Health: "healthy", MemoryAvailableMb: 4000}}
}

type stream = grpc.BidiStreamingClient[nodev1.NodeMessage, nodev1.ControllerMessage]

func (f *fakeNode) connect() stream {
	f.c.t.Helper()
	s, err := f.service().Session(f.c.t.Context())
	if err == nil {
		err = s.Send(&nodev1.NodeMessage{Message: &nodev1.NodeMessage_Hello{Hello: f.hello()}})
	}
	if err != nil {
		f.c.t.Fatal(err)
	}
	return s
}

func assignment(t *testing.T, s stream) *nodev1.Assignment {
	t.Helper()
	for {
		m, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if a := m.GetAssignment(); a != nil {
			return a
		}
	}
}

func code(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if status.Code(err) != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

// refused opens a session and expects the controller to end it.
func (f *fakeNode) refused(what string) {
	f.c.t.Helper()
	s, err := f.service().Session(f.c.t.Context())
	if err == nil {
		_, err = s.Recv()
	}
	if err == nil {
		f.c.t.Errorf("%s: the controller must refuse it", what)
	}
}

// --- Nodes --------------------------------------------------------------------------------------------------------------

func TestOnlyApprovedNodesGetIn(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f := c.fake("alpha")

	// Without a certificate only the two enrollment methods answer.
	open := nodev1.NewNodeServiceClient(c.dial(f.ca, nil))
	_, err := open.SubmitResult(t.Context(), &nodev1.SubmitResultRequest{})
	code(t, err, codes.Unauthenticated)
	_, err = open.RenewCertificate(t.Context(), &nodev1.RenewCertificateRequest{})
	code(t, err, codes.Unauthenticated)
	s, err := open.Session(t.Context())
	if err == nil {
		_, err = s.Recv()
	}
	code(t, err, codes.Unauthenticated)

	// A certificate with the right name from another authority, and one that the node signed itself.
	key, _ := newKey(t)
	forged := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: f.id}, URIs: []*url.URL{{Scheme: "daf", Host: "node", Path: "/" + f.id}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, forged, forged, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	(&fakeNode{c: c, ca: f.ca, cert: &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}}).refused("a certificate of a stranger")
	leaf, err := x509.ParseCertificate(f.cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != f.id || leaf.IsCA {
		t.Fatalf("the names come from the controller only: %v", leaf.Subject)
	}
	der, err = x509.CreateCertificate(rand.Reader, forged, leaf, key.Public(), f.cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	(&fakeNode{c: c, ca: f.ca, cert: &tls.Certificate{Certificate: [][]byte{der, f.cert.Certificate[0]}, PrivateKey: key}}).refused("a certificate signed by a node")

	// The approved one works.
	if m, err := f.connect().Recv(); err != nil || m.GetWelcome().GetNodeId() != f.id {
		t.Fatalf("%v %v", m, err)
	}
}

func TestEnrollmentTokensWorkOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	client := nodev1.NewEnrollmentServiceClient(c.dial(nil, nil))
	_, csr := newKey(t)
	token := c.token("one")
	request := func(token, name string) (*nodev1.EnrollResponse, error) {
		return client.Enroll(t.Context(), &nodev1.EnrollRequest{Token: token, NodeName: name, CsrPem: csr, ConsentBy: "test"})
	}
	if _, err := client.Enroll(t.Context(), &nodev1.EnrollRequest{Token: token, NodeName: "alpha", CsrPem: csr}); err == nil {
		t.Error("nobody has accepted on the device")
	}
	first, err := request(token, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = request(token, "beta"); err == nil {
		t.Error("the token has been used")
	}
	if _, err = request(token[:len(token)-3]+"xyz", "beta"); err == nil {
		t.Error("the token is wrong")
	}
	if _, err = client.GetEnrollment(t.Context(), &nodev1.GetEnrollmentRequest{EnrollmentId: first.EnrollmentId, PollSecret: "guess"}); status.Code(err) != codes.NotFound {
		t.Errorf("only the one who asked can read the answer: %v", err)
	}
	got, err := client.GetEnrollment(t.Context(), &nodev1.GetEnrollmentRequest{EnrollmentId: first.EnrollmentId, PollSecret: first.PollSecret})
	if err != nil || got.Status != nodev1.EnrollmentStatus_ENROLLMENT_STATUS_PENDING || got.CertificatePem != "" {
		t.Fatalf("no certificate before the approval: %v %v", got, err)
	}
	c.admin.do("POST", "/api/v1/enrollment/requests/"+first.EnrollmentId+"/reject", nil, 204, nil)
	c.admin.do("POST", "/api/v1/enrollment/requests/"+first.EnrollmentId+"/approve", nil, 409, nil)
	if got, err = client.GetEnrollment(t.Context(), &nodev1.GetEnrollmentRequest{EnrollmentId: first.EnrollmentId, PollSecret: first.PollSecret}); err != nil || got.Status != nodev1.EnrollmentStatus_ENROLLMENT_STATUS_REJECTED {
		t.Fatalf("%v %v", got, err)
	}

	// Revoked and expired tokens.
	var made struct{ ID, Token string }
	c.admin.do("POST", "/api/v1/enrollment/tokens", m{"label": "two"}, 201, &made)
	c.admin.do("DELETE", "/api/v1/enrollment/tokens/"+made.ID, nil, 204, nil)
	if _, err = request(made.Token, "beta"); err == nil {
		t.Error("the token has been revoked")
	}
	c.admin.do("POST", "/api/v1/enrollment/tokens", m{"label": "three"}, 201, &made)
	if _, err := c.db().Exec(t.Context(), `update enrollment_tokens set expires_at = now() - interval '1 second' where id = $1`, made.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = request(made.Token, "beta"); err == nil {
		t.Error("the token has expired")
	}

	// The agent does not talk to a controller that is not the one in the token.
	n := c.prepare("gamma", "", "")
	parts := strings.Split(c.token("four"), ".")
	n.start(parts[0] + "." + strings.Repeat("0", 64) + "." + parts[2])
	wait(t, 5*time.Second, "the agent to give up", func() bool {
		return strings.Contains(n.log.String(), "not the controller that made the enrollment token")
	})
}

func TestCertificatesAreRenewedAndRevoked(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f := c.fake("alpha")
	old := *f
	s := f.connect()
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	key, csr := newKey(t)
	res, err := f.service().RenewCertificate(t.Context(), &nodev1.RenewCertificateRequest{CsrPem: csr})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.service().SubmitResult(t.Context(), &nodev1.SubmitResultRequest{LeaseId: "x"}); err != nil {
		t.Fatalf("the old certificate works until the new one is used: %v", err)
	}
	f.cert = certificate(t, key, res.CertificatePem)
	s = f.connect()
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	old.refused("a certificate that has been replaced")

	c.admin.do("POST", "/api/v1/nodes/"+f.id+"/revoke", m{"reason": "sold"}, 204, nil)
	for err == nil {
		_, err = s.Recv() // the open session ends at once
	}
	f.refused("a revoked node")
	var n struct{ Status string }
	c.admin.get("/api/v1/nodes/"+f.id, &n)
	if n.Status != "revoked" {
		t.Fatalf("%+v", n)
	}
	c.fake("alpha") // the name is free again, and the new node is another one
}

func TestTheAgentWaitsForItsTokenFile(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.prepare("alpha", "", fmt.Sprintf(mockProvider, 0))
	file := filepath.Join(t.TempDir(), "later", "token")
	n.env = []string{"DAF_ENROLL_TOKEN_FILE=" + file}
	n.start("")
	waiting := func() int { return strings.Count(n.log.String(), "waiting for the file that has the enrollment token") }
	wait(t, 10*time.Second, "the agent to tell what it waits for", func() bool { return waiting() == 1 && strings.Contains(n.log.String(), file) })
	if err := os.Mkdir(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil { // still being written
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	token := c.token("alpha")
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.approve("alpha")
	n.online()
	if waiting() != 1 {
		t.Error("one line is enough")
	}
	// The members do not need the file any more.
	n.quit()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	log := n.log.String()
	n.start("")
	n.online()
	secret := token[strings.LastIndex(token, ".")+1:]
	if log += n.log.String(); strings.Contains(log, secret) || strings.Contains(c.logs.String(), secret) {
		t.Error("a log shows the token")
	}
	if waiting() != 0 {
		t.Error("a member waits for a token")
	}

	// A file that cannot be read is a mistake, and waiting would hide it.
	other := c.prepare("beta", "", "")
	other.env = []string{"DAF_ENROLL_TOKEN_FILE=" + filepath.Dir(file)}
	other.start("")
	if err := other.cmd.Wait(); err == nil || !strings.Contains(other.log.String(), "the enrollment token: ") {
		t.Errorf("%v: %s", err, other.log)
	}
}

func TestTheAgentRenewsItsCertificateDuringWork(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "", 2500*time.Millisecond)
	n.quit()
	n.env = []string{"DAF_TEST_RENEW_AFTER=1500ms"}
	n.start("")
	n.online()
	id := c.admin.submit(summarize(3))
	if j := c.admin.finished(id, 20*time.Second); j.Status != "succeeded" || j.Summary.Attempts != 3 {
		t.Fatalf("the tasks go on over a renewal: %+v", j)
	}
	var active, replaced int
	if err := c.db().QueryRow(t.Context(), `select count(*) filter (where status = 'active'), count(*) filter (where status = 'replaced') from node_certificates`).Scan(&active, &replaced); err != nil || active > 1 || replaced < 2 {
		t.Fatalf("%d active, %d replaced, %v", active, replaced, err)
	}
}

func TestResultsAreTakenOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f, other := c.fake("alpha"), c.fake("beta")
	id := c.admin.submit(summarize(1))
	a := assignment(t, f.connect())
	result := &nodev1.SubmitResultRequest{LeaseId: a.LeaseId, Success: true, ResultJson: []byte(`{"summary":"A summary."}`)}
	send := func(n *fakeNode, want nodev1.ResultOutcome) {
		t.Helper()
		if res, err := n.service().SubmitResult(t.Context(), result); err != nil || res.Outcome != want {
			t.Errorf("%v %v, want %v", res, err, want)
		}
	}
	send(other, nodev1.ResultOutcome_RESULT_OUTCOME_STALE) // it is not that node's task
	if j := c.admin.job(id); j.Status == "succeeded" {
		t.Fatal("a node must not finish the task of another")
	}
	send(f, nodev1.ResultOutcome_RESULT_OUTCOME_ACCEPTED)
	send(f, nodev1.ResultOutcome_RESULT_OUTCOME_DUPLICATE)
	if j := c.admin.finished(id, 5*time.Second); j.Status != "succeeded" || j.Summary.Attempts != 1 {
		t.Fatalf("%+v", j)
	}
}

func TestALateResultIsStillUsed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f := c.fake("alpha")
	id := c.admin.submit(summarize(1))
	s := f.connect()
	a := assignment(t, s)
	_ = s.CloseSend() // the network is cut and the lease runs out
	wait(t, 10*time.Second, "the lost lease", func() bool { return c.count(`select count(*) from attempts where status = 'lost'`) == 1 })
	res, err := f.service().SubmitResult(t.Context(), &nodev1.SubmitResultRequest{LeaseId: a.LeaseId, Success: true, ResultJson: []byte(`{"summary":"Late."}`)})
	if err != nil || res.Outcome != nodev1.ResultOutcome_RESULT_OUTCOME_ACCEPTED {
		t.Fatalf("nobody has done the task again, so the result is good: %v %v", res, err)
	}
	if j := c.admin.finished(id, 5*time.Second); j.Status != "succeeded" {
		t.Fatalf("%+v", j)
	}
}

func TestAResultMustFitItsSchema(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f := c.fake("alpha")
	job := summarize(1)
	job["maxAttempts"] = 1
	id := c.admin.submit(job)
	a := assignment(t, f.connect())
	if _, err := f.service().SubmitResult(t.Context(), &nodev1.SubmitResultRequest{LeaseId: a.LeaseId, Success: true, ResultJson: []byte(`{"html":"<script>"}`)}); err != nil {
		t.Fatal(err)
	}
	if j := c.admin.finished(id, 5*time.Second); j.Status != "failed" {
		t.Fatalf("%+v", j)
	}
}

// --- People and programs --------------------------------------------------------------------------------------------------

// Goes through every operation of the contract with every role, as a program and as a person, so that a new operation
// cannot be forgotten.
func TestEveryOperationChecksTheRole(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	var doc struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(api.OpenAPI, &doc); err != nil {
		t.Fatal(err)
	}
	// Who may use an operation that names a role. The auditor is beside the operator, not below it.
	allowed := map[string][]string{
		"public": {"public", "viewer", "auditor", "operator", "admin"}, "viewer": {"viewer", "auditor", "operator", "admin"},
		"auditor": {"auditor", "admin"}, "operator": {"operator", "admin"}, "admin": {"admin"},
	}
	own := []string{"POST /api/v1/auth/logout", "PATCH /api/v1/me"} // the only changes that every role may make
	auditorReads := []string{}
	type caller struct {
		role   string
		person bool
		*client
	}
	callers := []caller{{"public", false, &client{c: c}}}
	for _, role := range []string{"viewer", "auditor", "operator", "admin"} {
		person := c.admin
		if role != "admin" {
			person = c.user(role)
		}
		callers = append(callers, caller{role, false, c.apiToken("t-"+role, role, "internal")}, caller{role, true, person})
	}
	fill := strings.NewReplacer("{id}", "00000000-0000-7000-8000-000000000000", "{name}", "none", "{version}", "1.0.0")
	n := 0
	for path, ops := range doc.Paths {
		for method, raw := range ops {
			var op struct {
				Role string `json:"x-role"`
			}
			if method = strings.ToUpper(method); !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, method) {
				continue
			}
			if err := json.Unmarshal(raw, &op); err != nil {
				t.Fatal(err)
			}
			if op.Role == "" {
				op.Role = "public"
			}
			name := method + " " + path
			if method != "GET" && (op.Role == "viewer" || op.Role == "auditor") && !slices.Contains(own, name) {
				t.Errorf("%s changes something, and its role is %s", name, op.Role)
			}
			if op.Role == "auditor" {
				auditorReads = append(auditorReads, path)
			}
			for _, k := range callers {
				var body any
				if method != "GET" && method != "DELETE" {
					body = m{}
				}
				caller := k.client
				if k.person && name == own[0] {
					caller = c.login(k.role+"@example.com", password) // signing out ends this session only
				}
				var got int
				if path == "/api/v1/events" {
					got = caller.opens(path)
				} else {
					got, _, _ = caller.raw(method, fill.Replace(path), body, nil)
				}
				switch {
				case name == own[1] && k.role != "public" && !k.person:
					if got != 403 {
						t.Errorf("a token has no profile to change: %d", got)
					}
				case slices.Contains(allowed[op.Role], k.role):
					if got == 403 || (got == 401 && path != "/api/v1/auth/login") {
						t.Errorf("%s as %s: %d, must be allowed", name, k.role, got)
					}
				case k.role == "public" && got != 401, k.role != "public" && got != 403:
					t.Errorf("%s as %s: %d, must be refused", name, k.role, got)
				}
				n++
			}
		}
	}
	if slices.Sort(auditorReads); !slices.Equal(auditorReads, []string{"/api/v1/audit", "/api/v1/tokens", "/api/v1/users"}) {
		t.Errorf("an auditor reads also %v", auditorReads)
	}
	if n < 400 {
		t.Fatalf("only %d combinations", n)
	}
}

// opens gives the status of an answer that does not end.
func (k *client) opens(path string) int {
	k.c.t.Helper()
	ctx, cancel := context.WithTimeout(k.c.t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", k.c.url+path, nil)
	if k.cookie != nil {
		req.AddCookie(k.cookie)
	}
	if k.token != "" {
		req.Header.Set("Authorization", "Bearer "+k.token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		k.c.t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestAnAuditorReadsTheAdministration(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	job := summarize(1)
	job["name"], job["classification"] = "salaries", "confidential"
	hidden := c.admin.submit(job)
	open := c.admin.submit(summarize(1))
	for _, k := range []*client{c.user("auditor"), c.apiToken("auditing", "auditor", "internal")} {
		var me struct{ Role, MaxClassification string }
		if k.get("/api/v1/me", &me); me.Role != "auditor" || me.MaxClassification != "internal" {
			t.Errorf("%+v", me)
		}
		k.get("/api/v1/jobs/"+open, nil)
		k.do("GET", "/api/v1/jobs/"+hidden, nil, 404, nil)
		for path, want := range map[string]string{"/api/v1/users": adminEmail, "/api/v1/tokens": `"auditing"`, "/api/v1/audit": "user.create"} {
			code, _, raw := k.raw("GET", path, nil, nil)
			if code != 200 || !strings.Contains(string(raw), want) {
				t.Errorf("%s: %d without %s", path, code, want)
			}
			for _, secret := range []string{"argon2id", "hash", "salaries", "confidential", password} {
				if strings.Contains(strings.ToLower(string(raw)), secret) {
					t.Errorf("%s shows %q", path, secret)
				}
			}
		}
		var log struct {
			Items []struct {
				Target string
				Detail m
			}
		}
		k.get("/api/v1/audit?action=job.submit", &log)
		seen := map[string]m{}
		for _, e := range log.Items {
			seen[e.Target] = e.Detail
		}
		if len(seen[hidden]) != 1 || seen[hidden]["withheld"] != true || seen[open]["name"] != "summaries" {
			t.Errorf("the line of the hidden job stays without its details: %v", seen)
		}
	}
	if _, _, raw := c.admin.raw("GET", "/api/v1/audit?action=job.submit", nil, nil); !strings.Contains(string(raw), "salaries") {
		t.Error("an administrator sees the details")
	}
}

// A database of version 0.1.0 keeps its people and tokens, and takes the new role.
func TestTheFirstVersionsDatabaseIsUpdated(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	token := c.apiToken("old", "operator", "internal")
	c.stop()
	if _, err := c.db().Exec(t.Context(), `delete from schema_migrations where name = '0002_auditor';
		alter table users drop constraint users_role_check, add constraint users_role_check check (role in ('admin', 'operator', 'viewer'));
		alter table api_tokens drop constraint api_tokens_role_check, add constraint api_tokens_role_check check (role in ('admin', 'operator', 'viewer'))`); err != nil {
		t.Fatal(err)
	}
	c.start()
	c.admin.get("/api/v1/me", nil)
	token.get("/api/v1/me", nil)
	c.user("auditor").get("/api/v1/audit", nil)
	if c.count(`select count(*) from users where role = 'admin'`) != 1 {
		t.Error("the administrator is still one")
	}
}

func TestSessionsAndPasswords(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	job := summarize(1)
	// A form on another site cannot send the extra header.
	if got, _, _ := c.admin.raw("POST", "/api/v1/jobs", job, map[string]string{"X-Requested-With": ""}); got != 403 {
		t.Errorf("a change without the header: %d", got)
	}
	viewer := c.user("viewer")
	viewer.do("PATCH", "/api/v1/me", m{"language": "fi"}, 204, nil)
	var users struct{ Items []struct{ ID, Email string } }
	c.admin.get("/api/v1/users", &users)
	for _, u := range users.Items {
		if u.Email == adminEmail {
			c.admin.do("PATCH", "/api/v1/users/"+u.ID, m{"role": "viewer"}, 409, nil) // the last administrator
		} else {
			c.admin.do("PATCH", "/api/v1/users/"+u.ID, m{"disabled": true}, 204, nil)
		}
	}
	viewer.do("GET", "/api/v1/me", nil, 401, nil) // the open session ended too
	c.admin.do("POST", "/api/v1/users", m{"email": "x@example.com", "displayName": "x", "role": "viewer", "password": "short"}, 422, nil)

	out := c.login(adminEmail, password)
	out.do("POST", "/api/v1/auth/logout", nil, 204, nil)
	out.do("GET", "/api/v1/me", nil, 401, nil)

	token := c.apiToken("ci", "operator", "internal")
	var tokens struct{ Items []struct{ ID string } }
	c.admin.get("/api/v1/tokens", &tokens)
	c.admin.do("DELETE", "/api/v1/tokens/"+tokens.Items[0].ID, nil, 204, nil)
	token.do("GET", "/api/v1/me", nil, 401, nil)
	c.admin.do("POST", "/api/v1/tokens", m{"name": "CI", "role": "viewer"}, 409, nil) // the jobs of the old one keep their owner

	// Guessing is stopped, also with the right password at the end.
	nobody := &client{c: c}
	for range 5 {
		nobody.do("POST", "/api/v1/auth/login", m{"email": adminEmail, "password": "wrong"}, 401, nil)
	}
	nobody.do("POST", "/api/v1/auth/login", m{"email": adminEmail, "password": password}, 429, nil)
	c.admin.get("/api/v1/me", nil) // the ones who are in stay in
}

func TestGuessingBehindAProxyStopsOnlyTheGuesser(t *testing.T) {
	t.Parallel()
	c := newCluster(t, map[string]string{"DAF_TRUST_PROXY": "true"})
	try := func(from, email, pw string) int {
		got, _, _ := (&client{c: c}).raw("POST", "/api/v1/auth/login", m{"email": email, "password": pw}, map[string]string{"X-Forwarded-For": from})
		return got
	}
	for i := range 20 {
		// The guesser makes up another address every time; the proxy adds the real one.
		if got := try(fmt.Sprintf("10.0.0.%d, 203.0.113.9", i), fmt.Sprintf("nobody%d@example.com", i), "wrong"); got != 401 {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	if got := try("203.0.113.9", adminEmail, password); got != 429 {
		t.Errorf("the guesser: %d", got)
	}
	if got := try("203.0.113.10", adminEmail, password); got != 200 {
		t.Errorf("somebody else behind the same proxy: %d", got)
	}
	if n := c.count(`select count(*) from audit_log where action = 'login.failed' and address = '203.0.113.9'`); n != 20 {
		t.Errorf("%d lines of the audit log have the guesser's address", n)
	}
	if n := c.count(`select count(*) from audit_log where action = 'login' and address = '203.0.113.10'`); n != 1 {
		t.Errorf("%d lines of the audit log have the other address", n)
	}
}

func TestClassifiedDataIsHidden(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	f := c.fake("alpha")
	job := summarize(1)
	job["name"], job["classification"] = "salaries", "confidential"
	id := c.admin.submit(job)
	viewer, program := c.user("viewer"), c.apiToken("p", "operator", "internal")
	for _, k := range []*client{viewer, program} {
		for _, path := range []string{"", "/tasks", "/results"} {
			k.do("GET", "/api/v1/jobs/"+id+path, nil, 404, nil)
		}
		for _, path := range []string{"/api/v1/jobs", "/api/v1/queue", "/api/v1/attempts", "/api/v1/notifications"} {
			if _, _, raw := k.raw("GET", path, nil, nil); strings.Contains(string(raw), id) || strings.Contains(string(raw), "salaries") {
				t.Errorf("%s shows it", path)
			}
		}
	}
	program.do("POST", "/api/v1/jobs/"+id+"/cancel", nil, 404, nil)
	job["name"] = "mine"
	program.do("POST", "/api/v1/jobs", job, 403, nil) // nor may it make what it could not read
	c.user("operator").do("GET", "/api/v1/jobs/"+id, nil, 200, nil)

	// The node may take internal data at most.
	s := f.connect()
	id2 := c.admin.submit(summarize(1))
	if a := assignment(t, s); a.JobId != id2 {
		t.Fatal("confidential data went to a node that must not see it")
	}
}

func TestTheAuditLogCannotBeChanged(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.fake("alpha")
	db := c.db()
	for _, sql := range []string{`delete from audit_log`, `update audit_log set actor = 'nobody'`, `truncate audit_log`} {
		if _, err := db.Exec(t.Context(), sql); err == nil {
			t.Errorf("%s worked", sql)
		}
	}
	var log struct {
		Items []struct{ Actor, Action string }
	}
	c.admin.get("/api/v1/audit?limit=100", &log)
	seen := map[string]bool{}
	for _, e := range log.Items {
		seen[e.Action] = true
	}
	for _, want := range []string{"login", "enrollment.token_create", "enrollment.approve"} {
		if !seen[want] {
			t.Errorf("no %s in %v", want, slices.Sorted(maps.Keys(seen)))
		}
	}
	for table, column := range map[string]string{"audit_log": "detail", "enrollment_tokens": "token_hash", "sessions": "token_hash", "api_tokens": "token_hash", "users": "password_hash"} {
		var found bool
		if err := db.QueryRow(t.Context(), fmt.Sprintf(`select exists(select 1 from %s where %s::text like '%%' || $1 || '%%')`, table, column), password).Scan(&found); err != nil || found {
			t.Errorf("%s.%s: %v %v", table, column, found, err)
		}
	}
}

func TestResponsesHaveTheSecurityHeaders(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	for _, path := range []string{"/", "/api/v1/me", "/api/v1/openapi.json"} {
		res, err := http.Get(c.url + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		csp := res.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %v", path, res.Header)
		}
	}
}

func TestEventsAndMetrics(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.fake("alpha")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url+"/api/v1/events", nil)
	req.AddCookie(c.admin.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(res.Status, res.Header)
	}
	c.admin.submit(summarize(1))
	buf, text := make([]byte, 4096), ""
	for !strings.Contains(text, "jobs") {
		n, err := res.Body.Read(buf)
		if err != nil {
			t.Fatalf("%v after %q", err, text)
		}
		text += string(buf[:n])
	}
	_, _, raw := c.admin.raw("GET", "/metrics", nil, nil)
	for _, want := range []string{"daf_nodes", "daf_tasks_queued", "# TYPE"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("no %s in\n%s", want, raw)
		}
	}
}

func TestOneControllerForADatabase(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	second := &cluster{t: t, env: maps.Clone(c.env), logs: c.logs}
	second.env["DAF_HTTP_ADDR"], second.env["DAF_GRPC_ADDR"] = "127.0.0.1:0", "127.0.0.1:0"
	if err := second.runOnce(); err == nil || !strings.Contains(err.Error(), "another controller") {
		t.Fatalf("two controllers would give the same task twice: %v", err)
	}
	// A database that a newer version has used is left alone.
	c.stop()
	if _, err := c.db().Exec(t.Context(), `insert into schema_migrations (name) values ('9999_future')`); err != nil {
		t.Fatal(err)
	}
	if err := second.runOnce(); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Fatalf("%v", err)
	}
	// Another key cannot open the secrets, and says so.
	if _, err := c.db().Exec(t.Context(), `delete from schema_migrations where name = '9999_future'`); err != nil {
		t.Fatal(err)
	}
	second.env["DAF_SECRET_KEY"] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if err := second.runOnce(); err == nil || !strings.Contains(err.Error(), "DAF_SECRET_KEY") {
		t.Fatalf("%v", err)
	}
}
