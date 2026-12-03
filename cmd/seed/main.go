// Command seed fills a separate database with monitors and days of made-up
// checks, to see the dashboard with a long history right away. It refuses any
// database whose name does not contain "mock", and it erases that database
// first, so it never touches the real data.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/id0ubl3g/tracker-bit-gin-api/config"
	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"github.com/id0ubl3g/tracker-bit-gin-api/services"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	checkEvery = time.Minute
	batchSize  = 5000
)

// scenario returns the check of a monitor at a given time.
type scenario func(at time.Time, rng *rand.Rand) sample

type sample struct {
	ms     int64
	fail   string
	status int
}

type mockMonitor struct {
	name      string
	url       string
	kind      models.MonitorType
	slowAfter int64
	network   int64
	// host and dns are the providers the checks would find: where the site
	// is hosted and who answers the DNS of its domain.
	host   string
	dns    string
	behave scenario
}

// normalOf is the median response time of a monitor over its history, read
// by replaying its scenario with the same random numbers as the seed.
func normalOf(mock mockMonitor, seed uint64, from, now time.Time, paused []models.Pause) int64 {
	rng := rand.New(rand.NewPCG(seed, 42))
	var times []int64
	for at := from; !at.After(now); at = at.Add(checkEvery) {
		s := mock.behave(at, rng)
		if mock.kind != models.MonitorTypeDNS && s.fail == "" {
			rng.Int64N(6) // the network latency, drawn by the seed
		}
		if s.fail == "" && now.Sub(at) <= models.NormalWindow && !inPause(at, paused) {
			times = append(times, s.ms)
		}
	}
	if len(times) < models.MinNormalChecks {
		return 0
	}
	slices.Sort(times)
	return times[len(times)/2]
}

func main() {
	database := flag.String("db", "trackerbit_mock", "database to fill; its name must contain \"mock\"")
	days := flag.Int("days", 7, "days of history, from 1 to 30")
	flag.Parse()

	if !strings.Contains(strings.ToLower(*database), "mock") {
		log.Fatalf("o banco %q não contém \"mock\" no nome: o seed apaga o banco antes de preencher, então só roda em bancos de teste", *database)
	}
	if *days < 1 || *days > 30 {
		log.Fatal("-days deve ser de 1 a 30")
	}

	cfg := config.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	client, err := config.ConnectMongo(ctx, cfg.MongoURI)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Disconnect(context.Background())

	db := client.Database(*database)
	if err := db.Drop(ctx); err != nil {
		log.Fatalf("apagar %s: %v", *database, err)
	}

	checker := services.NewChecker()
	incidents := services.NewIncidentService(db)
	checks := services.NewCheckService(db, incidents)
	maintenances := services.NewMaintenanceService(db)
	pauses := services.NewPauseService(db)
	monitors := services.NewMonitorService(db, checker, checks, maintenances)
	for _, ensure := range []func(context.Context) error{monitors.EnsureSchema, checks.EnsureSchema, incidents.EnsureSchema, maintenances.EnsureSchema, pauses.EnsureSchema} {
		if err := ensure(ctx); err != nil {
			log.Fatal(err)
		}
	}

	now := time.Now().UTC().Truncate(time.Minute)
	from := now.Add(-time.Duration(*days) * 24 * time.Hour)
	// TrackerBit stopped for 40 minutes, and its network failed for 6: no
	// checks were stored in either.
	paused := []models.Pause{
		{ID: "pause_mock_stopped", Reason: models.PauseStopped, StartsAt: now.Add(-6 * time.Hour), EndsAt: now.Add(-5*time.Hour - 20*time.Minute)},
		{ID: "pause_mock_network", Reason: models.PauseNetwork, Detail: "4 de 5 monitores lentos ao mesmo tempo, em 3 provedores", StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-2*time.Hour + 6*time.Minute), Rounds: 6},
	}
	for _, p := range paused {
		if _, err := db.Collection(services.PausesCollection).InsertOne(ctx, p); err != nil {
			log.Fatal(err)
		}
	}
	total := 0
	for i, mock := range mockMonitors(now) {
		id := fmt.Sprintf("monitor_mock_%02d", i+1)
		normal := normalOf(mock, uint64(i+1), from, now, paused)
		auto, learned := int64(0), int64(0)
		if normal > 0 {
			auto = models.LearningSlowAfter(time.Duration(normal)*time.Millisecond, now.Sub(from)).Milliseconds()
			learned = models.AutoSlowAfter(time.Duration(normal) * time.Millisecond).Milliseconds()
		}
		rng := rand.New(rand.NewPCG(uint64(i+1), 42))
		limit := models.Monitor{SlowAfterMs: mock.slowAfter, AutoSlowAfterMs: auto}.SlowAfter().Milliseconds()
		// Whether each of the last checks was slow: as the scheduler, a slow
		// check is degraded only when 3 of the last 5 were slow.
		var runs []bool

		var batch []any
		var last models.Check
		for at := from; !at.After(now); at = at.Add(checkEvery) {
			s := mock.behave(at, rng)
			if inPause(at, paused) {
				if mock.kind != models.MonitorTypeDNS && s.fail == "" {
					rng.Int64N(6) // keep the random numbers in step with normalOf
				}
				continue
			}
			check := models.Check{
				ID:           fmt.Sprintf("check_%s_%d", id, at.Unix()),
				MonitorID:    id,
				Status:       models.MonitorStatusOnline,
				ResponseTime: s.ms,
				StatusCode:   s.status,
				Error:        s.fail,
				CheckedAt:    at,
			}
			switch {
			case s.fail != "":
				check.Status = models.MonitorStatusOffline
			case mock.kind != models.MonitorTypeDNS && s.ms > limit:
				if confirmed(&runs, true) {
					check.Status = models.MonitorStatusDegraded
					check.Error = fmt.Sprintf("Resposta lenta (acima de %d ms)", limit)
				}
			default:
				confirmed(&runs, false)
			}
			if mock.kind != models.MonitorTypeDNS && check.StatusCode == 0 && check.Status != models.MonitorStatusOffline {
				check.StatusCode = 200
			}
			if mock.kind != models.MonitorTypeDNS && s.fail == "" {
				// The response time is the server time; the network latency
				// is the TCP connection, a few ms around the monitor's own.
				latency := mock.network + rng.Int64N(6)
				check.Measures = &models.Measures{Server: s.ms, Latency: latency, FirstVisit: s.ms + 3*latency + 4}
				check.Timings = &models.CheckTimings{DNS: 4, Connect: latency, TLS: 2 * latency, Server: s.ms}
			}
			batch = append(batch, check)
			last = check
			if len(batch) >= batchSize {
				if _, err := db.Collection(services.ChecksCollection).InsertMany(ctx, batch); err != nil {
					log.Fatal(err)
				}
				total += len(batch)
				batch = batch[:0]
			}
		}
		if len(batch) > 0 {
			if _, err := db.Collection(services.ChecksCollection).InsertMany(ctx, batch); err != nil {
				log.Fatal(err)
			}
			total += len(batch)
		}

		monitor := models.Monitor{
			ID:                 id,
			Name:               mock.name,
			URL:                mock.url,
			Type:               mock.kind,
			Position:           i,
			SlowAfterMs:        mock.slowAfter,
			NormalMs:           normal,
			AutoSlowAfterMs:    auto,
			LearnedSlowAfterMs: learned,
			DetectedProvider:   mock.host,
			DNSProvider:        mock.dns,
			Status:             last.Status,
			ResponseTime:       last.ResponseTime,
			StatusCode:         last.StatusCode,
			LastError:          last.Error,
			LastChecked:        &last.CheckedAt,
			Measures:           last.Measures,
			CreatedAt:          from,
		}
		if normal > 0 && now.Sub(from) < models.LearningPeriod {
			ends := from.Add(models.LearningPeriod)
			monitor.LearningEndsAt = &ends
		}
		if mock.kind != models.MonitorTypeDNS {
			secure := strings.HasPrefix(mock.url, "https://")
			monitor.HasSSL = &secure
		}
		if _, err := db.Collection(services.MonitorsCollection).InsertOne(ctx, monitor); err != nil {
			log.Fatal(err)
		}
	}

	if err := incidents.BackfillFromChecks(ctx); err != nil {
		log.Fatal(err)
	}
	count, err := db.Collection(services.IncidentsCollection).CountDocuments(ctx, bson.D{})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("banco %s preenchido: %d monitores, %d verificações em %d dias, %d incidentes", *database, len(mockMonitors(now)), total, *days, count)
	log.Printf("para ver no dashboard, suba a API com MONGODB_DATABASE=%s e CHECK_INTERVAL=off", *database)
}

// inPause tells whether a moment falls in one of the pauses.
func inPause(at time.Time, paused []models.Pause) bool {
	for _, p := range paused {
		if !at.Before(p.StartsAt) && at.Before(p.EndsAt) {
			return true
		}
	}
	return false
}

// confirmed records whether a check was slow and tells whether at least 3 of
// the last 5 were.
func confirmed(runs *[]bool, slow bool) bool {
	*runs = append(*runs, slow)
	if len(*runs) > 5 {
		*runs = (*runs)[len(*runs)-5:]
	}
	count := 0
	for _, r := range *runs {
		if r {
			count++
		}
	}
	return slow && count >= 3
}

func mockMonitors(now time.Time) []mockMonitor {
	return []mockMonitor{
		{
			name: "Mock · Estável", url: "https://estavel.mock.test", kind: models.MonitorTypeHTTP, network: 6, host: "Hostinger", dns: "Hostinger",
			behave: func(at time.Time, rng *rand.Rand) sample {
				return sample{ms: 80 + rng.Int64N(70)}
			},
		},
		{
			name: "Mock · Pico no almoço", url: "https://almoco.mock.test", kind: models.MonitorTypeHTTP, network: 14, host: "Google Cloud", dns: "Hostinger",
			behave: func(at time.Time, rng *rand.Rand) sample {
				if hour := at.Local().Hour(); hour == 12 && rng.Float64() < 0.6 {
					return sample{ms: 3200 + rng.Int64N(2500)}
				}
				return sample{ms: 180 + rng.Int64N(120)}
			},
		},
		{
			name: "Mock · Oscilando", url: "https://oscilando.mock.test", kind: models.MonitorTypeHTTP, network: 22, host: "Cloudflare", dns: "Cloudflare",
			behave: func(at time.Time, rng *rand.Rand) sample {
				// Lone peaks, shown on the charts only, and now and then a
				// slow stretch of a quarter of an hour, which is instability.
				if at.Unix()/60%480 < 15 && rng.Float64() < 0.7 {
					return sample{ms: 1800 + rng.Int64N(1500)}
				}
				if rng.Float64() < 0.03 {
					return sample{ms: 1500 + rng.Int64N(1500)}
				}
				return sample{ms: 220 + rng.Int64N(160)}
			},
		},
		{
			name: "Mock · Com quedas", url: "https://quedas.mock.test", kind: models.MonitorTypeHTTP, network: 11, host: "AWS", dns: "AWS",
			behave: func(at time.Time, rng *rand.Rand) sample {
				switch ago := now.Sub(at); {
				case ago >= 26*time.Hour && ago < 26*time.Hour+25*time.Minute:
					return sample{ms: 30 + rng.Int64N(20), fail: "Conexão recusada"}
				case ago >= 3*24*time.Hour && ago < 3*24*time.Hour+2*time.Hour:
					return sample{ms: 10000, fail: "Tempo limite excedido (10s)"}
				case ago >= 90*time.Minute && ago < 94*time.Minute:
					return sample{ms: 120 + rng.Int64N(40), status: 503, fail: "HTTP 503 Service Unavailable"}
				}
				return sample{ms: 140 + rng.Int64N(80)}
			},
		},
		{
			name: "Mock · Limite 800 ms", url: "https://limite.mock.test", kind: models.MonitorTypeAPI, slowAfter: 800, network: 9, host: "Vercel", dns: "Cloudflare",
			behave: func(at time.Time, rng *rand.Rand) sample {
				if rng.Float64() < 0.05 {
					return sample{ms: 850 + rng.Int64N(700)}
				}
				return sample{ms: 350 + rng.Int64N(200)}
			},
		},
		{
			name: "Mock · DNS", url: "dns.mock.test", kind: models.MonitorTypeDNS, dns: "Registro.br",
			behave: func(at time.Time, rng *rand.Rand) sample {
				if ago := now.Sub(at); ago >= 5*24*time.Hour && ago < 5*24*time.Hour+12*time.Minute {
					return sample{ms: 40, fail: "Domínio não encontrado"}
				}
				return sample{ms: 8 + rng.Int64N(30)}
			},
		},
	}
}
