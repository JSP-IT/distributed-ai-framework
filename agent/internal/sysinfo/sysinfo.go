// Package sysinfo measures the machine. What a platform cannot tell is reported as unknown, never guessed.
//
// Some values come from programs of the operating system (nvidia-smi, loginctl, pmset). They are called by a fixed name
// with fixed arguments, without a shell, and nothing from the controller ever reaches them.
package sysinfo

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

// How a capability was looked for.
const (
	Available   = "available"
	NotDetected = "not_detected"
	Unsupported = "unsupported" // this platform has no way to tell
)

func ptr[T any](v T) *T { return &v }

// output runs a program of the operating system for at most three seconds.
func output(name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return out.String(), true
}

// Static collects what does not change while the agent runs.
func Static(dataDir string) *nodev1.Capabilities {
	c := &nodev1.Capabilities{
		Os:  &nodev1.OperatingSystem{Family: runtime.GOOS},
		Cpu: &nodev1.Cpu{Arch: runtime.GOARCH, LogicalCores: uint32(runtime.GOMAXPROCS(0))}, // respects a container's limit
	}
	if h, err := host.Info(); err == nil {
		c.Os.Name, c.Os.Version, c.Os.Kernel = h.Platform, h.PlatformVersion, h.KernelVersion
	}
	if info, err := cpu.Info(); err == nil && len(info) > 0 {
		c.Cpu.Model = strings.TrimSpace(info[0].ModelName)
	}
	total, _, _ := memory()
	c.MemoryTotalMb = clamp(total)
	if d, err := disk.Usage(dataDir); err == nil {
		c.StorageTotalMb = megabytes(d.Total)
	}
	c.DeviceModel = deviceModel()
	c.Gpus, c.GpuDetection = gpus()
	c.Npus, c.NpuDetection = npus()
	c.Sensors = []string{}
	if percent, on := battery(); percent != nil || on != nil {
		c.Sensors = append(c.Sensors, "battery")
	}
	if temperature() != nil {
		c.Sensors = append(c.Sensors, "thermal")
	}
	if Idle() != nil {
		c.Sensors = append(c.Sensors, "idle")
	}
	return c
}

// memory gives the total, the available and the used memory in megabytes, within a container's limit.
func memory() (total, available, used int) {
	m, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, 0
	}
	total, available, used = int(m.Total>>20), int(m.Available>>20), int(m.Used>>20)
	if limit, inUse, ok := memoryLimit(); ok && limit < total {
		total, used = limit, inUse
		available = min(available, max(0, limit-inUse))
	}
	return total, available, used
}

// Sample is one measurement.
type Sample struct {
	CPUPercent                    float64
	MemoryAvailableMB, MemoryUsed int
	StorageMB                     int
	TemperatureC                  *float64
	BatteryPercent                *float64
	OnBattery                     *bool
	// BatteryUnknown: the owner named a battery file, but it has no fresh reading.
	BatteryUnknown  bool
	Idle            *time.Duration
	GPUPercent      float64
	GPUMemoryUsedMB uint32
}

// Sampler measures again and again.
type Sampler struct {
	DataDir     string
	BatteryFile string
	HasNvidia   bool
	cpu         float64
	started     bool
}

// Take measures now. The processor's value is a moving average, so that one short peak does not refuse work.
func (s *Sampler) Take() Sample {
	var r Sample
	if p, err := cpu.Percent(0, false); err == nil && len(p) == 1 {
		if s.started {
			s.cpu = 0.6*s.cpu + 0.4*p[0]
		} else if s.started = true; p[0] <= 100 {
			s.cpu = p[0]
		}
	}
	r.CPUPercent = min(100, max(0, s.cpu))
	_, r.MemoryAvailableMB, r.MemoryUsed = memory()
	if d, err := disk.Usage(s.DataDir); err == nil {
		r.StorageMB = int(d.Free >> 20)
	}
	r.TemperatureC = temperature()
	r.BatteryPercent, r.OnBattery = battery()
	if s.BatteryFile != "" {
		p, on := batteryFromFile(s.BatteryFile, time.Now())
		if r.BatteryUnknown = p == nil; !r.BatteryUnknown {
			r.BatteryPercent, r.OnBattery = p, on
		}
	}
	r.Idle = Idle()
	if s.HasNvidia {
		r.GPUPercent, r.GPUMemoryUsedMB = nvidiaUse()
	}
	return r
}

// batteryFromFile reads what another program has measured, for example battery_monitor.py --json of the Handlet tools:
// {"percent": 81.5, "voltage": 3.9, "current_ma": -420, "status": "Discharging"}. An old file tells nothing.
func batteryFromFile(path string, now time.Time) (*float64, *bool) {
	info, err := os.Stat(path)
	if err != nil || now.Sub(info.ModTime()) > 5*time.Minute || info.Size() > 64<<10 {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var b struct {
		Percent *float64 `json:"percent"`
		Status  *string  `json:"status"`
	}
	if json.Unmarshal(raw, &b) != nil {
		return nil, nil
	}
	if b.Status == nil {
		// Some fuel gauges do not tell whether the battery charges. What is not known to charge is on battery.
		return b.Percent, ptr(true)
	}
	return b.Percent, ptr(strings.EqualFold(*b.Status, "discharging"))
}

// parseMB reads a whole number of megabytes. What cannot be one, such as "[N/A]", is 0: unknown.
func parseMB(text string) uint32 {
	n, err := strconv.ParseUint(strings.TrimSpace(text), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// clamp and megabytes keep a strange reading within what the report can hold.
func clamp(n int) uint32 { return uint32(min(max(0, int64(n)), math.MaxUint32)) }

func megabytes(bytes uint64) uint32 { return uint32(min(bytes>>20, math.MaxUint32)) }

func nvidia() []*nodev1.Gpu {
	out, ok := output("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")
	if !ok {
		return nil
	}
	return parseNvidia(out)
}

func parseNvidia(out string) []*nodev1.Gpu {
	var list []*nodev1.Gpu
	for line := range strings.Lines(out) {
		name, memory, ok := strings.Cut(strings.TrimSpace(line), ",")
		if !ok {
			continue
		}
		mb := parseMB(memory)
		list = append(list, &nodev1.Gpu{Vendor: "NVIDIA", Model: strings.TrimSpace(name), MemoryMb: mb, UnifiedMemory: mb == 0})
	}
	return list
}

func nvidiaUse() (percent float64, usedMB uint32) {
	out, ok := output("nvidia-smi", "--query-gpu=utilization.gpu,memory.used", "--format=csv,noheader,nounits")
	if !ok {
		return 0, 0
	}
	return parseNvidiaUse(out)
}

func parseNvidiaUse(out string) (percent float64, usedMB uint32) {
	n, total := 0, uint64(0)
	for line := range strings.Lines(out) {
		p, m, ok := strings.Cut(strings.TrimSpace(line), ",")
		if !ok {
			continue
		}
		f, _ := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			f = 0
		}
		percent, total, n = percent+min(100, max(0, f)), total+uint64(parseMB(m)), n+1
	}
	return percent / float64(max(1, n)), uint32(min(total, math.MaxUint32))
}

// HasNvidia tells whether the use of the GPU can be measured.
func HasNvidia(c *nodev1.Capabilities) bool {
	return slices.ContainsFunc(c.GetGpus(), func(g *nodev1.Gpu) bool { return g.GetVendor() == "NVIDIA" })
}
