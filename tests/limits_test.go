package tests

import (
	"slices"
	"testing"
	"time"
)

func reasons(n *node, want string) func() bool {
	return func() bool { return slices.Contains(n.view().NodeStatus.Reasons, want) }
}

func TestTheOwnersLimitsWin(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "  maxConcurrentTasks: 1\n  maxMemoryMb: 400", 200*time.Millisecond)
	// The controller asks for much more than the owner allows.
	c.admin.do("PATCH", "/api/v1/nodes/"+n.id, m{"policy": m{"maxConcurrentTasks": 50, "maxMemoryMb": 100000, "maxClassification": "restricted"}}, 204, nil)
	time.Sleep(1500 * time.Millisecond)
	if v := n.view(); v.Limits.MaxConcurrentTasks != 1 || v.Limits.MaxMemoryMb != 400 || v.Limits.MaxClassification != "internal" {
		t.Fatalf("%+v", v.Limits)
	}
	if j := c.admin.finished(c.admin.submit(summarize(6)), 20*time.Second); j.Status != "succeeded" {
		t.Fatalf("%+v", j)
	}
	var overlaps int
	if err := c.db().QueryRow(t.Context(), `select count(*) from attempts a join attempts b on a.id < b.id and a.started_at < b.finished_at and b.started_at < a.finished_at`).Scan(&overlaps); err != nil || overlaps != 0 {
		t.Fatalf("%d tasks ran at the same time: %v", overlaps, err)
	}
	// Data above the node's level does not go there.
	job := summarize(1)
	job["classification"] = "confidential"
	id := c.admin.submit(job)
	time.Sleep(1500 * time.Millisecond)
	if j := c.admin.job(id); j.Status != "queued" {
		t.Fatalf("%+v", j)
	}
	// A stricter policy does count.
	c.admin.do("PATCH", "/api/v1/nodes/"+n.id, m{"policy": m{"maxConcurrentTasks": 0}}, 204, nil)
	wait(t, 5*time.Second, "the node to follow the policy", reasons(n, "no_task_slots"))
}

func TestTheOwnerCanPauseAndStop(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "  maxConcurrentTasks: 2", 1200*time.Millisecond)
	id := c.admin.submit(summarize(4))
	wait(t, 10*time.Second, "running tasks", func() bool { return n.view().RunningTasks == 2 })

	n.owner("pause")
	wait(t, 5*time.Second, "the pause", reasons(n, "local_paused"))
	wait(t, 10*time.Second, "the running tasks to finish", func() bool { return n.view().RunningTasks == 0 })
	if j := c.admin.job(id); j.Counts["main"]["succeeded"] != 2 || j.Counts["main"]["queued"] != 2 {
		t.Fatalf("a pause lets the running tasks finish: %+v", j)
	}
	c.admin.do("POST", "/api/v1/nodes/"+n.id+"/resume", nil, 204, nil) // the controller cannot end the owner's pause
	time.Sleep(1500 * time.Millisecond)
	if n.view().NodeStatus.Accepting {
		t.Fatal("only the owner can end the owner's pause")
	}

	n.owner("resume")
	wait(t, 10*time.Second, "running tasks", func() bool { return n.view().RunningTasks == 2 })
	n.owner("stop-tasks")
	wait(t, 5*time.Second, "the emergency stop", func() bool {
		v := n.view()
		return v.RunningTasks == 0 && slices.Contains(v.NodeStatus.Reasons, "local_emergency_stop")
	})
	if j := c.admin.job(id); j.Counts["main"]["queued"] != 2 {
		t.Fatalf("stopped tasks go back to the queue: %+v", j)
	}
	n.owner("resume")
	if j := c.admin.finished(id, 20*time.Second); j.Status != "succeeded" || j.Summary.Lost != 0 {
		t.Fatalf("%+v", j)
	}
}

func TestTheControllerCanPauseAndStop(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "  maxConcurrentTasks: 1", 30*time.Second)
	id := c.admin.submit(summarize(1))
	wait(t, 10*time.Second, "a running task", func() bool { return n.view().RunningTasks == 1 })
	c.admin.do("POST", "/api/v1/nodes/"+n.id+"/stop", nil, 204, nil)
	wait(t, 5*time.Second, "the stop", func() bool { return n.view().RunningTasks == 0 && c.admin.job(id).Counts["main"]["queued"] == 1 })
	c.admin.do("POST", "/api/v1/nodes/"+n.id+"/resume", nil, 204, nil)
	wait(t, 10*time.Second, "the task again", func() bool { return n.view().RunningTasks == 1 })
	c.admin.do("POST", "/api/v1/jobs/"+id+"/cancel", nil, 204, nil)
}

func TestChangedLimitsAreReadWithoutARestart(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	n := c.node("alpha", "  maxConcurrentTasks: 1", 0)
	n.write("  maxConcurrentTasks: 3\n  allowedCategories: [documents]", "providers:\n  - {id: mock, type: mock}\n")
	wait(t, 5*time.Second, "the new limit", func() bool { return n.view().Limits.MaxConcurrentTasks == 3 })
	n.write("  maxConcurrentTasks: a lot", "")
	time.Sleep(1500 * time.Millisecond)
	if v := n.view(); v.Limits.MaxConcurrentTasks != 3 || !v.Connected {
		t.Fatalf("a mistake in the file must change nothing: %+v", v)
	}
	id := c.admin.submit(summarize(1))
	time.Sleep(1200 * time.Millisecond)
	if j := c.admin.job(id); j.Status != "queued" {
		t.Fatalf("language work is not allowed any more: %+v", j)
	}
}

func TestRoutingByLabelAndExternalProvider(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.node("alpha", "", 0)
	c.node("beta", "", 0)
	job := summarize(4)
	job["requirements"] = m{"labels": m{"name": "beta"}}
	if j := c.admin.finished(c.admin.submit(job), 10*time.Second); j.Summary.ByNode["beta"] != 4 {
		t.Fatalf("%+v", j)
	}
	// A schedule that is never open now: yesterday only.
	yesterday := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}[(time.Now().Weekday()+5)%7]
	c.admin.do("PATCH", "/api/v1/nodes/"+c.byName("beta").ID, m{"policy": m{"schedule": []m{{"days": []string{yesterday}, "from": "10:00", "to": "10:01"}}}}, 204, nil)
	wait(t, 5*time.Second, "the schedule", func() bool { return slices.Contains(c.byName("beta").NodeStatus.Reasons, "outside_schedule") })
}
