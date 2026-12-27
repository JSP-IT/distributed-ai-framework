//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

// Tests put a made-up tree here.
var root = "/"

func read(parts ...string) string {
	raw, err := os.ReadFile(filepath.Join(append([]string{root}, parts...)...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
}

func number(parts ...string) (float64, bool) {
	f, err := strconv.ParseFloat(read(parts...), 64)
	return f, err == nil
}

func glob(pattern string) []string {
	m, _ := filepath.Glob(filepath.Join(root, pattern))
	for i := range m {
		m[i], _ = filepath.Rel(root, m[i])
	}
	return m
}

func deviceModel() string {
	if m := read("proc/device-tree/model"); m != "" { // Raspberry Pi and other ARM boards
		return m
	}
	return read("sys/class/dmi/id/product_name")
}

// memoryLimit is the limit of a container and what is used of it. The kernel counts cached files in memory.current, but
// gives that memory back as soon as a program needs it, so it is not in use.
func memoryLimit() (limitMB, usedMB int, ok bool) {
	limit, ok1 := number("sys/fs/cgroup/memory.max")
	used, ok2 := number("sys/fs/cgroup/memory.current")
	for line := range strings.Lines(read("sys/fs/cgroup/memory.stat")) {
		if name, value, _ := strings.Cut(strings.TrimSpace(line), " "); name == "active_file" || name == "inactive_file" {
			cached, _ := strconv.ParseFloat(value, 64)
			used = max(0, used-cached)
		}
	}
	return int(limit / (1 << 20)), int(used / (1 << 20)), ok1 && ok2
}

func gpus() ([]*nodev1.Gpu, string) {
	list := nvidia()
	for _, card := range glob("sys/class/drm/card[0-9]*/device/mem_info_vram_total") {
		if b, ok := number(card); ok && read(filepath.Dir(card), "vendor") == "0x1002" {
			list = append(list, &nodev1.Gpu{Vendor: "AMD", Model: "AMD GPU " + read(filepath.Dir(card), "device"), MemoryMb: megabytes(uint64(min(max(0, b), 1<<62)))})
		}
	}
	if len(list) > 0 {
		return list, Available
	}
	return nil, NotDetected
}

func npus() ([]string, string) {
	var list []string
	for pattern, name := range map[string]string{"dev/accel/accel[0-9]*": "Linux accelerator", "dev/hailo[0-9]*": "Hailo", "dev/apex_[0-9]*": "Coral Edge TPU"} {
		for _, d := range glob(pattern) {
			list = append(list, name+" ("+filepath.Base(d)+")")
		}
	}
	if len(list) > 0 {
		return list, Available
	}
	return nil, NotDetected
}

func temperature() *float64 {
	var hottest *float64
	for _, z := range glob("sys/class/thermal/thermal_zone[0-9]*/temp") {
		// Some zones answer nonsense when the sensor is off.
		if t, ok := number(z); ok && t > 1000 && t < 150000 && (hottest == nil || t/1000 > *hottest) {
			hottest = ptr(t / 1000)
		}
	}
	return hottest
}

func battery() (percent *float64, onBattery *bool) {
	for _, dir := range glob("sys/class/power_supply/*") {
		if read(dir, "type") != "Battery" || read(dir, "scope") == "Device" { // a mouse has a battery too
			continue
		}
		if p, ok := number(dir, "capacity"); ok {
			percent = ptr(p)
		}
		if s := read(dir, "status"); s != "" && s != "Unknown" {
			onBattery = ptr(s == "Discharging")
		}
		if percent != nil {
			return percent, onBattery
		}
	}
	return nil, nil
}

// Idle tells how long nobody has used the computer: a desktop session through logind, and terminals by their files.
func Idle() *time.Duration {
	var shortest *time.Duration
	keep := func(d time.Duration) {
		if d = max(0, d); shortest == nil || d < *shortest {
			shortest = &d
		}
	}
	if out, ok := output("loginctl", "show-seat", "seat0", "--property=IdleHint", "--property=IdleSinceHint"); ok {
		if d, known := parseLogind(out, time.Now()); known {
			keep(d)
		}
	}
	for _, t := range append(glob("dev/pts/[0-9]*"), glob("dev/tty[1-9]")...) {
		var st unix.Stat_t
		if unix.Stat(filepath.Join(root, t), &st) == nil && st.Uid != 0 { // root's terminals are login prompts
			keep(time.Since(time.Unix(st.Atim.Unix())))
		}
	}
	return shortest
}

func parseLogind(out string, now time.Time) (time.Duration, bool) {
	idle, since := "", int64(0)
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "IdleHint":
			idle = v
		case "IdleSinceHint":
			since, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	switch {
	case idle == "no":
		return 0, true
	case idle == "yes" && since > 0:
		return now.Sub(time.UnixMicro(since)), true
	}
	return 0, false
}
