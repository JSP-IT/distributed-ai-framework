//go:build unix

package local

import (
	"os"
	"syscall"
)

// keepOwner gives a file that root writes to the owner of the folder. Without it the service, which has its own user,
// could not read what "sudo daf-agent resume" wrote.
func keepOwner(dir string, f *os.File) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || s.Uid == 0 {
		return nil
	}
	return f.Chown(int(s.Uid), int(s.Gid))
}
