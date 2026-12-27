// Package tests starts a whole cluster: a real controller on a real PostgreSQL, and node agents as processes of their
// own, so that a killed agent dies as a real one does.
//
// DAF_TEST_POSTGRES has the address of a server where the tests may make databases, for example
// postgres://postgres:test@127.0.0.1:8529/postgres.
package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/jackc/pgx/v5"

	"github.com/JSP-IT/distributed-ai-framework/agent"
	"github.com/JSP-IT/distributed-ai-framework/api"
	"github.com/JSP-IT/distributed-ai-framework/controller"
)

const agentArg = "__agent"

func TestMain(m *testing.M) {
	openapi3filter.RegisterBodyDecoder("application/jsonl", openapi3filter.PlainBodyDecoder)
	if agent.IsTaskProcess(os.Args) {
		os.Exit(agent.TaskProcess(os.Args, os.Stdin, os.Stdout))
	}
	if len(os.Args) == 3 && os.Args[1] == agentArg {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		a, err := agent.New(os.Args[2], slog.New(slog.NewTextHandler(os.Stderr, nil)))
		if err == nil {
			a.RenewAfter, _ = time.ParseDuration(os.Getenv("DAF_TEST_RENEW_AFTER"))
			err = a.Run(ctx, os.Getenv("DAF_ENROLL_TOKEN"), os.Getenv("DAF_ENROLL_TOKEN_FILE"))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// logBuffer collects a log that a test may read at the same time.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// --- Cluster ------------------------------------------------------------------------------------------------------------

type cluster struct {
	t      *testing.T
	dbURL  string
	env    map[string]string
	url    string
	grpc   string
	stop   func()
	admin  *client
	logs   *logBuffer
	router routers.Router
}

func database(t *testing.T) string {
	t.Helper()
	server := os.Getenv("DAF_TEST_POSTGRES")
	if server == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("DAF_TEST_POSTGRES is missing")
		}
		t.Skip("DAF_TEST_POSTGRES is not set")
	}
	conn, err := pgx.Connect(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	name := "daf_" + strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(rand.Text()))
	if _, err := conn.Exec(t.Context(), `create database `+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), server)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), `drop database `+name+` with (force)`)
	})
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

const adminEmail, password = "admin@example.com", "a long test password"

func newCluster(t *testing.T, env map[string]string) *cluster {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	c := &cluster{t: t, dbURL: database(t), logs: &logBuffer{}, env: map[string]string{
		"DAF_SECRET_KEY": base64.StdEncoding.EncodeToString(key), "DAF_HTTP_ADDR": "127.0.0.1:0", "DAF_GRPC_ADDR": "127.0.0.1:0",
		"DAF_ADMIN_EMAIL": adminEmail, "DAF_ADMIN_PASSWORD": password, "DAF_HEARTBEAT_SECONDS": "1", "DAF_LEASE_SECONDS": "3",
	}}
	for k, v := range env {
		c.env[k] = v
	}
	c.env["DAF_DATABASE_URL"] = c.dbURL
	doc, err := openapi3.NewLoader().LoadFromData(api.OpenAPI)
	if err != nil {
		t.Fatal(err)
	}
	doc.Servers = nil
	if c.router, err = gorillamux.NewRouter(doc); err != nil {
		t.Fatal(err)
	}
	c.start()
	t.Cleanup(func() {
		c.stop()
		if t.Failed() {
			t.Log("controller:\n" + c.logs.String())
		}
	})
	c.admin = c.login(adminEmail, password)
	return c
}

func (c *cluster) start() {
	c.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	app, err := controller.New(ctx, func(k string) string { return c.env[k] }, slog.New(slog.NewTextHandler(c.logs, nil)))
	if err != nil {
		cancel()
		c.t.Fatal(err)
	}
	// The same addresses after a restart, so that the agents find the controller again.
	c.env["DAF_HTTP_ADDR"], c.env["DAF_GRPC_ADDR"] = app.HTTPAddr(), app.GRPCAddr()
	c.url, c.grpc = "http://"+app.HTTPAddr(), app.GRPCAddr()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	stopped := false
	c.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			c.t.Errorf("the controller ended with %v", err)
		}
	}
}

// runOnce starts a controller that is expected to fail.
func (c *cluster) runOnce() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app, err := controller.New(ctx, func(k string) string { return c.env[k] }, slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	return app.Run(ctx)
}

func (c *cluster) db() *pgx.Conn {
	c.t.Helper()
	conn, err := pgx.Connect(c.t.Context(), c.dbURL)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func (c *cluster) count(sql string) (n int) {
	c.t.Helper()
	if err := c.db().QueryRow(c.t.Context(), sql).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

// --- API ----------------------------------------------------------------------------------------------------------------

type client struct {
	c      *cluster
	cookie *http.Cookie
	token  string
}

// follows checks an answer against the OpenAPI document.
func (c *cluster) follows(req *http.Request, res *http.Response, raw []byte) {
	c.t.Helper()
	route, params, err := c.router.FindRoute(req)
	if err != nil {
		c.t.Fatalf("%s %s is not in the OpenAPI document: %v", req.Method, req.URL.Path, err)
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 res.StatusCode, Header: res.Header, Options: &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true},
	}
	if ct := res.Header.Get("Content-Type"); strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "application/problem+json") {
		in.SetBodyBytes(raw)
	} else {
		in.Options.ExcludeResponseBody = true
	}
	if err := openapi3filter.ValidateResponse(c.t.Context(), in); err != nil {
		c.t.Errorf("%s %s: %d does not follow the OpenAPI document: %v", req.Method, req.URL.Path, res.StatusCode, err)
	}
}

// raw sends a request and checks the answer against the OpenAPI document.
func (k *client) raw(method, path string, body any, header map[string]string) (int, http.Header, []byte) {
	k.c.t.Helper()
	var r io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			r = strings.NewReader(s)
		} else {
			b, err := json.Marshal(body)
			if err != nil {
				k.c.t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
	}
	req, err := http.NewRequestWithContext(k.c.t.Context(), method, k.c.url+path, r)
	if err != nil {
		k.c.t.Fatal(err)
	}
	if k.cookie != nil {
		req.AddCookie(k.cookie)
		req.Header.Set("X-Requested-With", "test")
	}
	if k.token != "" {
		req.Header.Set("Authorization", "Bearer "+k.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for h, v := range header {
		if v == "" {
			req.Header.Del(h)
		} else {
			req.Header.Set(h, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		k.c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		k.c.t.Fatal(err)
	}
	k.c.follows(req, res, raw)
	return res.StatusCode, res.Header, raw
}

func (k *client) do(method, path string, body any, want int, out any) {
	k.c.t.Helper()
	code, _, raw := k.raw(method, path, body, nil)
	if code != want {
		k.c.t.Fatalf("%s %s: %d, want %d: %s", method, path, code, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			k.c.t.Fatal(err)
		}
	}
}

func (k *client) get(path string, out any) { k.c.t.Helper(); k.do("GET", path, nil, 200, out) }

func (c *cluster) login(email, pw string) *client {
	c.t.Helper()
	code, h, raw := (&client{c: c}).raw("POST", "/api/v1/auth/login", map[string]string{"email": email, "password": pw}, nil)
	if code != 200 {
		c.t.Fatalf("login: %d %s", code, raw)
	}
	cookies := (&http.Response{Header: h}).Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		c.t.Fatalf("cookie: %v", cookies)
	}
	return &client{c: c, cookie: cookies[0]}
}

func (c *cluster) user(role string) *client {
	c.t.Helper()
	email := role + "@example.com"
	c.admin.do("POST", "/api/v1/users", map[string]string{"email": email, "displayName": role, "role": role, "password": password}, 201, nil)
	return c.login(email, password)
}

func (c *cluster) apiToken(name, role, class string) *client {
	c.t.Helper()
	var out struct{ Token string }
	c.admin.do("POST", "/api/v1/tokens", map[string]string{"name": name, "role": role, "maxClassification": class}, 201, &out)
	return &client{c: c, token: out.Token}
}

type m = map[string]any

type job struct {
	ID, Status string
	Counts     map[string]map[string]int
	Summary    struct {
		Tasks, ByNode, Labels map[string]int
		Attempts, Lost        int
		Mock                  bool
	}
}

func (k *client) submit(body m) string {
	k.c.t.Helper()
	var out struct{ ID string }
	k.do("POST", "/api/v1/jobs", body, 201, &out)
	return out.ID
}

func (k *client) job(id string) job {
	k.c.t.Helper()
	var j job
	k.get("/api/v1/jobs/"+id, &j)
	return j
}

func wait(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(end) {
			t.Fatalf("waited %s in vain for: %s", limit, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (k *client) finished(id string, limit time.Duration) job {
	k.c.t.Helper()
	var j job
	end := time.Now().Add(limit)
	for j = k.job(id); j.Status == "queued" || j.Status == "running"; j = k.job(id) {
		if time.Now().After(end) {
			k.c.t.Fatalf("the job has not ended in %s: %+v\n%s", limit, j, k.c.why())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return j
}

type result struct {
	ItemID       *string
	Status       string
	Result       map[string]any
	ErrorCode    string
	ErrorMessage string
	NodeName     *string
	Mock         bool
}

func (k *client) results(id, stage string) []result {
	k.c.t.Helper()
	var out struct{ Items []result }
	k.get("/api/v1/jobs/"+id+"/results?limit=1000&stage="+stage, &out)
	return out.Items
}

// --- Nodes ----------------------------------------------------------------------------------------------------------------

type node struct {
	c      *cluster
	name   string
	id     string
	config string
	data   string
	cmd    *exec.Cmd
	log    *logBuffer
	env    []string
}

type nodeView struct {
	ID, Name, Status string
	Connected        bool
	RunningTasks     int
	Limits           struct {
		MaxConcurrentTasks, MaxCPUPercent, MaxMemoryMb int
		MaxClassification                              string
	}
	NodeStatus struct {
		Accepting bool
		Reasons   []string
	}
	CertificateExpiresAt *time.Time
}

const mockProvider = "providers:\n  - {id: mock, type: mock, simulatedLatencyMs: %d}\n"

// node enrolls and starts a node. The limits are YAML lines; latency is how long the mock model thinks.
func (c *cluster) node(name, limits string, latency time.Duration) *node {
	c.t.Helper()
	n := c.prepare(name, limits, fmt.Sprintf(mockProvider, latency.Milliseconds()))
	n.start(c.token(name))
	c.approve(name)
	n.id = c.byName(name).ID
	n.online()
	return n
}

func (c *cluster) token(label string) string {
	c.t.Helper()
	var out struct{ Token string }
	c.admin.do("POST", "/api/v1/enrollment/tokens", m{"label": label}, 201, &out)
	return out.Token
}

func (c *cluster) prepare(name, limits, extra string) *node {
	c.t.Helper()
	dir := c.t.TempDir()
	n := &node{c: c, name: name, config: filepath.Join(dir, "agent.yaml"), data: filepath.Join(dir, "data")}
	n.write(limits, extra)
	return n
}

func (n *node) write(limits, extra string) {
	n.c.t.Helper()
	text := fmt.Sprintf("controller: %s\nserverName: localhost\nname: %s\ndataDir: %s\nconsent: {accepted: true, by: test}\nlabels: {name: %s}\nlimits:\n  maxCpuPercent: 100\n  allowOnBattery: true\n  minBatteryPercent: 0\n  maxTemperatureC: 0\n%s\n%s",
		n.c.grpc, n.name, n.data, n.name, limits, extra)
	if err := os.WriteFile(n.config, []byte(text), 0o600); err != nil {
		n.c.t.Fatal(err)
	}
}

func (n *node) start(token string) {
	n.c.t.Helper()
	n.log = &logBuffer{}
	n.cmd = exec.Command(os.Args[0], agentArg, n.config)
	n.cmd.Env = append(append(os.Environ(), "DAF_ENROLL_TOKEN="+token), n.env...)
	n.cmd.Stderr = n.log
	if err := n.cmd.Start(); err != nil {
		n.c.t.Fatal(err)
	}
	cmd, log := n.cmd, n.log
	n.c.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if n.c.t.Failed() {
			n.c.t.Logf("agent %s:\n%s", n.name, log.String())
		}
	})
}

// kill ends the agent as a power cut does.
func (n *node) kill() { _ = n.cmd.Process.Kill(); _ = n.cmd.Wait() }

// quit ends it as the service manager does.
func (n *node) quit() {
	n.c.t.Helper()
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	if err := n.cmd.Wait(); err != nil {
		n.c.t.Errorf("agent %s: %v", n.name, err)
	}
}

func (n *node) owner(command string) {
	n.c.t.Helper()
	o, err := agent.OpenOwner(n.config)
	if err == nil {
		err = o.Switch(command)
	}
	if err != nil {
		n.c.t.Fatal(err)
	}
}

func (c *cluster) approve(name string) {
	c.t.Helper()
	wait(c.t, 10*time.Second, "the request of "+name, func() bool {
		var out struct {
			Items []struct{ ID, NodeName, Status string }
		}
		c.admin.get("/api/v1/enrollment/requests", &out)
		for _, r := range out.Items {
			if r.NodeName == name && r.Status == "pending" {
				c.admin.do("POST", "/api/v1/enrollment/requests/"+r.ID+"/approve", nil, 200, nil)
				return true
			}
		}
		return false
	})
}

func (c *cluster) byName(name string) nodeView {
	c.t.Helper()
	var out struct{ Items []nodeView }
	c.admin.get("/api/v1/nodes?revoked=true", &out)
	for _, n := range out.Items {
		if n.Name == name {
			return n
		}
	}
	return nodeView{}
}

// why tells what the queue waits for and what the nodes say, for the message of a failed test.
func (c *cluster) why() string {
	c.t.Helper()
	_, _, queue := c.admin.raw("GET", "/api/v1/queue", nil, nil)
	var nodes struct{ Items []map[string]any }
	c.admin.get("/api/v1/nodes?revoked=true", &nodes)
	text := "queue: " + string(queue)
	for _, n := range nodes.Items {
		text += fmt.Sprintf("\n%v: %v", n["name"], n["nodeStatus"])
	}
	return text
}

func (n *node) view() nodeView { n.c.t.Helper(); return n.c.byName(n.name) }

func (n *node) online() {
	n.c.t.Helper()
	wait(n.c.t, 15*time.Second, n.name+" to connect", func() bool { v := n.view(); return v.Connected })
}

func texts(n int) []m {
	var out []m
	for i := range n {
		out = append(out, m{"id": fmt.Sprintf("doc-%d", i), "input": m{"text": fmt.Sprintf("Document number %d. It has a second sentence.", i)}})
	}
	return out
}

func summarize(n int) m {
	return m{"name": "summaries", "workload": "text.summarize", "params": m{"maxSentences": 1}, "items": texts(n)}
}
