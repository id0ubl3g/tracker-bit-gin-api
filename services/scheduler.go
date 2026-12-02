package services

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/models"
)

const (
	MinCheckInterval     = 10 * time.Second
	maxConcurrentChecks  = 10
	schedulerListTimeout = 10 * time.Second
	schedulerSaveTimeout = 5 * time.Second
)

type Scheduler struct {
	monitors *MonitorService
	checker  *Checker
	checks   *CheckService
	interval time.Duration
}

func NewScheduler(monitors *MonitorService, checker *Checker, checks *CheckService, interval time.Duration) *Scheduler {
	if interval < MinCheckInterval {
		interval = MinCheckInterval
	}
	return &Scheduler{monitors: monitors, checker: checker, checks: checks, interval: interval}
}

func (s *Scheduler) Run(ctx context.Context) {
	log.Printf("verificação periódica ativa a cada %s", s.interval)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		s.runRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) runRound(ctx context.Context) {
	listCtx, cancel := context.WithTimeout(ctx, schedulerListTimeout)
	monitors, err := s.monitors.List(listCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("verificação periódica: %v", err)
		}
		return
	}

	slots := make(chan struct{}, maxConcurrentChecks)
	var wg sync.WaitGroup
	for _, monitor := range monitors {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case slots <- struct{}{}:
		}
		wg.Add(1)
		go func(monitor models.Monitor) {
			defer wg.Done()
			defer func() { <-slots }()
			s.checkOne(ctx, monitor)
		}(monitor)
	}
	wg.Wait()
}

func (s *Scheduler) checkOne(ctx context.Context, monitor models.Monitor) {
	result := s.checker.Check(ctx, monitor)
	if ctx.Err() != nil {
		return
	}

	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerSaveTimeout)
	defer cancel()

	found, err := s.monitors.ApplyResult(saveCtx, monitor.ID, result)
	if err != nil {
		log.Printf("verificação periódica de %s: %v", monitor.ID, err)
		return
	}
	if !found {
		return
	}
	if err := s.checks.Record(saveCtx, monitor.ID, result); err != nil {
		log.Printf("verificação periódica de %s: %v", monitor.ID, err)
	}
}
