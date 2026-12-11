package main

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
	"github.com/markpawl/allhands-fairstream/internal/store"
)

const centralSchema = `
CREATE TABLE IF NOT EXISTS nodes (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  base_url     TEXT NOT NULL,
  sync_url     TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'offline',
  cursor       INTEGER NOT NULL DEFAULT 0,
  last_sync_at INTEGER,
  last_error   TEXT
);

CREATE TABLE IF NOT EXISTS tracks (
  id          TEXT PRIMARY KEY,
  node_id     TEXT NOT NULL,
  title       TEXT NOT NULL,
  artist_name TEXT NOT NULL,
  album       TEXT,
  duration_ms INTEGER NOT NULL,
  media_path  TEXT NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS tracks_node ON tracks(node_id);
CREATE INDEX IF NOT EXISTS tracks_title ON tracks(title);

CREATE TABLE IF NOT EXISTS users (
  id         TEXT PRIMARY KEY,
  email      TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credentials (
  id          TEXT PRIMARY KEY,
  user_id     TEXT NOT NULL,
  kind        TEXT NOT NULL,
  secret_hash TEXT NOT NULL,
  created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS credentials_user ON credentials(user_id);

CREATE TABLE IF NOT EXISTS sessions (
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
`

type centralStore struct{ db *sql.DB }

func openCentral(path string) (*centralStore, error) {
	db, err := store.Open(path, centralSchema)
	if err != nil {
		return nil, err
	}
	return &centralStore{db: db}, nil
}

func (s *centralStore) close() error { return s.db.Close() }

type nodeRow struct {
	ID         string
	Name       string
	BaseURL    string
	SyncURL    string
	Status     string
	Cursor     int64
	LastSyncAt *int64
	LastError  *string
}

func (s *centralStore) upsertNode(n nodeRow) error {
	_, err := s.db.Exec(`
		INSERT INTO nodes (id, name, base_url, sync_url, status)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
		  name = excluded.name,
		  base_url = excluded.base_url,
		  sync_url = CASE WHEN excluded.sync_url = '' THEN nodes.sync_url ELSE excluded.sync_url END`,
		n.ID, n.Name, n.BaseURL, n.SyncURL, n.Status)
	return err
}

func (s *centralStore) nodes() ([]nodeRow, error) {
	rows, err := s.db.Query(`SELECT id, name, base_url, sync_url, status, cursor, last_sync_at, last_error FROM nodes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []nodeRow
	for rows.Next() {
		var n nodeRow
		if err := rows.Scan(&n.ID, &n.Name, &n.BaseURL, &n.SyncURL, &n.Status, &n.Cursor, &n.LastSyncAt, &n.LastError); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *centralStore) setNodeStatus(id, status string, lastError *string) error {
	_, err := s.db.Exec(
		`UPDATE nodes SET status = ?, last_error = ?, last_sync_at = ? WHERE id = ?`,
		status, lastError, time.Now().UnixMilli(), id)
	return err
}

func (s *centralStore) setCursor(id string, cursor int64) error {
	_, err := s.db.Exec(`UPDATE nodes SET cursor = ? WHERE id = ?`, cursor, id)
	return err
}

func (s *centralStore) applyCatalog(nodeID string, tracks []contract.CatalogTrack) error {
	return store.Tx(s.db, func(tx *sql.Tx) error {
		for _, t := range tracks {
			_, err := tx.Exec(`
				INSERT INTO tracks (id, node_id, title, artist_name, album, duration_ms, media_path, updated_at, deleted)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET
				  node_id = excluded.node_id, title = excluded.title, artist_name = excluded.artist_name,
				  album = excluded.album, duration_ms = excluded.duration_ms, media_path = excluded.media_path,
				  updated_at = excluded.updated_at, deleted = excluded.deleted`,
				t.ID, nodeID, t.Title, t.ArtistName, t.Album, t.DurationMs, t.MediaPath, t.UpdatedAt, t.Deleted)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *centralStore) search(q string) ([]contract.TrackResult, error) {
	query := `
		SELECT t.id, t.node_id, n.name, t.title, t.artist_name, t.album, t.duration_ms, t.media_path, n.base_url, n.status
		FROM tracks t JOIN nodes n ON n.id = t.node_id
		WHERE t.deleted = 0`
	args := []any{}

	if q != "" {
		like := "%" + strings.ToLower(q) + "%"
		query += ` AND (LOWER(t.title) LIKE ? OR LOWER(t.artist_name) LIKE ? OR LOWER(IFNULL(t.album, '')) LIKE ?)`
		args = append(args, like, like, like)
	}
	query += ` ORDER BY CASE n.status WHEN 'online' THEN 0 ELSE 1 END, t.title LIMIT 50`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := []contract.TrackResult{}
	for rows.Next() {
		var r contract.TrackResult
		var mediaPath, baseURL, status string
		if err := rows.Scan(&r.ID, &r.NodeID, &r.NodeName, &r.Title, &r.ArtistName, &r.Album,
			&r.DurationMs, &mediaPath, &baseURL, &status); err != nil {
			return nil, err
		}
		r.StreamURL = strings.TrimSuffix(baseURL, "/") + mediaPath
		r.Available = status == string(contract.NodeOnline)
		results = append(results, r)
	}
	return results, rows.Err()
}

func (s *centralStore) nodeForTrack(trackID string) (nodeRow, bool, error) {
	var n nodeRow
	err := s.db.QueryRow(`
		SELECT n.id, n.name, n.base_url, n.sync_url, n.status, n.cursor, n.last_sync_at, n.last_error
		FROM nodes n JOIN tracks t ON t.node_id = n.id
		WHERE t.id = ? AND t.deleted = 0`, trackID).
		Scan(&n.ID, &n.Name, &n.BaseURL, &n.SyncURL, &n.Status, &n.Cursor, &n.LastSyncAt, &n.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nodeRow{}, false, nil
	}
	return n, err == nil, err
}
