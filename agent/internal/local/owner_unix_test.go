//go:build unix

package local

import (
	"os"
	"syscall"
	"testing"
)

// Needs root: go test -c ./agent/internal/local && sudo ./local.test
func TestFilesThatRootWritesBelongToTheService(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give files away")
	}
	d := Dir(t.TempDir())
	if err := os.Chown(string(d), 1234, 1235); err != nil {
		t.Fatal(err)
	}
	if err := d.SaveControl(Control{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(d.path("control.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s := info.Sys().(*syscall.Stat_t); s.Uid != 1234 || s.Gid != 1235 || info.Mode().Perm() != 0o600 {
		t.Fatalf("%d:%d %s", s.Uid, s.Gid, info.Mode())
	}
}
