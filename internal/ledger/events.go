package ledger

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

// EnrollServer registers an artist server and returns its signing secret once.
func (l *Ledger) EnrollServer(id, name string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)

	_, err := l.db.Exec(
		`INSERT INTO servers (id, name, secret, enrolled_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name`,
		id, name, secret, l.nowFunc().UnixMilli(),
	)
	return secret, err
}

// BootstrapServer enrols a server with a known secret, for local development
// where the artist server's config already holds one.
func (l *Ledger) BootstrapServer(id, name, secret string) error {
	_, err := l.db.Exec(
		`INSERT INTO servers (id, name, secret, enrolled_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name, secret = excluded.secret`,
		id, name, secret, l.nowFunc().UnixMilli(),
	)
	return err
}

func (l *Ledger) ServerSecret(id string) (string, bool, error) {
	var secret string
	err := l.db.QueryRow(`SELECT secret FROM servers WHERE id = ?`, id).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return secret, err == nil, err
}

func (l *Ledger) HasEvent(id string) (bool, error) {
	var one int
	err := l.db.QueryRow(`SELECT 1 FROM events WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AcceptEvent stores a play event. The primary key on id is what makes
// redelivery harmless: a retry finds the row and is counted as a duplicate.
func (l *Ledger) AcceptEvent(serverID string, ev contract.PlayEvent) error {
	_, err := l.db.Exec(
		`INSERT INTO events (id, server_id, track_id, session_id, listener_hash,
		                     started_at, ms_played, reported_duration_ms, received_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (id) DO NOTHING`,
		ev.ID, serverID, ev.TrackID, ev.SessionID, ev.ListenerHash,
		ev.StartedAt, ev.MsPlayed, ev.ReportedDurationMs, l.nowFunc().UnixMilli(),
	)
	return err
}

func (l *Ledger) RejectEvent(serverID, eventID, reason string) error {
	_, err := l.db.Exec(
		`INSERT INTO rejects (server_id, event_id, reason, created_at) VALUES (?, ?, ?, ?)`,
		serverID, eventID, reason, l.nowFunc().UnixMilli(),
	)
	return err
}

// Statement reports what one artist server earned in a period.
func (l *Ledger) Statement(serverID, period string) (contract.Statement, error) {
	stmt := contract.Statement{ServerID: serverID, Period: period, Lines: []contract.StatementLine{}}

	rows, err := l.db.Query(`
		SELECT p.track_id,
		       COUNT(*),
		       COALESCE(SUM(e.ms_played), 0),
		       COALESCE(SUM(p.artist_micros), 0)
		FROM plays p
		LEFT JOIN events e ON e.id = p.id
		WHERE p.server_id = ? AND p.period = ?
		GROUP BY p.track_id
		ORDER BY 4 DESC, 1`, serverID, period)
	if err != nil {
		return stmt, err
	}
	defer rows.Close()

	for rows.Next() {
		var line contract.StatementLine
		if err := rows.Scan(&line.TrackID, &line.Plays, &line.TotalMsPlayed, &line.AmountMicros); err != nil {
			return stmt, err
		}
		stmt.Lines = append(stmt.Lines, line)
		stmt.TotalPlays += line.Plays
		stmt.TotalMicros += line.AmountMicros
	}
	return stmt, rows.Err()
}
