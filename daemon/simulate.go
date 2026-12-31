package daemon

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Easy5GCore/EasyCore-MMTel/engine"
)

// Simulate answers a dry run: the decision the TAS would get for a call,
// with the rules that matched. It runs engine.Decide with the production
// configuration and lookup, so it cannot disagree with a real call, and it
// changes nothing.
func (s *Server) Simulate(r *http.Request, sc engine.Scenario) (engine.Simulation, error) {
	return engine.Simulate(s.ecfg, sc, s.subscriberLookup(r.Context()))
}

// serveSimulate is GET /v1/simulate on the loopback control API:
// caller, called, state (idle, busy, no-answer, not-reachable,
// unregistered), and optionally case=orig, anonymous=1, video=1, hi (a
// History-Info value) and at (RFC 3339 time for validity conditions).
func (s *Server) serveSimulate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sc := engine.Scenario{Caller: q.Get("caller"), Called: q.Get("called"), State: q.Get("state"), Case: q.Get("case"),
		Anonymous: q.Get("anonymous") == "1", Video: q.Get("video") == "1", History: q.Get("hi")}
	if v := q.Get("at"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			http.Error(w, "at: "+err.Error(), http.StatusBadRequest)
			return
		}
		sc.At = t
	}
	sim, err := s.Simulate(r, sc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(sim)
}
