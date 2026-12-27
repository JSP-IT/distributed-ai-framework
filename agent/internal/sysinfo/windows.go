//go:build windows

package sysinfo

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	nodev1 "github.com/JSP-IT/distributed-ai-framework/api/gen/daf/node/v1"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	user32               = windows.NewLazySystemDLL("user32.dll")
	getSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	getTickCount64       = kernel32.NewProc("GetTickCount64")
	getLastInputInfo     = user32.NewProc("GetLastInputInfo")
)

func deviceModel() string { return "" }

func memoryLimit() (int, int, bool) { return 0, 0, false }

func gpus() ([]*nodev1.Gpu, string) {
	if list := nvidia(); len(list) > 0 {
		return list, Available
	}
	return nil, NotDetected
}

func npus() ([]string, string) { return nil, Unsupported }

func temperature() *float64 { return nil }

func battery() (*float64, *bool) {
	var s struct {
		ACLineStatus, BatteryFlag, BatteryLifePercent, SystemStatusFlag byte
		BatteryLifeTime, BatteryFullLifeTime                            uint32
	}
	if r, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s))); r == 0 || s.BatteryFlag&128 != 0 || s.BatteryFlag == 255 {
		return nil, nil
	}
	var percent *float64
	if s.BatteryLifePercent <= 100 {
		percent = ptr(float64(s.BatteryLifePercent))
	}
	if s.ACLineStatus > 1 {
		return percent, nil
	}
	return percent, ptr(s.ACLineStatus == 0)
}

// Idle works when the agent runs in the user's session. A Windows service has no session, so there it is unknown.
func Idle() *time.Duration {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 {
		return nil
	}
	info := struct{ size, time uint32 }{size: 8}
	if r, _, _ := getLastInputInfo.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		return nil
	}
	now, _, _ := getTickCount64.Call()
	return ptr(time.Duration(uint32(now)-info.time) * time.Millisecond)
}
