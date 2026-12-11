// Package plays turns segment requests into billable play events.
//
// The artist server counts what it actually served. Once a session crosses
// the reporting floor it emits one event and stops counting; accounting
// re-checks the same rule and is the only authority on payment.
package plays

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

// Emit receives a completed play. It must be durable before the caller
// considers the play reported, so implementations write to an outbox.
type Emit func(contract.PlayEvent) error

type session struct {
	trackID      string
	listenerHash string
	startedAt    time.Time
	playedMs     int64
	durationMs   int64
	reported     bool
}

type Tracker struct {
	mu       sync.Mutex
	sessions map[string]*session
	emit     Emit
	now      func() time.Time
	floor    func(durationMs int64) int64
}

func New(emit Emit) *Tracker {
	return &Tracker{
		sessions: map[string]*session{},
		emit:     emit,
		now:      time.Now,
		floor:    contract.BillableThresholdMs,
	}
}

// Observe records that one segment of a track was served to a session.
// It reports true when this segment completed the play.
func (t *Tracker) Observe(trackID, sessionID, listenerHash string, segmentMs, durationMs int64) bool {
	if sessionID == "" || trackID == "" || segmentMs <= 0 {
		return false
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	s, ok := t.sessions[sessionID]
	if !ok {
		s = &session{
			trackID:      trackID,
			listenerHash: listenerHash,
			startedAt:    t.now(),
			durationMs:   durationMs,
		}
		t.sessions[sessionID] = s
	}
	if s.reported {
		return false
	}

	s.playedMs += segmentMs
	if s.playedMs < t.floor(s.durationMs) {
		return false
	}

	event := contract.PlayEvent{
		ID:                 newID(),
		TrackID:            s.trackID,
		SessionID:          sessionID,
		ListenerHash:       s.listenerHash,
		StartedAt:          s.startedAt.UnixMilli(),
		MsPlayed:           s.playedMs,
		ReportedDurationMs: s.durationMs,
	}
	// Only stop counting once the play is safely stored; otherwise the next
	// segment retries, which is cheaper than losing revenue.
	if err := t.emit(event); err != nil {
		return false
	}
	s.reported = true
	return true
}

// Forget drops finished sessions so the map does not grow without bound.
func (t *Tracker) Forget(olderThan time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cutoff := t.now().Add(-olderThan)
	for id, s := range t.sessions {
		if s.startedAt.Before(cutoff) {
			delete(t.sessions, id)
		}
	}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
