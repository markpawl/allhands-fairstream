package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSessionAllowedAsksAccountingOnce(t *testing.T) {
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		var in struct {
			SessionID string `json:"sessionId"`
			TrackID   string `json:"trackId"`
			ServerID  string `json:"serverId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Errorf("decode: %v", err)
		}
		if in.TrackID != "track-1" || in.ServerID != "artist-1" {
			t.Errorf("unexpected verify request: %+v", in)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"valid": in.SessionID == "good"})
	}))
	defer srv.Close()

	a := &app{nodeID: "artist-1", accountingURL: srv.URL, sessions: newSessionCache()}

	for i := 0; i < 3; i++ {
		if !a.sessionAllowed("good", "track-1") {
			t.Fatalf("call %d: expected the session to be allowed", i)
		}
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("expected one verification for repeated segments, got %d", got)
	}

	if a.sessionAllowed("bad", "track-1") {
		t.Fatal("accounting rejected the session but the origin served it")
	}
}

func TestSessionAllowedFailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	a := &app{nodeID: "artist-1", accountingURL: srv.URL, sessions: newSessionCache()}
	if a.sessionAllowed("sess", "track-1") {
		t.Fatal("an accounting error must not open the gate")
	}

	dead := &app{nodeID: "artist-1", accountingURL: "http://127.0.0.1:1", sessions: newSessionCache()}
	if dead.sessionAllowed("sess", "track-1") {
		t.Fatal("an unreachable accounting service must not open the gate")
	}
}

func TestSessionAllowedWithoutAccounting(t *testing.T) {
	a := &app{nodeID: "artist-1", sessions: newSessionCache()}
	if !a.sessionAllowed("anything", "track-1") {
		t.Fatal("a node with no accounting is a plain catalogue server")
	}
	if a.sessionAllowed("", "track-1") {
		t.Fatal("an empty session id is never a session")
	}
}
