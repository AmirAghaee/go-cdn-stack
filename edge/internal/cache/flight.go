package cache

import (
	"errors"
	"sync"
)

type flight struct {
	done chan struct{}
}

type flightGroup struct {
	mu      sync.Mutex
	flights map[string]*flight
}

func (g *flightGroup) join(key string) (*flight, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if existing := g.flights[key]; existing != nil {
		return existing, false
	}
	if g.flights == nil {
		g.flights = make(map[string]*flight)
	}
	created := &flight{done: make(chan struct{})}
	g.flights[key] = created
	return created, true
}

func (g *flightGroup) finish(key string, completed *flight) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.flights[key] != completed {
		return
	}
	delete(g.flights, key)
	close(completed.done)
}

var errFillPurged = errors.New("cache fill superseded by purge")

type flightEntry struct {
	PendingEntry
	group  *flightGroup
	key    string
	flight *flight
}

func (e *flightEntry) Commit() error {
	e.group.mu.Lock()
	defer e.group.mu.Unlock()
	if e.group.flights[e.key] != e.flight {
		if err := e.Abort(); err != nil {
			return err
		}
		return errFillPurged
	}
	return e.PendingEntry.Commit()
}

// InvalidateFills serializes removal of committed entries with publication
// and detaches matching flights so later misses can start a fresh fetch.
func (s *Service) InvalidateFills(hostname, uri string, remove func() error) error {
	g := &s.flights
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, existing := range g.flights {
		if MatchesPurgeTarget(key, hostname, uri) {
			delete(g.flights, key)
			close(existing.done)
		}
	}
	return remove()
}
