//go:build windows

package runner

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isolate(cmd *exec.Cmd, namespace bool) bool {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.BELOW_NORMAL_PRIORITY_CLASS}
	return !namespace
}

func kill(cmd *exec.Cmd) error { return cmd.Process.Kill() }

// counters is PROCESS_MEMORY_COUNTERS of the Windows API.
type counters struct {
	size, pageFaults                                                                     uint32
	peakWorkingSet, workingSet, peakPaged, paged, peakNonPaged, nonPaged, file, peakFile uintptr
}

var memoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// currentPeak is the most memory that the running process has had, in bytes. Windows keeps the number.
func currentPeak(pid int32) uint64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var c counters
	c.size = uint32(unsafe.Sizeof(c))
	if ok, _, _ := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)); ok == 0 {
		return 0
	}
	return uint64(c.peakWorkingSet)
}

func finalPeak(*os.ProcessState) uint64 { return 0 }

func restrict() error { return nil }
