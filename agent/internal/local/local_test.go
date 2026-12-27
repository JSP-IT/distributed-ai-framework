package local

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheOwnersSwitches(t *testing.T) {
	d := Dir(t.TempDir())
	if c := d.LoadControl(); c.Paused || c.Stopped {
		t.Fatalf("a new node: %+v", c)
	}
	if err := d.SaveControl(Control{Paused: true}); err != nil {
		t.Fatal(err)
	}
	if c := d.LoadControl(); !c.Paused || c.Stopped {
		t.Fatalf("%+v", c)
	}
}

func TestAnUnreadableSwitchIsAStop(t *testing.T) {
	d := Dir(t.TempDir())
	if err := os.WriteFile(filepath.Join(string(d), "control.json"), []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !d.LoadControl().Stopped {
		t.Fatal("a broken file must stop the work")
	}
}

func TestAnUnfinishedEnrollmentSurvivesARestart(t *testing.T) {
	d := Dir(t.TempDir())
	if e, err := d.LoadEnrollment(); e != nil || err != nil {
		t.Fatal(e, err)
	}
	if err := d.SaveEnrollment(&Enrollment{ID: "a", Fingerprint: "b"}); err != nil {
		t.Fatal(err)
	}
	if e, err := d.LoadEnrollment(); err != nil || e.ID != "a" {
		t.Fatal(e, err)
	}
	if err := d.Forget(); err != nil {
		t.Fatal(err)
	}
	if e, err := d.LoadEnrollment(); e != nil || err != nil {
		t.Fatal(e, err)
	}
}
