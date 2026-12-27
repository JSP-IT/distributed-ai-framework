package core

import (
	"slices"
	"testing"
)

func TestChangesAreCollected(t *testing.T) {
	var e Engine
	s, stop := e.Subscribe()
	e.Publish("jobs", "queue")
	<-s.Ready
	e.Publish("jobs") // while the reader is on its way
	if got := s.Take(); !slices.Equal(got, []string{"jobs", "queue"}) {
		t.Fatal(got)
	}
	<-s.Ready
	if got := s.Take(); len(got) != 0 {
		t.Fatal("they were taken already", got)
	}
	stop()
	e.Publish("nodes")
	if got := s.Take(); len(got) != 0 {
		t.Fatal("still listening", got)
	}
}
