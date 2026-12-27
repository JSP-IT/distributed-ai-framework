package tests

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestABatchIsSharedByThreeWorkers(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	for _, n := range []string{"alpha", "beta", "gamma"} {
		c.node(n, "  maxConcurrentTasks: 2", 150*time.Millisecond)
	}
	id := c.admin.submit(summarize(24))
	j := c.admin.finished(id, 30*time.Second)
	if j.Status != "succeeded" || j.Summary.Tasks["succeeded"] != 24 || j.Summary.Attempts != 24 || !j.Summary.Mock {
		t.Fatalf("%+v", j)
	}
	if len(j.Summary.ByNode) != 3 {
		t.Fatalf("every worker must get a share: %v\n%s", j.Summary.ByNode, c.why())
	}
	for i, r := range c.admin.results(id, "") {
		if *r.ItemID != fmt.Sprintf("doc-%d", i) || r.Result["summary"] != fmt.Sprintf("Document number %d.", i) || !r.Mock {
			t.Fatalf("result %d: %+v", i, r)
		}
	}
	// JSON Lines has the same results.
	_, h, raw := c.admin.raw("GET", "/api/v1/jobs/"+id+"/results?format=jsonl&limit=5", nil, nil)
	if h.Get("Content-Type") != "application/jsonl" || strings.Count(string(raw), "\n") != 24 {
		t.Fatalf("%s %d lines", h.Get("Content-Type"), strings.Count(string(raw), "\n"))
	}
	var overview struct {
		Nodes     struct{ Online, Accepting int }
		Resources struct{ Slots, CPUCores, MemoryTotalMb int }
	}
	c.admin.get("/api/v1/overview", &overview)
	if overview.Nodes.Online != 3 || overview.Resources.Slots != 6 || overview.Resources.MemoryTotalMb == 0 {
		t.Fatalf("%+v", overview)
	}
	for _, p := range []string{"/api/v1/stats", "/api/v1/cluster/metrics", "/api/v1/models", "/api/v1/queue", "/api/v1/attempts", "/api/v1/audit", "/api/v1/info", "/api/v1/workloads",
		"/api/v1/enrollment/tokens", "/api/v1/users", "/api/v1/tokens", "/api/v1/notifications", "/api/v1/jobs?status=succeeded&search=summ", "/api/v1/me"} {
		c.admin.get(p, nil) // the harness checks them against the OpenAPI document
	}
	n := c.byName("alpha")
	c.admin.get("/api/v1/nodes/"+n.ID+"/metrics", nil)
}

func TestAKilledWorkerDoesNotLoseWork(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("alpha", "  maxConcurrentTasks: 2", time.Second)
	victim := c.node("beta", "  maxConcurrentTasks: 2", time.Second)
	c.node("gamma", "  maxConcurrentTasks: 2", time.Second)
	id := c.admin.submit(summarize(18))
	wait(t, 10*time.Second, "tasks on the victim", func() bool { return victim.view().RunningTasks == 2 })
	victim.kill()
	j := c.admin.finished(id, 40*time.Second)
	if j.Status != "succeeded" || j.Summary.Tasks["succeeded"] != 18 || j.Summary.Lost < 1 {
		t.Fatalf("%+v", j)
	}
	if n := len(c.admin.results(id, "")); n != 18 {
		t.Fatalf("%d results", n)
	}
	// Exactly one success for each task, and the lost attempts belong to the victim.
	var bad int
	if err := c.db().QueryRow(t.Context(), `select count(*) from (select task_id from attempts where status = 'succeeded' group by 1 having count(*) <> 1) x`).Scan(&bad); err != nil || bad != 0 {
		t.Fatal(bad, err)
	}
	var history struct {
		Items []struct{ NodeName, Status, ErrorCode string }
	}
	c.admin.get("/api/v1/attempts?status=lost", &history)
	for _, a := range history.Items {
		if a.NodeName != "beta" || a.ErrorCode != "node_lost" {
			t.Fatalf("%+v", a)
		}
	}
	var notes struct{ Items []struct{ Kind string } }
	c.admin.get("/api/v1/notifications?open=true", &notes)
	for _, kind := range []string{"node_offline", "tasks_recovered"} {
		if !slices.ContainsFunc(notes.Items, func(n struct{ Kind string }) bool { return n.Kind == kind }) {
			t.Errorf("no notification %s in %+v", kind, notes.Items)
		}
	}
	if slices.ContainsFunc(notes.Items, func(n struct{ Kind string }) bool { return n.Kind == "enrollment_waiting" }) {
		t.Error("a request that has been approved needs no attention any more")
	}
	c.admin.do("POST", "/api/v1/notifications/acknowledge", nil, 204, nil)
	c.admin.get("/api/v1/notifications?open=true", &notes)
	if len(notes.Items) != 0 {
		t.Fatal("all of them were acknowledged")
	}
}

func TestALeavingWorkerGivesItsTasksBackAtOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, map[string]string{"DAF_LEASE_SECONDS": "600"}) // waiting for the lease would time out the test
	leaving := c.node("alpha", "  maxConcurrentTasks: 2", 20*time.Second)
	id := c.admin.submit(summarize(2))
	wait(t, 10*time.Second, "running tasks", func() bool { return leaving.view().RunningTasks == 2 })
	c.node("beta", "  maxConcurrentTasks: 2", 10*time.Millisecond)
	leaving.quit()
	j := c.admin.finished(id, 10*time.Second)
	if j.Status != "succeeded" || j.Summary.Lost != 0 || j.Summary.ByNode["beta"] != 2 {
		t.Fatalf("%+v", j)
	}
}

func TestARestartedWorkerFreesItsOldTasks(t *testing.T) {
	t.Parallel()
	c := newCluster(t, map[string]string{"DAF_LEASE_SECONDS": "600"})
	n := c.node("alpha", "  maxConcurrentTasks: 1", 700*time.Millisecond)
	id := c.admin.submit(summarize(3))
	wait(t, 10*time.Second, "a running task", func() bool { return n.view().RunningTasks == 1 })
	n.kill()
	n.start("") // the membership is on the disk; no new token
	j := c.admin.finished(id, 20*time.Second)
	if j.Status != "succeeded" || j.Summary.Lost != 1 {
		t.Fatalf("%+v", j)
	}
}

func TestTheControllerCanRestartInTheMiddle(t *testing.T) {
	t.Parallel()
	c := newCluster(t, map[string]string{"DAF_LEASE_SECONDS": "20"})
	n := c.node("alpha", "  maxConcurrentTasks: 2", 1500*time.Millisecond)
	id := c.admin.submit(summarize(6))
	wait(t, 10*time.Second, "running tasks", func() bool { return n.view().RunningTasks == 2 })
	c.stop()
	c.start()
	j := c.admin.finished(id, 40*time.Second) // the session of the console survives too
	if j.Status != "succeeded" || j.Summary.Attempts != 6 || j.Summary.Lost != 0 {
		t.Fatalf("the tasks that were running must simply go on: %+v", j)
	}
}

var labels = m{"labels": []m{{"name": "invoice", "description": "invoice total due"}, {"name": "contract", "description": "agreement parties"}}}

func pipeline(items []m) m {
	return m{"name": "documents", "mode": "pipeline", "items": items, "stages": []m{
		{"name": "extract", "workload": "document.process"},
		{"name": "classify", "workload": "document.classify", "dependsOn": []string{"extract"}, "input": m{"text": "$stages.extract.text"}, "params": labels},
		{"name": "summarize", "workload": "text.summarize", "dependsOn": []string{"extract"}, "input": m{"text": "$stages.extract.text"}, "params": m{"maxSentences": 1}},
		{"name": "combine", "workload": "results.combine", "scope": "job", "dependsOn": []string{"classify", "summarize"}, "allowFailedDependencies": true,
			"input":  m{"items": m{"$each": m{"id": "$itemId", "label": "$stages.classify.label", "summary": "$stages.summarize.summary"}}},
			"params": m{"requiredFields": []string{"label", "summary"}, "groupBy": "label"}},
	}}
}

func TestSpecializedWorkersCooperate(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("documents", "  allowedCategories: [documents, combine]", 0)
	c.node("language", "  allowedCategories: [language]\n  maxConcurrentTasks: 4", 20*time.Millisecond)
	items := []m{
		{"id": "a", "input": m{"content": "# Invoice\n\nInvoice total due in January.", "contentType": "text/markdown"}},
		{"id": "b", "input": m{"content": "<h1>Agreement</h1><p>An agreement between the parties.</p>", "contentType": "text/html"}},
		{"id": "broken", "input": m{"content": "%%%", "encoding": "base64"}},
	}
	id := c.admin.submit(pipeline(items))
	j := c.admin.finished(id, 20*time.Second)
	if j.Status != "partial" || j.Counts["classify"]["skipped"] != 1 || j.Counts["combine"]["succeeded"] != 1 || j.Summary.Labels["invoice"] != 1 {
		t.Fatalf("%+v", j)
	}
	r := c.admin.results(id, "") // the last stage only
	if len(r) != 1 || r[0].ItemID != nil || *r[0].NodeName != "documents" {
		t.Fatalf("%+v", r)
	}
	groups := r[0].Result["groups"].(map[string]any)
	if r[0].Result["valid"] != 2.0 || groups["invoice"] != 1.0 || groups["contract"] != 1.0 {
		t.Fatalf("%v", r[0].Result)
	}
	for _, x := range c.admin.results(id, "summarize") {
		if x.Status == "succeeded" && *x.NodeName != "language" {
			t.Fatalf("%+v", x)
		}
	}

	// The same without permission for failures: the last stage is skipped.
	strict := pipeline(items)
	strict["stages"].([]m)[3]["allowFailedDependencies"] = false
	if j = c.admin.finished(c.admin.submit(strict), 20*time.Second); j.Status != "partial" || j.Counts["combine"]["skipped"] != 1 {
		t.Fatalf("%+v", j)
	}
	// Running it again keeps what succeeded.
	c.admin.do("POST", "/api/v1/jobs/"+j.ID+"/retry", nil, 204, nil)
	again := c.admin.finished(j.ID, 20*time.Second)
	if again.Status != "partial" || again.Summary.Attempts != j.Summary.Attempts+1 {
		t.Fatalf("only the broken document may be tried again: %+v", again)
	}
}

func TestFailuresAndTimeouts(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("alpha", "  maxConcurrentTasks: 4", 4*time.Second)
	job := summarize(1)
	job["timeoutSeconds"], job["maxAttempts"] = 1, 2
	began := time.Now()
	j := c.admin.finished(c.admin.submit(job), 30*time.Second)
	r := c.admin.results(j.ID, "")[0]
	if j.Status != "failed" || j.Summary.Attempts != 2 || r.ErrorCode != "timeout" {
		t.Fatalf("%+v %+v", j, r)
	}
	if d := time.Since(began); d < 3*time.Second {
		t.Fatalf("the second try must wait a little; everything took %s", d)
	}
	// A mistake in the input is not tried again.
	j = c.admin.finished(c.admin.submit(m{"name": "bad", "workload": "document.process", "items": []m{{"input": m{"content": "%", "encoding": "base64"}}}}), 10*time.Second)
	if j.Status != "failed" || j.Summary.Attempts != 1 {
		t.Fatalf("%+v", j)
	}
}

func TestCancellation(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "  maxConcurrentTasks: 2", time.Minute)
	id := c.admin.submit(summarize(5))
	wait(t, 10*time.Second, "running tasks", func() bool { return n.view().RunningTasks == 2 })
	c.admin.do("DELETE", "/api/v1/jobs/"+id, nil, 409, nil)
	c.admin.do("POST", "/api/v1/jobs/"+id+"/cancel", nil, 204, nil)
	if j := c.admin.job(id); j.Status != "cancelled" || j.Summary.Tasks["cancelled"] != 5 {
		t.Fatalf("%+v", j)
	}
	wait(t, 5*time.Second, "the agent to stop its processes", func() bool { return strings.Count(n.log.String(), "task cancelled") == 2 })
	c.admin.do("POST", "/api/v1/jobs/"+id+"/cancel", nil, 409, nil)
	c.admin.do("DELETE", "/api/v1/jobs/"+id, nil, 204, nil)
	c.admin.do("GET", "/api/v1/jobs/"+id, nil, 404, nil)
}

func TestSubmittingIsIdempotentAndChecked(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	key := map[string]string{"Idempotency-Key": "order-1"}
	code1, h, first := c.admin.raw("POST", "/api/v1/jobs", summarize(2), key)
	code2, _, second := c.admin.raw("POST", "/api/v1/jobs", summarize(2), key)
	code3, _, _ := c.admin.raw("POST", "/api/v1/jobs", summarize(3), key)
	if code1 != 201 || code2 != 200 || code3 != 409 || string(first) != string(second) || !strings.HasPrefix(h.Get("Location"), "/api/v1/jobs/") {
		t.Fatalf("%d %d %d %s %s", code1, code2, code3, first, second)
	}
	other := c.apiToken("other", "operator", "internal")
	if code, _, raw := other.raw("POST", "/api/v1/jobs", summarize(2), key); code != 201 || string(raw) == string(first) {
		t.Fatal("the keys of different users have nothing to do with each other")
	}

	change := func(f func(m)) m { j := summarize(1); f(j); return j }
	for name, body := range map[string]m{
		"no items":          change(func(j m) { j["items"] = []m{} }),
		"unknown workload":  change(func(j m) { j["workload"] = "shell.run" }),
		"unknown version":   change(func(j m) { j["version"] = "9.0.0" }),
		"wrong input":       change(func(j m) { j["items"] = []m{{"input": m{"text": 5}}} }),
		"extra input field": change(func(j m) { j["items"] = []m{{"input": m{"text": "a", "command": "ls"}}} }),
		"wrong parameter":   change(func(j m) { j["params"] = m{"maxSentences": 0} }),
		"same id twice": change(func(j m) {
			j["items"] = []m{{"id": "x", "input": m{"text": "a"}}, {"id": "x", "input": m{"text": "b"}}}
		}),
		"classification":    change(func(j m) { j["classification"] = "secret" }),
		"priority":          change(func(j m) { j["priority"] = 10 }),
		"stages in a batch": change(func(j m) { j["stages"] = []m{{"name": "a", "workload": "text.summarize"}} }),
		"circle": {"name": "x", "mode": "pipeline", "items": texts(1), "stages": []m{
			{"name": "a", "workload": "text.summarize", "dependsOn": []string{"b"}, "input": m{"text": "$stages.b.summary"}},
			{"name": "b", "workload": "text.summarize", "dependsOn": []string{"a"}, "input": m{"text": "$stages.a.summary"}}}},
		"no input for a later stage": {"name": "x", "mode": "pipeline", "items": texts(1), "stages": []m{
			{"name": "a", "workload": "text.summarize"}, {"name": "b", "workload": "text.summarize", "dependsOn": []string{"a"}}}},
	} {
		if code, _, raw := c.admin.raw("POST", "/api/v1/jobs", body, nil); code != 422 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	if code, _, _ := c.admin.raw("POST", "/api/v1/jobs", `{"name":"x","shell":"ls"}`, nil); code != 400 {
		t.Errorf("an unknown field: %d", code)
	}
}

func TestInputsCanBeDiscarded(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("alpha", "", 0)
	job := summarize(2)
	job["discardInputs"] = true
	id := c.admin.submit(job)
	c.admin.finished(id, 10*time.Second)
	var left int
	if err := c.db().QueryRow(t.Context(), `select (select count(*) from job_items where input is not null) + (select count(*) from tasks where input is not null)`).Scan(&left); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	if len(c.admin.results(id, "")) != 2 {
		t.Fatal("the results stay")
	}
}

func TestWaitingIsExplained(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "", 0)
	job := summarize(2)
	job["requirements"] = m{"model": "a-large-model"}
	id := c.admin.submit(job)
	// Work that nobody can do does not hide the work behind it.
	if j := c.admin.finished(c.admin.submit(summarize(1)), 10*time.Second); j.Status != "succeeded" {
		t.Fatalf("%+v", j)
	}
	var queue struct {
		Items []struct {
			JobID   string
			Waiting int
			Reasons map[string]int
		}
	}
	c.admin.get("/api/v1/queue", &queue)
	if len(queue.Items) != 1 || queue.Items[0].JobID != id || queue.Items[0].Waiting != 2 || queue.Items[0].Reasons["model_not_available"] != 1 {
		t.Fatalf("%+v", queue)
	}
	var tasks struct{ Items []struct{ ID string } }
	c.admin.get("/api/v1/jobs/"+id+"/tasks", &tasks)
	var detail struct{ Waiting map[string]string }
	c.admin.get("/api/v1/tasks/"+tasks.Items[0].ID, &detail)
	if detail.Waiting[n.name] != "model_not_available" {
		t.Fatalf("%+v", detail)
	}
}

func TestCustomizedWorkloadsNeedAnApproval(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("alpha", "", 0)
	title := m{"en": "One-line summary", "fi": "Yhden lauseen tiivistelmä"}
	def := m{"name": "company.brief", "version": "1.0.0", "title": title, "handler": "text.summarize@1", "defaults": m{"maxSentences": 1}, "locked": []string{"maxSentences"}}
	c.admin.do("POST", "/api/v1/workloads", def, 201, nil)
	c.admin.do("POST", "/api/v1/workloads", def, 409, nil)
	job := m{"name": "x", "workload": "company.brief", "items": texts(1)}
	c.admin.do("POST", "/api/v1/jobs", job, 422, nil)
	c.admin.do("PUT", "/api/v1/workloads/company.brief/1.0.0/status", m{"status": "approved"}, 204, nil)
	if j := c.admin.finished(c.admin.submit(job), 10*time.Second); j.Status != "succeeded" {
		t.Fatalf("%+v", j)
	}
	job["params"] = m{"maxSentences": 9}
	c.admin.do("POST", "/api/v1/jobs", job, 422, nil)
	delete(job, "params")
	c.admin.do("PUT", "/api/v1/workloads/company.brief/1.0.0/status", m{"status": "disabled"}, 204, nil)
	c.admin.do("POST", "/api/v1/jobs", job, 422, nil)

	def["version"], def["handler"] = "1.0.1", "shell.run@1"
	c.admin.do("POST", "/api/v1/workloads", def, 422, nil)
	def["handler"], def["defaults"], def["locked"] = "text.summarize@1", m{"command": "ls"}, nil
	c.admin.do("POST", "/api/v1/workloads", def, 422, nil)
}
