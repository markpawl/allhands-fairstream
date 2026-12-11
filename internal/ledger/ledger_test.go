package ledger

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTestLedger(t *testing.T) *Ledger {
	t.Helper()
	l, err := Open(filepath.Join(t.TempDir(), "ledger.db"), Config{
		PriceMicros:    30_000,
		ArtistShareBPS: 7000,
		ReservationTTL: 5 * time.Minute,
	}, func(string, int64) error { return nil })
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func mustAccount(t *testing.T, l *Ledger, id string) Account {
	t.Helper()
	acct, err := l.EnsureAccount(id, "listener", id)
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	return acct
}

func TestPlayMovesOneTokenFromBalanceToRevenue(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")

	if _, err := l.Topup("listener:1", 3, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}

	res, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if !res.Authorized || res.Tokens != 2 {
		t.Fatalf("expected authorization with 2 tokens left, got %+v", res)
	}

	ok, err := l.Capture("play-1", "sess-1", "artist-1", "track-1", "2026-12")
	if err != nil || !ok {
		t.Fatalf("capture: ok=%v err=%v", ok, err)
	}

	inv, err := l.Invariants()
	if err != nil {
		t.Fatalf("invariants: %v", err)
	}
	if inv.TokensIssued != 3 || inv.TokensAvailable != 2 || inv.TokensSpent != 1 || inv.TokensHeld != 0 {
		t.Fatalf("unexpected token movement: %+v", inv)
	}
	if !inv.BooksBalance || !inv.TokensConserved || !inv.BalanceCacheAgrees {
		t.Fatalf("invariants violated: %+v", inv)
	}

	// 3 tokens at 30000 micros, artist keeps 70%.
	var payable int64
	if err := l.db.QueryRow(`SELECT -COALESCE(SUM(delta_micros), 0) FROM money_postings WHERE account_ref = 'payable:artist-1'`).Scan(&payable); err != nil {
		t.Fatalf("query payable: %v", err)
	}
	if payable != 21_000 {
		t.Fatalf("expected 21000 micros payable to the artist, got %d", payable)
	}
}

func TestRetryingTheSamePlayDoesNotSpendTwice(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	if _, err := l.Topup("listener:1", 2, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}

	first, _ := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	second, _ := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	if !first.Authorized || !second.Authorized {
		t.Fatalf("both attempts should be authorized: %+v %+v", first, second)
	}
	if second.Tokens != first.Tokens {
		t.Fatalf("retry changed the balance: %d then %d", first.Tokens, second.Tokens)
	}

	// A duplicate capture must not create a second play either.
	if _, err := l.Capture("play-1", "sess-1", "artist-1", "track-1", "2026-12"); err != nil {
		t.Fatalf("capture: %v", err)
	}
	again, err := l.Capture("play-1", "sess-1", "artist-1", "track-1", "2026-12")
	if err != nil {
		t.Fatalf("capture again: %v", err)
	}
	if again {
		t.Fatal("duplicate capture should be ignored")
	}

	inv, _ := l.Invariants()
	if inv.TokensSpent != 1 || inv.TokensAvailable != 1 {
		t.Fatalf("expected one token spent, got %+v", inv)
	}
}

func TestSkippingReturnsTheToken(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	if _, err := l.Topup("listener:1", 1, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}

	res, _ := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	if !res.Authorized || res.Tokens != 0 {
		t.Fatalf("expected zero left while held, got %+v", res)
	}

	if _, err := l.Release("sess-1"); err != nil {
		t.Fatalf("release: %v", err)
	}

	acct, _, _ := l.Account("listener:1")
	if acct.Tokens != 1 {
		t.Fatalf("expected the token back, got %d", acct.Tokens)
	}
}

func TestOnlyTheOwnerCanReleaseASession(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	mustAccount(t, l, "listener:2")
	if _, err := l.Topup("listener:1", 1, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}

	if _, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1"); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	released, err := l.ReleaseFor("sess-1", "listener:2")
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if released {
		t.Fatal("a stranger must not release someone else's hold")
	}

	acct, _, _ := l.Account("listener:1")
	if acct.Tokens != 0 {
		t.Fatalf("expected the token to stay held, got %d available", acct.Tokens)
	}
}

func TestZeroBalanceIsHeldNotCharged(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")

	res, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if res.Authorized || !res.Held || res.Reason != "insufficient_tokens" {
		t.Fatalf("expected a hold, got %+v", res)
	}

	inv, _ := l.Invariants()
	if inv.TokensSpent != 0 || inv.TokensHeld != 0 {
		t.Fatalf("a refused play must not move anything: %+v", inv)
	}
}

func TestAutoTopupBuysAPackAndRespectsTheCap(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")

	cap := int64(30_000) // one pack of one token
	if err := l.SetAutoTopup("listener:1", true, 1, &cap); err != nil {
		t.Fatalf("set auto topup: %v", err)
	}

	res, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1")
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if !res.Authorized {
		t.Fatalf("auto top-up should have funded the play, got %+v", res)
	}

	// Second play exhausts the token; the cap now blocks another purchase.
	if _, err := l.Capture("play-1", "sess-1", "artist-1", "track-1", "2026-12"); err != nil {
		t.Fatalf("capture: %v", err)
	}
	res, err = l.Authorize("listener:1", "sess-2", "track-1", "artist-1")
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if res.Authorized {
		t.Fatalf("the monthly cap should have stopped the purchase, got %+v", res)
	}
}

func TestFailedChargeMovesNothing(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.db"), Config{
		PriceMicros: 30_000, ArtistShareBPS: 7000, ReservationTTL: time.Minute,
	}, func(string, int64) error { return errors.New("card declined") })
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	if _, err := l.EnsureAccount("listener:1", "listener", "1"); err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	if _, err := l.Topup("listener:1", 5, "bad-card"); err == nil {
		t.Fatal("expected the declined charge to fail the top-up")
	}

	inv, _ := l.Invariants()
	if inv.TokensIssued != 0 || inv.TokensAvailable != 0 || !inv.BooksBalance {
		t.Fatalf("a declined card must leave the books untouched: %+v", inv)
	}
}

func TestExpiredReservationIsReturned(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	if _, err := l.Topup("listener:1", 1, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}

	if res, _ := l.Authorize("listener:1", "sess-1", "track-1", "artist-1"); !res.Authorized {
		t.Fatalf("expected authorization, got %+v", res)
	}

	// Pretend the reservation is old.
	if _, err := l.db.Exec(`UPDATE reservations SET expires_at = 0 WHERE id = 'sess-1'`); err != nil {
		t.Fatalf("age reservation: %v", err)
	}

	n, err := l.Expire()
	if err != nil {
		t.Fatalf("expire: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected one expiry, got %d", n)
	}

	acct, _, _ := l.Account("listener:1")
	if acct.Tokens != 1 {
		t.Fatalf("expected the token back, got %d", acct.Tokens)
	}
}

func TestSessionValidity(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	if _, err := l.Topup("listener:1", 2, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}
	if _, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1"); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	cases := []struct {
		name    string
		session string
		track   string
		server  string
		want    bool
	}{
		{"held session", "sess-1", "track-1", "artist-1", true},
		{"unknown session", "nope", "track-1", "artist-1", false},
		{"wrong track", "sess-1", "track-2", "artist-1", false},
		{"wrong server", "sess-1", "track-1", "artist-2", false},
	}
	for _, tc := range cases {
		got, _, err := l.Session(tc.session, tc.track, tc.server)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	if _, err := l.Release("sess-1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got, status, _ := l.Session("sess-1", "track-1", "artist-1"); got || status != "released" {
		t.Errorf("a released session must not stream, got valid=%v status=%q", got, status)
	}
}

func TestCapturedSessionKeepsStreaming(t *testing.T) {
	l := newTestLedger(t)
	mustAccount(t, l, "listener:1")
	if _, err := l.Topup("listener:1", 1, "card"); err != nil {
		t.Fatalf("topup: %v", err)
	}
	if _, err := l.Authorize("listener:1", "sess-1", "track-1", "artist-1"); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := l.Capture("evt-1", "sess-1", "artist-1", "track-1", "2026-12"); err != nil {
		t.Fatalf("capture: %v", err)
	}

	valid, status, err := l.Session("sess-1", "track-1", "artist-1")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if !valid || status != "captured" {
		t.Fatalf("a paid play must keep streaming, got valid=%v status=%q", valid, status)
	}
}
