package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"
)

// sessionTTL keeps the per-segment check off accounting's back. A listener
// fetching eight segments makes one verification, not eight.
const sessionTTL = 30 * time.Second

type sessionEntry struct {
	trackID string
	allowed bool
	expires time.Time
}

type sessionCache struct {
	mu      sync.Mutex
	entries map[string]sessionEntry
}

func newSessionCache() *sessionCache {
	return &sessionCache{entries: make(map[string]sessionEntry)}
}

func (c *sessionCache) get(sessionID, trackID string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[sessionID]
	if !ok || entry.trackID != trackID || time.Now().After(entry.expires) {
		return false, false
	}
	return entry.allowed, true
}

func (c *sessionCache) put(sessionID, trackID string, allowed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) > 10_000 {
		c.entries = make(map[string]sessionEntry)
	}
	c.entries[sessionID] = sessionEntry{trackID: trackID, allowed: allowed, expires: time.Now().Add(sessionTTL)}
}

// sessionAllowed is the playback decision. A session id is only good for the
// track it was bought for, and only while accounting still says so.
func (a *app) sessionAllowed(sessionID, trackID string) bool {
	if sessionID == "" {
		return false
	}
	if allowed, hit := a.sessions.get(sessionID, trackID); hit {
		return allowed
	}

	// A node running without accounting is a local catalogue server, not a
	// storefront: there is nothing to charge and nothing to check.
	if a.accountingURL == "" {
		return true
	}

	body, err := json.Marshal(map[string]string{
		"sessionId": sessionID,
		"trackId":   trackID,
		"serverId":  a.nodeID,
	})
	if err != nil {
		log.Printf("encode verify: %v", err)
		return false
	}

	req, err := http.NewRequest(http.MethodPost, a.accountingURL+"/v1/play/verify", bytes.NewReader(body))
	if err != nil {
		log.Printf("build verify: %v", err)
		return false
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		log.Printf("verify session %s: %v", sessionID, err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("verify session %s: accounting returned %s", sessionID, resp.Status)
		return false
	}

	var out struct {
		Valid bool `json:"valid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		log.Printf("decode verify: %v", err)
		return false
	}

	a.sessions.put(sessionID, trackID, out.Valid)
	return out.Valid
}
