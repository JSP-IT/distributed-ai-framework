package limits

import (
	"slices"
	"testing"
	"time"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

func ptr[T any](v T) *T { return &v }

var machine = Machine{MemoryMB: 8000, Cores: 8}

func TestPolicyCanOnlyMakeLimitsStricter(t *testing.T) {
	own := &Limits{MaxCPUPercent: ptr(50), MaxMemoryMB: ptr(1000), MaxConcurrentTasks: ptr(1), MaxTemperatureC: ptr(70), MaxNetworkMBPerDay: 100,
		MinBatteryPercent: ptr(60), IdleOnly: true, AllowedCategories: []string{"documents"}, MaxClassification: "internal"}
	loose := &nodev1.NodePolicy{MaxCpuPercent: ptr(uint32(100)), MaxMemoryMb: ptr(uint32(9999)), MaxConcurrentTasks: ptr(uint32(50)), MaxTemperatureC: ptr(uint32(100)),
		MaxNetworkMbPerDay: ptr(uint32(5000)), MinBatteryPercent: ptr(uint32(1)), IdleOnly: ptr(false), AllowGpu: ptr(true), AllowOnBattery: ptr(true),
		AllowedCategories: []string{"documents", "language"}, MaxClassification: "restricted"}
	e := Combine(own, loose, machine)
	if e.MaxCPUPercent != 50 || e.MaxMemoryMB != 1000 || e.MaxConcurrentTasks != 1 || e.MaxTemperatureC != 70 || e.MaxNetworkMBPerDay != 100 ||
		e.MinBatteryPercent != 60 || !e.IdleOnly || e.AllowGPU || e.AllowOnBattery || !slices.Equal(e.AllowedCategories, []string{"documents"}) || e.MaxClassification != "internal" {
		t.Fatalf("the controller loosened a local limit: %+v", e)
	}

	open := &Limits{MaxCPUPercent: ptr(100), MaxConcurrentTasks: ptr(8), AllowGPU: true, AllowOnBattery: true, MaxTemperatureC: ptr(0), MaxClassification: "restricted"}
	strict := &nodev1.NodePolicy{MaxCpuPercent: ptr(uint32(30)), MaxMemoryMb: ptr(uint32(500)), MaxConcurrentTasks: ptr(uint32(2)), MaxTemperatureC: ptr(uint32(60)),
		MaxNetworkMbPerDay: ptr(uint32(10)), MinBatteryPercent: ptr(uint32(80)), IdleOnly: ptr(true), AllowGpu: ptr(false), AllowOnBattery: ptr(false),
		AllowedCategories: []string{"combine"}, MaxClassification: "public"}
	e = Combine(open, strict, machine)
	if e.MaxCPUPercent != 30 || e.MaxMemoryMB != 500 || e.MaxConcurrentTasks != 2 || e.MaxTemperatureC != 60 || e.MaxNetworkMBPerDay != 10 ||
		e.MinBatteryPercent != 80 || !e.IdleOnly || e.AllowGPU || e.AllowOnBattery || !slices.Equal(e.AllowedCategories, []string{"combine"}) || e.MaxClassification != "public" {
		t.Fatalf("a stricter policy must count: %+v", e)
	}
}

func TestDefaultsAreCareful(t *testing.T) {
	e := Combine(&Limits{}, &nodev1.NodePolicy{}, machine)
	if e.MaxCPUPercent != 80 || e.MaxMemoryMB != 4000 || e.MaxConcurrentTasks != 4 || e.AllowGPU || e.AllowOnBattery || e.MaxClassification != "internal" {
		t.Fatalf("%+v", e)
	}
	if e := Combine(&Limits{}, &nodev1.NodePolicy{}, Machine{MemoryMB: 4000, Cores: 4, Mode: "lightweight"}); e.MaxConcurrentTasks != 1 {
		t.Fatalf("lightweight: %+v", e)
	}
	e = Combine(&Limits{MaxConcurrentTasks: ptr(4)}, &nodev1.NodePolicy{}, Machine{MemoryMB: 4000, Cores: 4, Mode: "monitor"})
	if got := e.Refusals(calm()); !slices.Equal(got, []string{MonitorOnly}) {
		t.Fatalf("a monitoring node takes no tasks: %v", got)
	}
	if e := Combine(&Limits{}, &nodev1.NodePolicy{MaxClassification: "nonsense"}, machine); e.RefuseTask(Task{Category: "language", Classification: "public"}, 0, 0) == "" {
		t.Fatal("an unknown classification must permit nothing")
	}
}

func calm() State {
	return State{Now: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC), CPUPercent: 5, MemoryAvailableMB: 4000, StorageMB: 9000}
}

func TestRefusals(t *testing.T) {
	cases := []struct {
		name   string
		limits Limits
		policy nodev1.NodePolicy
		change func(*State)
		want   []string
	}{
		{"calm", Limits{}, nodev1.NodePolicy{}, func(*State) {}, []string{}},
		{"owner's pause", Limits{}, nodev1.NodePolicy{}, func(s *State) { s.Paused = true }, []string{LocalPause}},
		{"owner's stop", Limits{}, nodev1.NodePolicy{}, func(s *State) { s.Stopped = true }, []string{LocalStop}},
		{"controller's pause", Limits{}, nodev1.NodePolicy{Paused: true}, func(*State) {}, []string{PolicyPause}},
		{"controller's stop", Limits{}, nodev1.NodePolicy{EmergencyStop: true}, func(*State) {}, []string{PolicyStop}},
		{"busy processor", Limits{MaxCPUPercent: ptr(60)}, nodev1.NodePolicy{}, func(s *State) { s.CPUPercent = 61 }, []string{CPUBusy}},
		{"100 % means no limit", Limits{MaxCPUPercent: ptr(100)}, nodev1.NodePolicy{}, func(s *State) { s.CPUPercent = 100 }, []string{}},
		{"in use", Limits{IdleOnly: true}, nodev1.NodePolicy{}, func(s *State) { s.Idle = ptr(time.Minute) }, []string{NotIdle}},
		{"idle", Limits{IdleOnly: true}, nodev1.NodePolicy{}, func(s *State) { s.Idle = ptr(time.Hour) }, []string{}},
		{"nobody knows whether it is idle", Limits{IdleOnly: true}, nodev1.NodePolicy{}, func(*State) {}, []string{IdleUnknown}},
		{"battery", Limits{}, nodev1.NodePolicy{}, func(s *State) { s.OnBattery = ptr(true) }, []string{OnBattery}},
		{"battery allowed", Limits{AllowOnBattery: true}, nodev1.NodePolicy{}, func(s *State) { s.OnBattery = ptr(true); s.BatteryPercent = ptr(90.0) }, []string{}},
		{"battery allowed but low", Limits{AllowOnBattery: true}, nodev1.NodePolicy{}, func(s *State) { s.OnBattery = ptr(true); s.BatteryPercent = ptr(20.0) }, []string{BatteryLow}},
		{"battery without a measurement", Limits{AllowOnBattery: true}, nodev1.NodePolicy{}, func(s *State) { s.BatteryUnknown = true }, []string{NoBatteryData}},
		{"charging and low", Limits{}, nodev1.NodePolicy{}, func(s *State) { s.OnBattery = ptr(false); s.BatteryPercent = ptr(5.0) }, []string{}},
		{"hot", Limits{MaxTemperatureC: ptr(70)}, nodev1.NodePolicy{}, func(s *State) { s.TemperatureC = ptr(70.0) }, []string{TooHot}},
		{"no thermometer", Limits{MaxTemperatureC: ptr(70)}, nodev1.NodePolicy{}, func(*State) {}, []string{}},
		{"network", Limits{MaxNetworkMBPerDay: 10}, nodev1.NodePolicy{}, func(s *State) { s.NetworkMBToday = 10 }, []string{NetworkUsedUp}},
		{"memory and disk", Limits{}, nodev1.NodePolicy{}, func(s *State) { s.MemoryAvailableMB = 10; s.StorageMB = 10 }, []string{MemoryLow, StorageLow}},
		{"outside the hours", Limits{Schedule: []Window{{[]string{"mon"}, "18:00", "07:00"}}}, nodev1.NodePolicy{}, func(*State) {}, []string{OutsideHours}},
		{"both schedules must be open", Limits{Schedule: []Window{{[]string{"mon"}, "08:00", "16:00"}}},
			nodev1.NodePolicy{Schedule: []*nodev1.ScheduleWindow{{Days: []string{"mon"}, From: "13:00", To: "16:00"}}}, func(*State) {}, []string{OutsideHours}},
	}
	for i := range cases {
		c := &cases[i]
		t.Run(c.name, func(t *testing.T) {
			s := calm()
			c.change(&s)
			e := Combine(&c.limits, &c.policy, machine)
			if got := e.Refusals(s); !slices.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestSchedule(t *testing.T) {
	night := []Window{{[]string{"mon", "fri"}, "18:00", "07:00"}}
	at := func(day, hour, minute int) bool { // 28 December 2026 is a Monday
		return Open(night, time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC))
	}
	for _, c := range []struct {
		day, hour, minute int
		want              bool
	}{{28, 17, 59, false}, {28, 18, 0, true}, {28, 23, 59, true}, {29, 0, 0, true}, {29, 6, 59, true}, {29, 7, 0, false}, {29, 18, 0, false}, {28, 3, 0, false}} {
		if got := at(c.day, c.hour, c.minute); got != c.want {
			t.Errorf("%d. at %02d:%02d: %v", c.day, c.hour, c.minute, got)
		}
	}
}

func TestTaskAdmission(t *testing.T) {
	e := Combine(&Limits{MaxConcurrentTasks: ptr(2), MaxMemoryMB: ptr(300), AllowedCategories: []string{"language"}}, &nodev1.NodePolicy{}, machine)
	fits := Task{Category: "language", Classification: "internal", MemoryMB: 100}
	for name, c := range map[string]struct {
		task          Task
		running, used int
		want          string
	}{
		"fits":           {fits, 1, 100, ""},
		"full":           {fits, 2, 0, "node_full"},
		"memory":         {fits, 1, 250, "not_enough_memory"},
		"category":       {Task{Category: "documents", Classification: "public"}, 0, 0, "category_not_allowed"},
		"classification": {Task{Category: "language", Classification: "confidential"}, 0, 0, "classification_too_high"},
		"gpu":            {Task{Category: "language", Classification: "public", NeedsGPU: true}, 0, 0, "no_gpu"},
	} {
		if got := e.RefuseTask(c.task, c.running, c.used); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestMistakesInTheConfiguration(t *testing.T) {
	for name, l := range map[string]Limits{
		"percent":        {MaxCPUPercent: ptr(0)},
		"category":       {AllowedCategories: []string{"games"}},
		"classification": {MaxClassification: "secret"},
		"day":            {Schedule: []Window{{[]string{"monday"}, "08:00", "16:00"}}},
		"time":           {Schedule: []Window{{[]string{"mon"}, "8", "16:00"}}},
		"no days":        {Schedule: []Window{{nil, "08:00", "16:00"}}},
	} {
		if l.Check() == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}
