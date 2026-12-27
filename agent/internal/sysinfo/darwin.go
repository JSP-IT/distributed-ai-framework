//go:build darwin

package sysinfo

import (
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

func deviceModel() string { m, _ := unix.Sysctl("hw.model"); return m }

func memoryLimit() (int, int, bool) { return 0, 0, false }

func gpus() ([]*nodev1.Gpu, string) {
	if runtime.GOARCH == "arm64" {
		return []*nodev1.Gpu{{Vendor: "Apple", Model: "Apple silicon GPU", UnifiedMemory: true}}, Available
	}
	return nil, Unsupported
}

func npus() ([]string, string) {
	if runtime.GOARCH == "arm64" {
		return []string{"Apple Neural Engine"}, Available
	}
	return nil, NotDetected
}

func temperature() *float64 { return nil }

var batteryRe = regexp.MustCompile(`(\d+)%;`)

func battery() (*float64, *bool) {
	out, ok := output("/usr/bin/pmset", "-g", "batt")
	if !ok {
		return nil, nil
	}
	m := batteryRe.FindStringSubmatch(out)
	if m == nil {
		return nil, nil
	}
	p, _ := strconv.ParseFloat(m[1], 64)
	return &p, ptr(strings.Contains(out, "'Battery Power'"))
}

var idleRe = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

// Idle is the time since the last use of the keyboard or the mouse.
func Idle() *time.Duration {
	out, ok := output("/usr/sbin/ioreg", "-c", "IOHIDSystem", "-d", "4")
	if !ok {
		return nil
	}
	m := idleRe.FindStringSubmatch(out)
	if m == nil {
		return nil
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return nil
	}
	return ptr(time.Duration(n))
}
