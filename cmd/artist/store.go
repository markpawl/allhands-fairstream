package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
	"github.com/markpawl/allhands-fairstream/internal/store"
)

const artistSchema = `
CREATE TABLE IF NOT EXISTS tracks (
  id          TEXT PRIMARY KEY,
  title       TEXT NOT NULL,
  artist_name TEXT NOT NULL,
  album       TEXT,
  duration_ms INTEGER NOT NULL,
  media_path  TEXT NOT NULL,
  segments    TEXT NOT NULL,
  seq         INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS tracks_seq ON tracks(seq);

CREATE TABLE IF NOT EXISTS counters (
  name  TEXT PRIMARY KEY,
  value INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS outbox (
  id              TEXT PRIMARY KEY,
  payload         TEXT NOT NULL,
  attempts        INTEGER NOT NULL DEFAULT 0,
	next_attempt_at INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL
);
`

type Segment struct {
	Name       string `json:"name"`
	DurationMs int64  `json:"durationMs"`
}

type Track struct {
	ID         string
	Title      string
	ArtistName string
	Album      *string
	DurationMs int64
	MediaPath  string
	Segments   []Segment
	Seq        int64
	UpdatedAt  int64
	Deleted    bool
}

type store_ struct{ db *sql.DB }

func openStore(path string) (*store_, error) {
	db, err := store.Open(path, artistSchema)
	if err != nil {
		return nil, err
	}
	return &store_{db: db}, nil
}

func (s *store_) close() error { return s.db.Close() }

func (s *store_) nextSeq(tx *sql.Tx) (int64, error) {
	if _, err := tx.Exec(
		`INSERT INTO counters (name, value) VALUES ('seq', 0) ON CONFLICT (name) DO NOTHING`,
	); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE counters SET value = value + 1 WHERE name = 'seq'`); err != nil {
		return 0, err
	}
	var seq int64
	err := tx.QueryRow(`SELECT value FROM counters WHERE name = 'seq'`).Scan(&seq)
	return seq, err
}

func (s *store_) saveTrack(t Track) error {
	segments, err := json.Marshal(t.Segments)
	if err != nil {
		return err
	}

	return store.Tx(s.db, func(tx *sql.Tx) error {
		seq, err := s.nextSeq(tx)
		if err != nil {
			return err
		}
		t.Seq = seq
		t.UpdatedAt = time.Now().UnixMilli()
		_, err = tx.Exec(`
			INSERT INTO tracks (id, title, artist_name, album, duration_ms, media_path, segments, seq, updated_at, deleted)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
			ON CONFLICT (id) DO UPDATE SET
			  title = excluded.title, artist_name = excluded.artist_name, album = excluded.album,
			  duration_ms = excluded.duration_ms, media_path = excluded.media_path,
			  segments = excluded.segments, seq = excluded.seq, updated_at = excluded.updated_at,
			  deleted = 0`,
			t.ID, t.Title, t.ArtistName, t.Album, t.DurationMs, t.MediaPath, string(segments), seq, t.UpdatedAt,
		)
		return err
	})
}

func (s *store_) deleteTrack(id string) error {
	return store.Tx(s.db, func(tx *sql.Tx) error {
		seq, err := s.nextSeq(tx)
		if err != nil {
			return err
		}
		_, err = tx.Exec(
			`UPDATE tracks SET deleted = 1, seq = ?, updated_at = ? WHERE id = ?`,
			seq, time.Now().UnixMilli(), id,
		)
		return err
	})
}

func (s *store_) getTrack(id string) (Track, bool, error) {
	var t Track
	var segments string
	var deleted int
	err := s.db.QueryRow(`
		SELECT id, title, artist_name, album, duration_ms, media_path, segments, seq, updated_at, deleted
		FROM tracks WHERE id = ?`, id).
		Scan(&t.ID, &t.Title, &t.ArtistName, &t.Album, &t.DurationMs, &t.MediaPath,
			&segments, &t.Seq, &t.UpdatedAt, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return Track{}, false, nil
	}
	if err != nil {
		return Track{}, false, err
	}
	t.Deleted = deleted != 0
	if err := json.Unmarshal([]byte(segments), &t.Segments); err != nil {
		return Track{}, false, err
	}
	return t, true, nil
}

// changes returns the feed page after `since`. The cursor is the sequence
// number, which is why a rewind or a retry is safe.
func (s *store_) changes(since int64, limit int) (contract.CatalogPage, error) {
	rows, err := s.db.Query(`
		SELECT id, title, artist_name, album, duration_ms, media_path, seq, updated_at, deleted
		FROM tracks WHERE seq > ? ORDER BY seq LIMIT ?`, since, limit+1)
	if err != nil {
		return contract.CatalogPage{}, err
	}
	defer rows.Close()

	type row struct {
		seq   int64
		track contract.CatalogTrack
	}
	var scanned []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.track.ID, &r.track.Title, &r.track.ArtistName, &r.track.Album,
			&r.track.DurationMs, &r.track.MediaPath, &r.seq, &r.track.UpdatedAt, &r.track.Deleted); err != nil {
			return contract.CatalogPage{}, err
		}
		scanned = append(scanned, r)
	}
	if err := rows.Err(); err != nil {
		return contract.CatalogPage{}, err
	}

	page := contract.CatalogPage{Tracks: []contract.CatalogTrack{}, Cursor: since}
	if len(scanned) > limit {
		scanned = scanned[:limit]
		page.HasMore = true
	}
	for _, r := range scanned {
		page.Tracks = append(page.Tracks, r.track)
		page.Cursor = r.seq
	}
	return page, nil
}

func (s *store_) allTracks() ([]Track, error) {
	rows, err := s.db.Query(`
SELECT id, title, artist_name, album, duration_ms, media_path, segments, seq, updated_at, deleted
FROM tracks ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Track
	for rows.Next() {
		var t Track
		var segments string
		var deleted int
		if err := rows.Scan(&t.ID, &t.Title, &t.ArtistName, &t.Album, &t.DurationMs, &t.MediaPath,
			&segments, &t.Seq, &t.UpdatedAt, &deleted); err != nil {
			return nil, err
		}
		t.Deleted = deleted != 0
		if err := json.Unmarshal([]byte(segments), &t.Segments); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type outboxRow struct {
	ID       string
	Payload  string
	Attempts int
}

func (s *store_) enqueue(event contract.PlayEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO outbox (id, payload, attempts, next_attempt_at, created_at)
		VALUES (?, ?, 0, ?, ?)
		ON CONFLICT (id) DO NOTHING`,
		event.ID, string(payload), time.Now().UnixMilli(), time.Now().UnixMilli())
	return err
}

func (s *store_) pending(limit int) ([]outboxRow, error) {
	rows, err := s.db.Query(`
		SELECT id, payload, attempts FROM outbox
		WHERE next_attempt_at <= ? ORDER BY created_at LIMIT ?`,
		time.Now().UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.ID, &r.Payload, &r.Attempts); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *store_) sent(ids []string) error {
	for _, id := range ids {
		if _, err := s.db.Exec(`DELETE FROM outbox WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *store_) failed(id string, attempts int) error {
	backoff := time.Duration(1<<min(attempts, 6)) * 5 * time.Second
	_, err := s.db.Exec(
		`UPDATE outbox SET attempts = ?, next_attempt_at = ? WHERE id = ?`,
		attempts+1, time.Now().Add(backoff).UnixMilli(), id)
	return err
}

func (s *store_) outboxSize() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&n)
	return n, err
}
