package services

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

func newTestScheduler() *Scheduler {
	return &Scheduler{baselines: map[string][]int64{}, slowRuns: map[string][]bool{}}
}

func TestNeedsEndProbe(t *testing.T) {
	online := roundResult{result: CheckResult{Status: models.MonitorStatusOnline, StatusCode: 200}}
	httpError := roundResult{result: CheckResult{Status: models.MonitorStatusOffline, StatusCode: 503}}
	noAnswer := roundResult{result: CheckResult{Status: models.MonitorStatusOffline}}

	if needsEndProbe([]roundResult{online, httpError}) {
		t.Fatal("an HTTP error was answered by the site and needs no probe")
	}
	if !needsEndProbe([]roundResult{online, noAnswer}) {
		t.Fatal("a check without an answer needs the probe")
	}
}

func TestAssessEndOfRoundConnectivity(t *testing.T) {
	s := newTestScheduler()
	r := round{endErr: ErrNoConnectivity}
	if reason := s.assess(r); reason == "" {
		t.Fatal("a network lost during the round must make it suspect")
	}
}

func TestAssessLocalFailure(t *testing.T) {
	s := newTestScheduler()
	failed := CheckResult{Status: models.MonitorStatusOffline, Error: "x", localFailure: true}
	r := round{results: []roundResult{{monitor: models.Monitor{ID: "m"}, result: failed}}}
	if reason := s.assess(r); reason == "" {
		t.Fatal("a failure of the server's resources must make the round suspect")
	}
}

func TestIsLocalFailure(t *testing.T) {
	for _, err := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS} {
		if !isLocalFailure(errors.Join(errors.New("dial"), err)) {
			t.Fatalf("%v is a local failure", err)
		}
	}
	for _, err := range []error{syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.EHOSTUNREACH} {
		if isLocalFailure(err) {
			t.Fatalf("%v depends on the target", err)
		}
	}
}

func TestLastingSuspicion(t *testing.T) {
	s := newTestScheduler()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	if s.lastingSuspicion(start) {
		t.Fatal("the first suspect round is not lasting")
	}
	if s.lastingSuspicion(start.Add(adaptAfter - time.Minute)) {
		t.Fatal("a suspicion shorter than adaptAfter is not lasting")
	}
	if !s.lastingSuspicion(start.Add(adaptAfter)) {
		t.Fatal("a suspicion of adaptAfter is lasting")
	}

	// A trusted round starts the count again.
	s.trusted()
	if s.lastingSuspicion(start.Add(2 * adaptAfter)) {
		t.Fatal("the suspicion must restart after a trusted round")
	}
}
