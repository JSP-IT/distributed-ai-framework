//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// tree makes files that look like the ones of another machine.
func tree(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := root
	root = dir
	t.Cleanup(func() { root = old })
}

func TestRaspberryPiWithBattery(t *testing.T) {
	tree(t, map[string]string{
		"proc/device-tree/model":                    "Raspberry Pi 4 Model B Rev 1.5\x00",
		"sys/class/thermal/thermal_zone0/temp":      "61332\n",
		"sys/class/thermal/thermal_zone1/temp":      "-274000\n",
		"sys/class/power_supply/battery/type":       "Battery\n",
		"sys/class/power_supply/battery/capacity":   "73\n",
		"sys/class/power_supply/battery/status":     "Discharging\n",
		"sys/class/power_supply/mouse/type":         "Battery\n",
		"sys/class/power_supply/mouse/scope":        "Device\n",
		"sys/class/power_supply/mouse/capacity":     "5\n",
		"sys/class/power_supply/usb-charger/type":   "USB\n",
		"sys/class/power_supply/usb-charger/online": "0\n",
		"dev/hailo0": "",
	})
	if m := deviceModel(); m != "Raspberry Pi 4 Model B Rev 1.5" {
		t.Fatalf("%q", m)
	}
	if c := temperature(); c == nil || *c != 61.332 {
		t.Fatalf("%v", c)
	}
	p, on := battery()
	if p == nil || *p != 73 || on == nil || !*on {
		t.Fatalf("%v %v", p, on)
	}
	if n, how := npus(); how != Available || len(n) != 1 || n[0] != "Hailo (hailo0)" {
		t.Fatalf("%v %s", n, how)
	}
}

func TestServerWithoutSensors(t *testing.T) {
	tree(t, map[string]string{"sys/class/dmi/id/product_name": "Server\n"})
	p, on := battery()
	if temperature() != nil || p != nil || on != nil || deviceModel() != "Server" {
		t.Fatal("nothing must be made up")
	}
	if n, how := npus(); n != nil || how != NotDetected {
		t.Fatal(n, how)
	}
	if _, _, ok := memoryLimit(); ok {
		t.Fatal("no container, no limit")
	}
}

func TestContainerAndAMD(t *testing.T) {
	tree(t, map[string]string{
		"sys/fs/cgroup/memory.max": "536870912\n", "sys/fs/cgroup/memory.current": "419430400\n",
		"sys/fs/cgroup/memory.stat":                      "anon 94371840\nfile 325058560\nshmem 10485760\ninactive_anon 0\nactive_anon 94371840\ninactive_file 209715200\nactive_file 104857600\n",
		"sys/class/drm/card1/device/mem_info_vram_total": "17163091968\n", "sys/class/drm/card1/device/vendor": "0x1002\n", "sys/class/drm/card1/device/device": "0x73bf\n",
	})
	if l, u, ok := memoryLimit(); !ok || l != 512 || u != 100 {
		t.Fatal(l, u, ok)
	}
	if g, how := gpus(); how != Available || g[len(g)-1].Vendor != "AMD" || g[len(g)-1].MemoryMb != 16368 {
		t.Fatal(g, how)
	}
}

func TestStrangeNumbersAreUnknownOrBounded(t *testing.T) {
	for text, want := range map[string]uint32{" 12282 ": 12282, "4294967295": 4294967295, "4294967296": 0, "-1": 0, "[N/A]": 0, "": 0, "1e3": 0} {
		if g := parseNvidia("GPU, " + text + "\n"); g[0].MemoryMb != want || g[0].UnifiedMemory != (want == 0) {
			t.Errorf("%q gave %v", text, g[0])
		}
	}
	if p, mb := parseNvidiaUse("50, 100\nNaN, 4294967295\n[N/A], -5\n"); p != 50.0/3 || mb != 4294967295 {
		t.Error(p, mb)
	}
	if clamp(-1) != 0 || clamp(1<<40) != 4294967295 || megabytes(1<<63) != 4294967295 || megabytes(5<<20) != 5 {
		t.Error("the report's numbers must stay within their range")
	}
}

func TestParsers(t *testing.T) {
	now := time.UnixMicro(1_000_000_000)
	if d, ok := parseLogind("IdleHint=yes\nIdleSinceHint=400000000\n", now); !ok || d != 10*time.Minute {
		t.Fatal(d, ok)
	}
	if d, ok := parseLogind("IdleHint=no\nIdleSinceHint=0\n", now); !ok || d != 0 {
		t.Fatal(d, ok)
	}
	if _, ok := parseLogind("", now); ok {
		t.Fatal("an empty answer tells nothing")
	}
	g := parseNvidia("NVIDIA GeForce RTX 4070, 12282\nNVIDIA Tegra, [N/A]\n")
	if len(g) != 2 || g[0].MemoryMb != 12282 || g[1].MemoryMb != 0 || !g[1].UnifiedMemory {
		t.Fatal(g)
	}
}

func TestBatteryFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "battery.json")
	// The form of battery_monitor.py --json in JSP-IT/handlet-computer.
	if err := os.WriteFile(f, []byte(`{"percent": 41.5, "voltage": 3.71, "current_ma": 420.0, "status": "Discharging"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, on := batteryFromFile(f, time.Now()); p == nil || *p != 41.5 || on == nil || !*on {
		t.Fatal(p, on)
	}
	if p, on := batteryFromFile(f, time.Now().Add(time.Hour)); p != nil || on != nil {
		t.Fatal("an old measurement tells nothing")
	}
	if err := os.WriteFile(f, []byte(`{"percent": 35, "voltage": 3.68, "current_ma": null, "status": null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, on := batteryFromFile(f, time.Now()); p == nil || *p != 35 || on == nil || !*on {
		t.Fatal("what is not known to charge must count as on battery", p, on)
	}
	if r := (&Sampler{DataDir: t.TempDir(), BatteryFile: f}).Take(); r.BatteryUnknown || r.BatteryPercent == nil {
		t.Fatalf("%+v", r)
	}
	if r := (&Sampler{DataDir: t.TempDir(), BatteryFile: f + ".missing"}).Take(); !r.BatteryUnknown {
		t.Fatal("a missing file went unnoticed")
	}
}

func TestThisMachine(t *testing.T) {
	c := Static(t.TempDir())
	if c.GetMemoryTotalMb() == 0 || c.GetCpu().GetLogicalCores() == 0 || c.GetOs().GetFamily() != "linux" {
		t.Fatalf("%+v", c)
	}
	s := &Sampler{DataDir: t.TempDir()}
	if r := s.Take(); r.MemoryAvailableMB == 0 || r.StorageMB == 0 || r.CPUPercent < 0 || r.CPUPercent > 100 {
		t.Fatalf("%+v", r)
	}
}
