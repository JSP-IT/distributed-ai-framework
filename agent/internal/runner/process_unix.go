//go:build unix && !linux

package runner

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func isolate(cmd *exec.Cmd, namespace bool) bool {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return !namespace // there are no network namespaces
}

func kill(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// currentPeak is not available here; finalPeak tells it when the process has ended.
func currentPeak(int32) uint64 { return 0 }

// finalPeak is the most memory that the ended process had, in bytes.
func finalPeak(s *os.ProcessState) uint64 {
	if s == nil {
		return 0
	}
	u, ok := s.SysUsage().(*syscall.Rusage)
	if !ok || u.Maxrss < 0 {
		return 0
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" { // the others count in kilobytes
		return uint64(u.Maxrss)
	}
	return uint64(u.Maxrss) << 10
}

func restrict() error {
	for _, resource := range []int{unix.RLIMIT_FSIZE, unix.RLIMIT_CORE} {
		if err := unix.Setrlimit(resource, &unix.Rlimit{}); err != nil {
			return err
		}
	}
	return nil
}
