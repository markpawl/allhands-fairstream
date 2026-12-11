// Package ledger owns tokens and money.
//
// The listener's balance is a cache of issued - held - spent. Every movement
// is also recorded in the tables those figures come from, so Invariants can
// prove the cache still agrees with reality and that the money postings sum
// to zero.
package ledger

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/store"
)

const schema = `
CREATE TABLE IF NOT EXISTS servers (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  secret      TEXT NOT NULL,
  enrolled_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS accounts (
  id                 TEXT PRIMARY KEY,
  kind               TEXT NOT NULL,
  name               TEXT NOT NULL,
  auto_topup         INTEGER NOT NULL DEFAULT 0,
  auto_topup_pack    INTEGER NOT NULL DEFAULT 0,
  monthly_cap_micros INTEGER,
  token_balance      INTEGER NOT NULL DEFAULT 0,
  created_at         INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS topups (
  id            TEXT PRIMARY KEY,
  account_id    TEXT NOT NULL,
  tokens        INTEGER NOT NULL,
  amount_micros INTEGER NOT NULL,
  card_ref      TEXT NOT NULL,
  created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS topups_account ON topups(account_id, created_at);

CREATE TABLE IF NOT EXISTS reservations (
  id         TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  track_id   TEXT NOT NULL,
  server_id  TEXT NOT NULL,
  tokens     INTEGER NOT NULL,
  status     TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS reservations_expiry ON reservations(status, expires_at);

CREATE TABLE IF NOT EXISTS plays (
  id              TEXT PRIMARY KEY,
  server_id       TEXT NOT NULL,
  account_id      TEXT,
  track_id        TEXT NOT NULL,
  reservation_id  TEXT,
  tokens          INTEGER NOT NULL,
  artist_micros   INTEGER NOT NULL,
  platform_micros INTEGER NOT NULL,
  period          TEXT NOT NULL,
  created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS plays_server_period ON plays(server_id, period);

-- Money in millionths of a currency unit. Signed, and must sum to zero.
CREATE TABLE IF NOT EXISTS money_postings (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  account_ref  TEXT NOT NULL,
  delta_micros INTEGER NOT NULL,
  reason       TEXT NOT NULL,
  ref          TEXT NOT NULL,
  created_at   INTEGER NOT NULL
);

-- Accepted play events, kept for idempotency and audit.
CREATE TABLE IF NOT EXISTS events (
  id                   TEXT PRIMARY KEY,
  server_id            TEXT NOT NULL,
  track_id             TEXT NOT NULL,
  session_id           TEXT NOT NULL,
  listener_hash        TEXT NOT NULL,
  started_at           INTEGER NOT NULL,
  ms_played            INTEGER NOT NULL,
  reported_duration_ms INTEGER NOT NULL,
  received_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS rejects (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  server_id  TEXT NOT NULL,
  event_id   TEXT NOT NULL,
  reason     TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
`

type Config struct {
	PriceMicros    int64
	ArtistShareBPS int64
	ReservationTTL time.Duration
}

// Charge is the payment boundary. The stub accepts anything; a real
// processor replaces it without the ledger changing.
type Charge func(cardRef string, amountMicros int64) error

type Ledger struct {
	db      *sql.DB
	cfg     Config
	charge  Charge
	nowFunc func() time.Time
}

type Account struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	AutoTopup        bool   `json:"autoTopup"`
	AutoTopupPack    int64  `json:"autoTopupPack"`
	MonthlyCapMicros *int64 `json:"monthlyCapMicros"`
	Tokens           int64  `json:"tokens"`
}

type Invariants struct {
	MoneySumMicros     int64 `json:"moneySumMicros"`
	TokensIssued       int64 `json:"tokensIssued"`
	TokensAvailable    int64 `json:"tokensAvailable"`
	TokensHeld         int64 `json:"tokensHeld"`
	TokensSpent        int64 `json:"tokensSpent"`
	BalanceCacheAgrees bool  `json:"balanceCacheAgrees"`
	BooksBalance       bool  `json:"booksBalance"`
	TokensConserved    bool  `json:"tokensConserved"`
}

type AuthorizeResult struct {
	Authorized bool   `json:"authorized"`
	Held       bool   `json:"held"`
	Reason     string `json:"reason,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	Tokens     int64  `json:"tokens"`
	AutoTopup  bool   `json:"autoTopup"`
}

func Open(path string, cfg Config, charge Charge) (*Ledger, error) {
	db, err := store.Open(path, schema)
	if err != nil {
		return nil, err
	}
	return &Ledger{db: db, cfg: cfg, charge: charge, nowFunc: time.Now}, nil
}

func (l *Ledger) Close() error { return l.db.Close() }

func (l *Ledger) ArtistMicros() int64 {
	return l.cfg.PriceMicros * l.cfg.ArtistShareBPS / 10_000
}

func (l *Ledger) PlatformMicros() int64 {
	return l.cfg.PriceMicros - l.ArtistMicros()
}

func (l *Ledger) EnsureAccount(id, kind, name string) (Account, error) {
	_, err := l.db.Exec(
		`INSERT INTO accounts (id, kind, name, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (id) DO NOTHING`,
		id, kind, name, l.nowFunc().UnixMilli(),
	)
	if err != nil {
		return Account{}, err
	}
	acct, ok, err := l.Account(id)
	if err != nil {
		return Account{}, err
	}
	if !ok {
		return Account{}, fmt.Errorf("account %q vanished after insert", id)
	}
	return acct, nil
}

func (l *Ledger) Account(id string) (Account, bool, error) {
	var a Account
	var autoTopup int64
	err := l.db.QueryRow(`
		SELECT id, kind, name, auto_topup, auto_topup_pack, monthly_cap_micros, token_balance
		FROM accounts WHERE id = ?`, id).
		Scan(&a.ID, &a.Kind, &a.Name, &autoTopup, &a.AutoTopupPack, &a.MonthlyCapMicros, &a.Tokens)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	a.AutoTopup = autoTopup != 0
	return a, true, nil
}

func (l *Ledger) SetAutoTopup(id string, enabled bool, pack int64, monthlyCapMicros *int64) error {
	flag := 0
	if enabled {
		flag = 1
	}
	_, err := l.db.Exec(
		`UPDATE accounts SET auto_topup = ?, auto_topup_pack = ?, monthly_cap_micros = ? WHERE id = ?`,
		flag, pack, monthlyCapMicros, id,
	)
	return err
}

func (l *Ledger) Topup(id string, tokens int64, cardRef string) (Account, error) {
	if tokens <= 0 {
		return Account{}, errors.New("tokens must be positive")
	}
	amount := tokens * l.cfg.PriceMicros

	return l.topup(id, tokens, amount, cardRef)
}

func (l *Ledger) topup(id string, tokens, amount int64, cardRef string) (Account, error) {
	acct, ok, err := l.Account(id)
	if err != nil {
		return Account{}, err
	}
	if !ok {
		return Account{}, fmt.Errorf("unknown account %q", id)
	}

	// Charge before touching the books: if the card fails, nothing moved.
	if err := l.charge(cardRef, amount); err != nil {
		return Account{}, fmt.Errorf("charge failed: %w", err)
	}

	ref := newID()
	err = store.Tx(l.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(
			`UPDATE accounts SET token_balance = token_balance + ? WHERE id = ?`, tokens, id,
		); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO topups (id, account_id, tokens, amount_micros, card_ref, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			ref, id, tokens, amount, cardRef, l.nowFunc().UnixMilli(),
		); err != nil {
			return err
		}
		return post(tx, []posting{
			{accountRef: "cash", delta: amount, reason: "topup", ref: ref},
			{accountRef: "deferred:" + id, delta: -amount, reason: "topup", ref: ref},
		})
	})
	if err != nil {
		return Account{}, err
	}
	acct.Tokens += tokens
	return acct, nil
}

type posting struct {
	accountRef string
	delta      int64
	reason     string
	ref        string
}

func post(tx *sql.Tx, ps []posting) error {
	for _, p := range ps {
		if _, err := tx.Exec(
			`INSERT INTO money_postings (account_ref, delta_micros, reason, ref, created_at)
			 VALUES (?, ?, ?, ?, ?)`,
			p.accountRef, p.delta, p.reason, p.ref, time.Now().UnixMilli(),
		); err != nil {
			return err
		}
	}
	return nil
}

// Authorize reserves one token for a play, buying a pack first if the
// listener is empty and has auto top-up enabled.
func (l *Ledger) Authorize(accountID, sessionID, trackID, serverID string) (AuthorizeResult, error) {
	acct, ok, err := l.Account(accountID)
	if err != nil {
		return AuthorizeResult{}, err
	}
	if !ok {
		return AuthorizeResult{Reason: "account_not_found"}, nil
	}

	if acct.Tokens == 0 && acct.AutoTopup && acct.AutoTopupPack > 0 {
		spent, err := l.toppedUpThisMonth(accountID)
		if err != nil {
			return AuthorizeResult{}, err
		}
		amount := acct.AutoTopupPack * l.cfg.PriceMicros
		withinCap := acct.MonthlyCapMicros == nil || spent+amount <= *acct.MonthlyCapMicros
		if withinCap {
			acct, err = l.topup(accountID, acct.AutoTopupPack, amount, "auto:"+accountID)
			if err != nil {
				return AuthorizeResult{}, err
			}
		}
	}

	held, err := l.reserve(sessionID, accountID, trackID, serverID)
	if err != nil {
		return AuthorizeResult{}, err
	}
	if !held {
		return AuthorizeResult{
			Held:      true,
			Reason:    "insufficient_tokens",
			Tokens:    acct.Tokens,
			AutoTopup: acct.AutoTopup,
		}, nil
	}

	// Re-read: the balance changed under us, and on a retry the token was
	// already taken before this call.
	fresh, ok, err := l.Account(accountID)
	if err != nil {
		return AuthorizeResult{}, err
	}
	if !ok {
		return AuthorizeResult{}, fmt.Errorf("account %q disappeared", accountID)
	}

	return AuthorizeResult{
		Authorized: true,
		SessionID:  sessionID,
		Tokens:     fresh.Tokens,
		AutoTopup:  fresh.AutoTopup,
	}, nil
}

// reserve takes one token. Retrying the same session must not take another.
func (l *Ledger) reserve(sessionID, accountID, trackID, serverID string) (bool, error) {
	var status string
	err := l.db.QueryRow(`SELECT status FROM reservations WHERE id = ?`, sessionID).Scan(&status)
	if err == nil {
		return status == "held", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	held := false
	now := l.nowFunc()
	err = store.Tx(l.db, func(tx *sql.Tx) error {
		var balance int64
		if err := tx.QueryRow(`SELECT token_balance FROM accounts WHERE id = ?`, accountID).Scan(&balance); err != nil {
			return err
		}
		if balance < 1 {
			return nil
		}
		if _, err := tx.Exec(`UPDATE accounts SET token_balance = token_balance - 1 WHERE id = ?`, accountID); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO reservations (id, account_id, track_id, server_id, tokens, status, created_at, expires_at)
			 VALUES (?, ?, ?, ?, 1, 'held', ?, ?)`,
			sessionID, accountID, trackID, serverID, now.UnixMilli(), now.Add(l.cfg.ReservationTTL).UnixMilli(),
		); err != nil {
			return err
		}
		held = true
		return nil
	})
	return held, err
}

// Capture settles a held reservation into revenue. Idempotent on playID.
func (l *Ledger) Capture(playID, sessionID, serverID, trackID, period string) (bool, error) {
	var existing string
	err := l.db.QueryRow(`SELECT id FROM plays WHERE id = ?`, playID).Scan(&existing)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	var accountID string
	var status string
	err = l.db.QueryRow(`SELECT account_id, status FROM reservations WHERE id = ?`, sessionID).
		Scan(&accountID, &status)
	if errors.Is(err, sql.ErrNoRows) || status != "held" {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	err = store.Tx(l.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE reservations SET status = 'captured' WHERE id = ?`, sessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO plays (id, server_id, account_id, track_id, reservation_id, tokens,
			                    artist_micros, platform_micros, period, created_at)
			 VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
			playID, serverID, accountID, trackID, sessionID,
			l.ArtistMicros(), l.PlatformMicros(), period, l.nowFunc().UnixMilli(),
		); err != nil {
			return err
		}
		return post(tx, []posting{
			{accountRef: "deferred:" + accountID, delta: l.cfg.PriceMicros, reason: "play", ref: playID},
			{accountRef: "payable:" + serverID, delta: -l.ArtistMicros(), reason: "play", ref: playID},
			{accountRef: "revenue", delta: -l.PlatformMicros(), reason: "play", ref: playID},
		})
	})
	return err == nil, err
}

// Session reports whether a session id may still fetch media. Only a hold that
// has not expired, or a play that was captured, counts.
func (l *Ledger) Session(sessionID, trackID, serverID string) (bool, string, error) {
	var gotTrack, gotServer, status string
	var expiresAt int64
	err := l.db.QueryRow(
		`SELECT track_id, server_id, status, expires_at FROM reservations WHERE id = ?`,
		sessionID).Scan(&gotTrack, &gotServer, &status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}

	if gotTrack != trackID || gotServer != serverID {
		return false, status, nil
	}
	switch status {
	case "captured":
		return true, status, nil
	case "held":
		return l.nowFunc().UnixMilli() < expiresAt, status, nil
	default:
		return false, status, nil
	}
}

// Release returns a held token, so a skipped play costs nothing.
func (l *Ledger) Release(sessionID string) (bool, error) {
	return l.ReleaseFor(sessionID, "")
}

// ReleaseFor releases a reservation on behalf of one account. An empty
// accountID skips the ownership check, which only internal callers use.
func (l *Ledger) ReleaseFor(sessionID, accountID string) (bool, error) {
	var owner, status string
	err := l.db.QueryRow(`SELECT account_id, status FROM reservations WHERE id = ?`, sessionID).
		Scan(&owner, &status)
	if errors.Is(err, sql.ErrNoRows) || status != "held" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if accountID != "" && accountID != owner {
		return false, nil
	}

	err = store.Tx(l.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE reservations SET status = 'released' WHERE id = ?`, sessionID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE accounts SET token_balance = token_balance + 1 WHERE id = ?`, owner)
		return err
	})
	return err == nil, err
}

// Expire releases reservations nobody ever reported a play for.
func (l *Ledger) Expire() (int, error) {
	rows, err := l.db.Query(`SELECT id FROM reservations WHERE status = 'held' AND expires_at < ?`,
		l.nowFunc().UnixMilli())
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()

	released := 0
	for _, id := range ids {
		ok, err := l.Release(id)
		if err != nil {
			return released, err
		}
		if ok {
			released++
		}
	}
	return released, nil
}

func (l *Ledger) toppedUpThisMonth(accountID string) (int64, error) {
	now := l.nowFunc().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var sum int64
	err := l.db.QueryRow(
		`SELECT COALESCE(SUM(amount_micros), 0) FROM topups WHERE account_id = ? AND created_at >= ?`,
		accountID, start.UnixMilli(),
	).Scan(&sum)
	return sum, err
}

func (l *Ledger) Invariants() (Invariants, error) {
	one := func(q string) (int64, error) {
		var n int64
		err := l.db.QueryRow(q).Scan(&n)
		return n, err
	}

	var inv Invariants
	var err error
	if inv.MoneySumMicros, err = one(`SELECT COALESCE(SUM(delta_micros), 0) FROM money_postings`); err != nil {
		return inv, err
	}
	if inv.TokensIssued, err = one(`SELECT COALESCE(SUM(tokens), 0) FROM topups`); err != nil {
		return inv, err
	}
	if inv.TokensAvailable, err = one(`SELECT COALESCE(SUM(token_balance), 0) FROM accounts`); err != nil {
		return inv, err
	}
	if inv.TokensHeld, err = one(`SELECT COALESCE(SUM(tokens), 0) FROM reservations WHERE status = 'held'`); err != nil {
		return inv, err
	}
	if inv.TokensSpent, err = one(`SELECT COALESCE(SUM(tokens), 0) FROM plays`); err != nil {
		return inv, err
	}

	expected := inv.TokensIssued - inv.TokensHeld - inv.TokensSpent
	inv.BalanceCacheAgrees = inv.TokensAvailable == expected
	inv.BooksBalance = inv.MoneySumMicros == 0
	inv.TokensConserved = inv.TokensAvailable+inv.TokensHeld+inv.TokensSpent == inv.TokensIssued
	return inv, nil
}
