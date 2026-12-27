// Package limits decides when and what a node may work. The device owner's limits always win: a value of the controller
// can only make them stricter. Everything here is a pure function, so every rule can be tested alone.
package limits

import (
	"fmt"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
	"github.com/JSP-IT/distributed-ai-framework/scheduler"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

// Window is a time when the node may work, in local time. A window whose end is before its beginning goes over midnight.
type Window struct {
	Days []string `yaml:"days"`
	From string   `yaml:"from"`
	To   string   `yaml:"to"`
}

// Limits are the owner's limits in the configuration file. A missing value gets the default.
type Limits struct {
	MaxCPUPercent      *int     `yaml:"maxCpuPercent"`
	MaxMemoryMB        *int     `yaml:"maxMemoryMb"`
	MaxConcurrentTasks *int     `yaml:"maxConcurrentTasks"`
	AllowGPU           bool     `yaml:"allowGpu"`
	IdleOnly           bool     `yaml:"idleOnly"`
	IdleMinutes        *int     `yaml:"idleMinutes"`
	AllowOnBattery     bool     `yaml:"allowOnBattery"`
	MinBatteryPercent  *int     `yaml:"minBatteryPercent"`
	MaxTemperatureC    *int     `yaml:"maxTemperatureC"`
	MaxNetworkMBPerDay int      `yaml:"maxNetworkMbPerDay"`
	AllowedCategories  []string `yaml:"allowedCategories"`
	MaxClassification  string   `yaml:"maxClassification"`
	Schedule           []Window `yaml:"schedule"`
}

// Effective is the result of the owner's limits, the controller's policy and the machine's size.
type Effective struct {
	MaxCPUPercent      int
	MaxMemoryMB        int
	MaxConcurrentTasks int
	AllowGPU           bool
	IdleOnly           bool
	IdleFor            time.Duration
	AllowOnBattery     bool
	MinBatteryPercent  int
	MaxTemperatureC    int // 0: no limit
	MaxNetworkMBPerDay int // 0: no limit
	AllowedCategories  []string
	MaxClassification  string
	schedules          [][]Window // every one of them must be open
	policyPaused       bool
	policyStop         bool
}

var days = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} // as time.Weekday

func minutes(clock string) (int, error) {
	t, err := time.Parse("15:04", clock)
	return t.Hour()*60 + t.Minute(), err
}

// Check finds mistakes in the owner's configuration.
func (l *Limits) Check() error {
	in := func(name string, v *int, low, high int) error {
		if v != nil && (*v < low || *v > high) {
			return fmt.Errorf("limits.%s must be from %d to %d", name, low, high)
		}
		return nil
	}
	for _, err := range []error{
		in("maxCpuPercent", l.MaxCPUPercent, 1, 100), in("maxMemoryMb", l.MaxMemoryMB, 16, 1<<24), in("maxConcurrentTasks", l.MaxConcurrentTasks, 0, 256),
		in("idleMinutes", l.IdleMinutes, 1, 1440), in("minBatteryPercent", l.MinBatteryPercent, 0, 100), in("maxTemperatureC", l.MaxTemperatureC, 0, 120),
		in("maxNetworkMbPerDay", &l.MaxNetworkMBPerDay, 0, 1<<30),
	} {
		if err != nil {
			return err
		}
	}
	for _, c := range l.AllowedCategories {
		if !slices.Contains(workloads.Categories, c) {
			return fmt.Errorf("limits.allowedCategories: unknown category %q (use %s)", c, strings.Join(workloads.Categories, ", "))
		}
	}
	if l.MaxClassification != "" && !scheduler.ValidClassification(l.MaxClassification) {
		return fmt.Errorf("limits.maxClassification must be one of %s", strings.Join(scheduler.Classifications(), ", "))
	}
	for _, w := range l.Schedule {
		from, err1 := minutes(w.From)
		to, err2 := minutes(w.To)
		if err1 != nil || err2 != nil || from == to || len(w.Days) == 0 {
			return fmt.Errorf(`limits.schedule: a window needs days and two different times such as "18:00" and "07:00"`)
		}
		for _, d := range w.Days {
			if !slices.Contains(days, d) {
				return fmt.Errorf("limits.schedule: unknown day %q (use mon, tue, …)", d)
			}
		}
	}
	return nil
}

func or(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}

func stricter(have int, policy *uint32) int {
	if policy == nil {
		return have
	}
	return min(have, int(*policy))
}

// strictest is for limits where 0 means that there is none.
func strictest(have int, policy *uint32) int {
	if policy == nil || *policy == 0 {
		return have
	}
	if have == 0 {
		return int(*policy)
	}
	return min(have, int(*policy))
}

// Machine is what the defaults depend on.
type Machine struct {
	MemoryMB int
	Cores    int
	Mode     string // standard, lightweight, monitor
}

// Combine takes the stricter value of every limit.
func Combine(l *Limits, p *nodev1.NodePolicy, m Machine) Effective {
	tasks := min(4, max(1, m.Cores/2))
	if m.Mode == "lightweight" {
		tasks = 1
	}
	e := Effective{
		MaxCPUPercent: stricter(or(l.MaxCPUPercent, 80), p.MaxCpuPercent), MaxMemoryMB: stricter(min(or(l.MaxMemoryMB, m.MemoryMB/2), m.MemoryMB), p.MaxMemoryMb),
		MaxConcurrentTasks: stricter(or(l.MaxConcurrentTasks, tasks), p.MaxConcurrentTasks), AllowGPU: l.AllowGPU && (p.AllowGpu == nil || *p.AllowGpu),
		IdleOnly: l.IdleOnly || p.GetIdleOnly(), IdleFor: time.Duration(or(l.IdleMinutes, 10)) * time.Minute,
		AllowOnBattery: l.AllowOnBattery && (p.AllowOnBattery == nil || *p.AllowOnBattery), MinBatteryPercent: max(or(l.MinBatteryPercent, 30), int(p.GetMinBatteryPercent())),
		MaxTemperatureC: strictest(or(l.MaxTemperatureC, 85), p.MaxTemperatureC), MaxNetworkMBPerDay: strictest(l.MaxNetworkMBPerDay, p.MaxNetworkMbPerDay),
		AllowedCategories: slices.Clone(l.AllowedCategories), MaxClassification: l.MaxClassification,
		policyPaused: p.GetPaused(), policyStop: p.GetEmergencyStop(),
	}
	if m.Mode == "monitor" {
		e.MaxConcurrentTasks = 0
	}
	if len(e.AllowedCategories) == 0 {
		e.AllowedCategories = slices.Clone(workloads.Categories)
	}
	if len(p.GetAllowedCategories()) > 0 {
		e.AllowedCategories = slices.DeleteFunc(e.AllowedCategories, func(c string) bool { return !slices.Contains(p.GetAllowedCategories(), c) })
	}
	if e.MaxClassification == "" {
		e.MaxClassification = "internal"
	}
	if c := p.GetMaxClassification(); c != "" && !scheduler.Permits(c, e.MaxClassification) {
		e.MaxClassification = c // the policy is lower; an unknown word permits nothing
	}
	if len(l.Schedule) > 0 {
		e.schedules = append(e.schedules, l.Schedule)
	}
	if len(p.GetSchedule()) > 0 {
		var w []Window
		for _, s := range p.GetSchedule() {
			w = append(w, Window{s.GetDays(), s.GetFrom(), s.GetTo()})
		}
		e.schedules = append(e.schedules, w)
	}
	return e
}

// Open tells whether the time is inside one of the windows. The time must be in the node's own time zone.
func Open(windows []Window, now time.Time) bool {
	at := now.Hour()*60 + now.Minute()
	today, yesterday := days[now.Weekday()], days[(now.Weekday()+6)%7]
	for _, w := range windows {
		from, err1 := minutes(w.From)
		to, err2 := minutes(w.To)
		if err1 != nil || err2 != nil {
			continue
		}
		if from < to {
			if slices.Contains(w.Days, today) && at >= from && at < to {
				return true
			}
			continue
		}
		if (slices.Contains(w.Days, today) && at >= from) || (slices.Contains(w.Days, yesterday) && at < to) {
			return true
		}
	}
	return false
}

// State is what the machine is doing now. A nil value cannot be measured on this machine.
type State struct {
	Now               time.Time
	CPUPercent        float64
	MemoryAvailableMB int
	StorageMB         int
	Idle              *time.Duration
	OnBattery         *bool
	BatteryPercent    *float64
	BatteryUnknown    bool // there is a battery, but its measurement does not work
	TemperatureC      *float64
	NetworkMBToday    float64
	Paused            bool // by the owner
	Stopped           bool // by the owner's emergency stop
}

// Reasons why the node does not take new tasks. The console has a text for each.
const (
	LocalStop     = "local_emergency_stop"
	LocalPause    = "local_paused"
	PolicyStop    = "controller_emergency_stop"
	PolicyPause   = "controller_paused"
	MonitorOnly   = "no_task_slots"
	OutsideHours  = "outside_schedule"
	NotIdle       = "not_idle"
	IdleUnknown   = "idle_unknown"
	OnBattery     = "on_battery"
	BatteryLow    = "battery_low"
	NoBatteryData = "battery_unknown"
	TooHot        = "too_hot"
	CPUBusy       = "cpu_busy"
	MemoryLow     = "memory_low"
	StorageLow    = "storage_low"
	NetworkUsedUp = "network_limit"
)

const (
	minMemoryMB  = 64
	minStorageMB = 200
)

// Refusals lists every reason why the node takes no new tasks now. Empty means that it does.
func (e *Effective) Refusals(s State) []string {
	r := []string{}
	add := func(when bool, reason string) {
		if when {
			r = append(r, reason)
		}
	}
	add(s.Stopped, LocalStop)
	add(s.Paused, LocalPause)
	add(e.policyStop, PolicyStop)
	add(e.policyPaused, PolicyPause)
	add(e.MaxConcurrentTasks == 0, MonitorOnly)
	for _, w := range e.schedules {
		if !Open(w, s.Now) {
			r = append(r, OutsideHours)
			break
		}
	}
	if e.IdleOnly {
		// When nobody can tell whether the computer is in use, it is taken to be.
		add(s.Idle == nil, IdleUnknown)
		add(s.Idle != nil && *s.Idle < e.IdleFor, NotIdle)
	}
	add(s.BatteryUnknown, NoBatteryData)
	if s.OnBattery != nil && *s.OnBattery {
		add(!e.AllowOnBattery, OnBattery)
		add(e.AllowOnBattery && s.BatteryPercent != nil && *s.BatteryPercent < float64(e.MinBatteryPercent), BatteryLow)
	}
	add(e.MaxTemperatureC > 0 && s.TemperatureC != nil && *s.TemperatureC >= float64(e.MaxTemperatureC), TooHot)
	add(s.CPUPercent >= float64(e.MaxCPUPercent) && e.MaxCPUPercent < 100, CPUBusy)
	add(s.MemoryAvailableMB < minMemoryMB, MemoryLow)
	add(s.StorageMB < minStorageMB, StorageLow)
	add(e.MaxNetworkMBPerDay > 0 && s.NetworkMBToday >= float64(e.MaxNetworkMBPerDay), NetworkUsedUp)
	return r
}

// StopNow tells whether running tasks must end too.
func (e *Effective) StopNow(s State) bool { return s.Stopped || e.policyStop }

// Task is what the limits need to know of a task.
type Task struct {
	Category       string
	Classification string
	MemoryMB       int
	NeedsGPU       bool
}

// RefuseTask gives the reason why the node cannot take this task beside the running ones, or "".
func (e *Effective) RefuseTask(t Task, running, usedMB int) string {
	switch {
	case !slices.Contains(e.AllowedCategories, t.Category):
		return "category_not_allowed"
	case !scheduler.Permits(e.MaxClassification, t.Classification):
		return "classification_too_high"
	case t.NeedsGPU && !e.AllowGPU:
		return "no_gpu"
	case running >= e.MaxConcurrentTasks:
		return "node_full"
	case usedMB+t.MemoryMB > e.MaxMemoryMB:
		return "not_enough_memory"
	}
	return ""
}

func describe(schedules [][]Window) string {
	var all []string
	for _, s := range schedules {
		var one []string
		for _, w := range s {
			one = append(one, strings.Join(w.Days, ",")+" "+w.From+"-"+w.To)
		}
		all = append(all, strings.Join(one, "; "))
	}
	return strings.Join(all, " & ")
}

// Proto is the report to the controller.
func (e *Effective) Proto() *nodev1.EffectiveLimits {
	return &nodev1.EffectiveLimits{
		MaxCpuPercent: uint32(e.MaxCPUPercent), MaxMemoryMb: uint32(e.MaxMemoryMB), MaxConcurrentTasks: uint32(e.MaxConcurrentTasks), AllowGpu: e.AllowGPU,
		IdleOnly: e.IdleOnly, AllowOnBattery: e.AllowOnBattery, MinBatteryPercent: uint32(e.MinBatteryPercent), MaxTemperatureC: uint32(e.MaxTemperatureC),
		MaxNetworkMbPerDay: uint32(e.MaxNetworkMBPerDay), AllowedCategories: e.AllowedCategories, MaxClassification: e.MaxClassification, Schedule: describe(e.schedules),
	}
}
