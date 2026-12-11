package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

// renderPlaylist writes the media playlist with the session id carried on
// every URI, so each segment request can be attributed to one play.
func renderPlaylist(t Track, session string) string {
	suffix := ""
	if session != "" {
		suffix = "?s=" + session
	}

	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n")
	b.WriteString(fmt.Sprintf("#EXT-X-TARGETDURATION:%d\n", targetDuration(t.Segments)))
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	b.WriteString(fmt.Sprintf("#EXT-X-MAP:URI=\"init.mp4%s\"\n", suffix))
	for _, seg := range t.Segments {
		b.WriteString(fmt.Sprintf("#EXTINF:%.3f,\n%s%s\n", float64(seg.DurationMs)/1000, seg.Name, suffix))
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

func targetDuration(segments []Segment) int64 {
	var max int64
	for _, s := range segments {
		if s.DurationMs > max {
			max = s.DurationMs
		}
	}
	secs := (max + 999) / 1000
	if secs < 1 {
		return 1
	}
	return secs
}

func (a *app) handleMaster(w http.ResponseWriter, r *http.Request) {
	track, ok, err := a.store.getTrack(r.PathValue("trackId"))
	if err != nil {
		http.Error(w, "store error", http.StatusInternalServerError)
		return
	}
	if !ok || track.Deleted {
		http.Error(w, "no such track", http.StatusNotFound)
		return
	}

	session := r.URL.Query().Get("s")
	if !a.sessionAllowed(session, track.ID) {
		http.Error(w, "play session not authorized", http.StatusPaymentRequired)
		return
	}

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(renderPlaylist(track, session)))
}

func (a *app) handleSegment(w http.ResponseWriter, r *http.Request) {
	track, ok, err := a.store.getTrack(r.PathValue("trackId"))
	if err != nil {
		http.Error(w, "store error", http.StatusInternalServerError)
		return
	}
	if !ok || track.Deleted {
		http.Error(w, "no such track", http.StatusNotFound)
		return
	}

	name := r.PathValue("segment")
	if strings.ContainsAny(name, `/\`) {
		http.Error(w, "bad segment", http.StatusBadRequest)
		return
	}

	session := r.URL.Query().Get("s")
	if !a.sessionAllowed(session, track.ID) {
		http.Error(w, "play session not authorized", http.StatusPaymentRequired)
		return
	}

	// Only files the ingest produced may be served.
	var durationMs int64
	found := name == "init.mp4"
	if found {
		durationMs = 0
	}
	for _, seg := range track.Segments {
		if seg.Name == name {
			found = true
			durationMs = seg.DurationMs
			break
		}
	}
	if !found {
		http.Error(w, "no such segment", http.StatusNotFound)
		return
	}

	path := filepath.Join(a.dataDir, "media", track.ID, name)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, path)

	if durationMs > 0 {
		a.tracker.Observe(track.ID, session, fingerprint(r), durationMs, track.DurationMs)
	}
}

// fingerprint is a pseudonymous listener hash; the raw address is never stored.
func fingerprint(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	sum := sha256.Sum256([]byte(ip + "|" + r.UserAgent()))
	return hex.EncodeToString(sum[:16])
}

func (a *app) handleCatalog(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > contract.DefaultCatalogPage {
		limit = contract.DefaultCatalogPage
	}

	page, err := a.store.changes(since, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, page)
}
