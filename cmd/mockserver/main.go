// Command mockserver serves endpoints with a known behavior (fast, slow,
// flapping, down, hanging) to register as monitors and see the whole flow of
// checks, instability and incidents working, without depending on real sites.
package main

import (
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"time"
)

const (
	slowDelay     = 4 * time.Second
	hangDelay     = 15 * time.Second
	flakyChance   = 0.3
	cyclePeriod   = 15 * time.Minute
	cycleSlowPart = 5 * time.Minute
	maxLatency    = 30 * time.Second
)

func main() {
	port := os.Getenv("MOCK_PORT")
	if port == "" {
		port = "9090"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", index)
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, "ok")
	})
	mux.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
		wait(r, slowDelay)
		reply(w, http.StatusOK, "slow")
	})
	mux.HandleFunc("GET /flaky", func(w http.ResponseWriter, r *http.Request) {
		if rand.Float64() < flakyChance {
			wait(r, slowDelay)
			reply(w, http.StatusOK, "flaky: slow this time")
			return
		}
		reply(w, http.StatusOK, "flaky: fast this time")
	})
	mux.HandleFunc("GET /cycle", func(w http.ResponseWriter, r *http.Request) {
		if time.Duration(time.Now().UnixNano())%cyclePeriod < cycleSlowPart {
			wait(r, slowDelay)
			reply(w, http.StatusOK, "cycle: slow part")
			return
		}
		reply(w, http.StatusOK, "cycle: fast part")
	})
	mux.HandleFunc("GET /down", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusInternalServerError, "down")
	})
	mux.HandleFunc("GET /timeout", func(w http.ResponseWriter, r *http.Request) {
		wait(r, hangDelay)
		reply(w, http.StatusOK, "too late")
	})
	mux.HandleFunc("GET /latency", func(w http.ResponseWriter, r *http.Request) {
		ms, err := strconv.Atoi(r.URL.Query().Get("ms"))
		if err != nil || ms < 0 || time.Duration(ms)*time.Millisecond > maxLatency {
			reply(w, http.StatusBadRequest, "use ?ms=0..30000")
			return
		}
		wait(r, time.Duration(ms)*time.Millisecond)
		reply(w, http.StatusOK, fmt.Sprintf("answered after %d ms", ms))
	})
	mux.HandleFunc("GET /status/{code}", func(w http.ResponseWriter, r *http.Request) {
		code, err := strconv.Atoi(r.PathValue("code"))
		if err != nil || code < 100 || code > 599 {
			reply(w, http.StatusBadRequest, "use /status/100..599")
			return
		}
		reply(w, code, http.StatusText(code))
	})

	log.Printf("mock server ouvindo em http://localhost:%s", port)
	server := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		reply(w, http.StatusNotFound, "not found")
		return
	}
	reply(w, http.StatusOK, `TrackerBit mock server
/ok            200 right away (online)
/slow          200 after 4 s (unstable)
/flaky         slow 30% of the time (short unstable episodes)
/cycle         slow 5 min every 15 min (episodes that resolve)
/down          500 (incident)
/timeout       hangs 15 s, longer than the 10 s check timeout (incident)
/latency?ms=N  200 after N ms (to test a monitor's own slow limit)
/status/CODE   answers with that status code`)
}

func wait(r *http.Request, d time.Duration) {
	select {
	case <-time.After(d):
	case <-r.Context().Done():
	}
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintln(w, body)
}
