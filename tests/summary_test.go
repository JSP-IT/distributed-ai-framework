package tests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type summary struct {
	Version int
	Items   []summaryItem
	Keys    []map[string]string
}

type summaryItem struct {
	Key       string
	Value     int
	Unit      string
	Of        *int
	Attention bool
	Path      string
}

const summaryPath = "/api/v1/summary"

func (k *client) summary() (s summary, text string) {
	k.c.t.Helper()
	code, _, raw := k.raw("GET", summaryPath, nil, nil)
	if err := json.Unmarshal(raw, &s); code != 200 || err != nil {
		k.c.t.Fatalf("%d %v %s", code, err, raw)
	}
	return s, string(raw)
}

func (s summary) item(key string) (i summaryItem) {
	for _, i = range s.Items {
		if i.Key == key {
			return i
		}
	}
	return summaryItem{}
}

func (s summary) keys() (out []string) {
	for _, i := range s.Items {
		out = append(out, i.Key)
	}
	return out
}

func TestTheSummaryHasOnlyWhatThePersonMaySee(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	db := c.db()
	change := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	viewer, auditor, operator := c.user("viewer"), c.user("auditor"), c.user("operator")
	s, _ := c.admin.summary()
	if s.Version != 1 || s.item("nodes.online").Value != 0 || *s.item("nodes.online").Of != 0 || !s.item("nodes.online").Attention || s.item("jobs.failed").Attention || s.item("enrollments.waiting").Attention || s.Keys == nil || len(s.Keys) != 0 {
		t.Errorf("an empty cluster: %+v", s)
	}

	// Nodes: one is connected, one is approved and away.
	c.fake("alpha").connect()
	away := c.fake("beta")
	nodes := func() summaryItem { s, _ := viewer.summary(); return s.item("nodes.online") }
	wait(t, 10*time.Second, "the node", func() bool { return nodes().Value == 1 })
	if n := nodes(); *n.Of != 2 || n.Attention || n.Path != "/nodes" || n.Unit != "count" {
		t.Errorf("a node that has been away for a moment: %+v", n)
	}
	change(`update nodes set enrolled_at = now() - interval '9 days', last_seen_at = now() - interval '25 hours' where id::text = $1`, away.id)
	if n := nodes(); n.Value != 1 || !n.Attention {
		t.Errorf("a node that has been away for more than a day: %+v", n)
	}
	change(`update nodes set status = 'revoked' where id::text = $1`, away.id)
	if n := nodes(); *n.Of != 1 || n.Attention {
		t.Errorf("a revoked node is not missed: %+v", n)
	}

	// Jobs: no node takes these, so they stay as the test makes them.
	job := func(name, class, status, ended string) {
		t.Helper()
		b := summarize(1)
		b["name"], b["classification"], b["requirements"] = name, class, m{"labels": m{"site": "nowhere"}}
		id := c.admin.submit(b)
		if status != "queued" {
			change(`update tasks set status = 'failed' where job_id::text = $1`, id)
			change(`update jobs set status = $2, finished_at = now() - $3::interval where id::text = $1`, id, status, ended)
		}
	}
	job("offers", "internal", "queued", "")
	job("salaries", "confidential", "queued", "")
	job("redundancies", "confidential", "failed", "1 hour")
	for name, k := range map[string]*client{"viewer": viewer, "auditor": auditor} {
		if s, _ := k.summary(); s.item("jobs.open").Value != 1 || s.item("jobs.failed").Value != 0 || s.item("jobs.failed").Attention {
			t.Errorf("%s: %+v", name, s)
		}
	}
	job("partly", "internal", "partial", "2 hours")
	job("failed", "internal", "failed", "3 hours")
	job("old", "internal", "failed", "25 hours")
	job("good", "internal", "succeeded", "1 hour")
	for name, want := range map[string]int{"viewer": 2, "operator": 3} {
		k := map[string]*client{"viewer": viewer, "operator": operator}[name]
		if s, _ := k.summary(); s.item("jobs.failed").Value != want || !s.item("jobs.failed").Attention || s.item("jobs.open").Attention {
			t.Errorf("%s: %+v", name, s)
		}
	}
	// The pages that the items name show the same jobs: the path of the console and the API have the same filter.
	for _, key := range []string{"jobs.open", "jobs.failed"} {
		s, _ := viewer.summary()
		var list struct{ Items []struct{ Name string } }
		viewer.get("/api/v1"+s.item(key).Path, &list)
		if want := s.item(key).Value; len(list.Items) < want || len(list.Items) == 0 {
			t.Errorf("%s: %d, and its page has %v", key, want, list.Items)
		}
	}

	// Enrollments and keys are for administrators, who can approve and renew.
	waiting := c.prepare("gamma", "", "")
	waiting.start(c.token("gamma"))
	wait(t, 15*time.Second, "the request", func() bool { s, _ := c.admin.summary(); return s.item("enrollments.waiting").Value == 1 })
	for name, days := range map[string]int{"Workflow Toolkit": 30, "Ends first": 2, "Has no end": 0, "Has been revoked": 30, "Has ended": 30} {
		c.admin.do("POST", "/api/v1/tokens", m{"name": name, "role": "operator", "expiresInDays": days}, 201, nil)
	}
	change(`update api_tokens set revoked_at = now() where name = 'Has been revoked'`)
	change(`update api_tokens set expires_at = now() - interval '1 minute' where name = 'Has ended'`)
	s, text := c.admin.summary()
	if i := s.item("enrollments.waiting"); !i.Attention || i.Path != "/enrollment" {
		t.Errorf("%+v", i)
	}
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format(time.DateOnly) }
	if want := fmt.Sprint([]map[string]string{{"key": "apiToken", "name": "Ends first", "expiresOn": day(2), "path": "/access"}, {"key": "apiToken", "name": "Workflow Toolkit", "expiresOn": day(30), "path": "/access"}}); fmt.Sprint(s.Keys) != want {
		t.Errorf("keys: %v, want %s", s.Keys, want)
	}
	for _, k := range []*client{viewer, auditor, operator} {
		s, raw := k.summary()
		if s.Keys != nil || strings.Contains(raw, "keys") || !slices.Equal(s.keys(), []string{"nodes.online", "jobs.open", "jobs.failed"}) {
			t.Errorf("not for this role: %s", raw)
		}
		text += raw
	}
	for _, never := range []string{"salaries", "redundancies", "offers", "alpha", "beta", "gamma", "example.com", "daf_", "Administrator", "argon2", away.id} {
		if strings.Contains(text, never) {
			t.Errorf("the summary tells %q", never)
		}
	}
}

func TestTheSummaryDoesNotMakeTheSessionLonger(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	ends := func() (at time.Time) {
		t.Helper()
		if err := c.db().QueryRow(t.Context(), `update sessions set expires_at = least(expires_at, now() + interval '1 minute') returning expires_at`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := ends()
	code, h, _ := c.admin.raw("GET", summaryPath, nil, nil)
	if after := ends(); code != 200 || !after.Equal(before) || h.Get("Set-Cookie") != "" {
		t.Errorf("%d: the session ended at %s and now at %s, cookie %q", code, before, after, h.Get("Set-Cookie"))
	}
	if _, err := c.db().Exec(t.Context(), `update sessions set expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	c.admin.do("GET", summaryPath, nil, 401, nil)
}

func TestOnlyOneOtherOriginReadsOnlyTheSummary(t *testing.T) {
	t.Parallel()
	const origin = "https://workbench.example.com"
	ask := func(c *cluster, method, path, from string, signedIn bool) (int, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, c.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if from != "" {
			req.Header.Set("Origin", from)
		}
		if method == "OPTIONS" {
			req.Header.Set("Access-Control-Request-Method", "GET")
			req.Header.Set("Access-Control-Request-Headers", "authorization")
		}
		if signedIn {
			req.AddCookie(c.admin.cookie)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode, res.Header
	}
	closed := func(what string, h http.Header) {
		t.Helper()
		for name := range h {
			if strings.HasPrefix(name, "Access-Control-") {
				t.Errorf("%s: %s is %q", what, name, h.Get(name))
			}
		}
	}

	c := newCluster(t, map[string]string{"SUMMARY_ORIGIN": origin})
	for signedIn, want := range map[bool]int{true: 200, false: 401} {
		code, h := ask(c, "GET", summaryPath, origin, signedIn)
		if code != want || h.Get("Access-Control-Allow-Origin") != origin || h.Get("Access-Control-Allow-Credentials") != "true" || h.Get("Vary") != "Origin" || h.Get("Cache-Control") != "no-store" {
			t.Errorf("signed in %t: %d %v", signedIn, code, h)
		}
		delete(h, "Access-Control-Allow-Origin")
		delete(h, "Access-Control-Allow-Credentials")
		closed("nothing more than that", h)
	}
	for _, other := range []string{"", "null", "https://example.com", "http://workbench.example.com", origin + ":8443", origin + ".evil.example", "https://evil-workbench.example.com", strings.ToUpper(origin)} {
		code, h := ask(c, "GET", summaryPath, other, true)
		if code != 200 || h.Get("Vary") != "Origin" {
			t.Errorf("origin %q: %d %v", other, code, h)
		}
		closed("origin "+other, h)
	}
	for _, r := range [][2]string{{"OPTIONS", summaryPath}, {"HEAD", summaryPath}, {"POST", summaryPath}, {"GET", summaryPath + "/"}, {"GET", "/api/v1/overview"}, {"GET", "/api/v1/me"}, {"GET", "/api/v1/tokens"}, {"OPTIONS", "/api/v1/jobs"}, {"GET", "/"}} {
		code, h := ask(c, r[0], r[1], origin, true)
		if r[0] == "OPTIONS" && code < 400 {
			t.Errorf("a preflight request got %d", code)
		}
		closed(r[0]+" "+r[1], h)
	}

	alone := newCluster(t, nil)
	_, h := ask(alone, "GET", summaryPath, origin, true)
	closed("without the setting", h)
	if h.Get("Vary") != "" {
		t.Errorf("without the setting nothing changes: %v", h)
	}
}
