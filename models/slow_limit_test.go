package models

import (
	"testing"
	"time"
)

func TestAutoSlowAfter(t *testing.T) {
	ms := time.Millisecond
	cases := []struct{ normal, want time.Duration }{
		{25 * ms, 325 * ms},   // fast site: +300 ms wins
		{188 * ms, 564 * ms},  // 3x wins
		{900 * ms, 1500 * ms}, // never above the default
	}
	for _, c := range cases {
		if got := AutoSlowAfter(c.normal); got != c.want {
			t.Errorf("AutoSlowAfter(%v) = %v, want %v", c.normal, got, c.want)
		}
	}
}

func TestLearningSlowAfter(t *testing.T) {
	ms := time.Millisecond
	normal := 25 * ms // full limit 325 ms
	cases := []struct {
		history, want time.Duration
	}{
		{0, 1500 * ms},
		{LearningPeriod / 2, 912*ms + 500*time.Microsecond},
		{LearningPeriod, 325 * ms},
		{2 * LearningPeriod, 325 * ms},
	}
	for _, c := range cases {
		if got := LearningSlowAfter(normal, c.history); got != c.want {
			t.Errorf("LearningSlowAfter(%v, %v) = %v, want %v", normal, c.history, got, c.want)
		}
	}
}
