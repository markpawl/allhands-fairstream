package plays

import (
	"errors"
	"testing"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

func collector() (*Tracker, *[]contract.PlayEvent) {
	var got []contract.PlayEvent
	t := New(func(ev contract.PlayEvent) error {
		got = append(got, ev)
		return nil
	})
	return t, &got
}

func TestShortTrackReportsAtHalfway(t *testing.T) {
	tracker, got := collector()

	// A 10 second track: the floor is 5 seconds, not 30.
	if tracker.Observe("track", "s1", "hash", 4_000, 10_000) {
		t.Fatal("reported before halfway")
	}
	if !tracker.Observe("track", "s1", "hash", 4_000, 10_000) {
		t.Fatal("expected the play to be reported after 8 seconds")
	}
	if len(*got) != 1 {
		t.Fatalf("expected one event, got %d", len(*got))
	}
	if (*got)[0].MsPlayed != 8_000 {
		t.Fatalf("unexpected msPlayed %d", (*got)[0].MsPlayed)
	}
}

func TestLongTrackReportsAtThirtySeconds(t *testing.T) {
	tracker, got := collector()

	for i := 0; i < 4; i++ {
		tracker.Observe("track", "s1", "hash", 6_000, 180_000)
	}
	if len(*got) != 0 {
		t.Fatalf("reported at 24s, expected the 30s floor: %d events", len(*got))
	}
	if !tracker.Observe("track", "s1", "hash", 6_000, 180_000) {
		t.Fatal("expected a report at 30 seconds")
	}
	if len(*got) != 1 {
		t.Fatalf("expected exactly one event, got %d", len(*got))
	}
}

func TestPlayIsReportedOnlyOnce(t *testing.T) {
	tracker, got := collector()

	for i := 0; i < 20; i++ {
		tracker.Observe("track", "s1", "hash", 6_000, 60_000)
	}
	if len(*got) != 1 {
		t.Fatalf("expected one event for the whole session, got %d", len(*got))
	}
}

func TestFailedEmitIsRetried(t *testing.T) {
	var attempts int
	tracker := New(func(contract.PlayEvent) error {
		attempts++
		if attempts < 2 {
			return errors.New("outbox unavailable")
		}
		return nil
	})

	tracker.Observe("track", "s1", "hash", 6_000, 12_000) // crosses the floor, emit fails
	if attempts != 1 {
		t.Fatalf("expected one attempt, got %d", attempts)
	}
	if !tracker.Observe("track", "s1", "hash", 1_000, 12_000) {
		t.Fatal("expected the retry to succeed")
	}
	if attempts != 2 {
		t.Fatalf("expected a retry, got %d attempts", attempts)
	}
	if tracker.Observe("track", "s1", "hash", 1_000, 12_000) {
		t.Fatal("a stored play must not be reported twice")
	}
}

func TestSeparateSessionsAreSeparatePlays(t *testing.T) {
	tracker, got := collector()

	tracker.Observe("track", "s1", "hash", 6_000, 12_000)
	tracker.Observe("track", "s2", "hash", 6_000, 12_000)
	if len(*got) != 2 {
		t.Fatalf("expected two plays, got %d", len(*got))
	}
	if (*got)[0].SessionID == (*got)[1].SessionID {
		t.Fatal("sessions should be distinct")
	}
}

func TestThresholdMatchesAccounting(t *testing.T) {
	// Both sides import this one function, so the only way they disagree is
	// if someone reimplements it. Pin the values anyway.
	cases := map[int64]int64{10_000: 5_000, 60_000: 30_000, 120_000: 30_000, 1_000: 500}
	for duration, want := range cases {
		if got := contract.BillableThresholdMs(duration); got != want {
			t.Errorf("BillableThresholdMs(%d) = %d, want %d", duration, got, want)
		}
	}
}
