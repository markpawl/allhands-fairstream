package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

// adminStatus is what the artist dashboard shows at a glance.
func (a *app) adminStatus(w http.ResponseWriter, r *http.Request) {
	tracks, err := a.store.allTracks()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	pending, err := a.store.outboxSize()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	live := 0
	for _, t := range tracks {
		if !t.Deleted {
			live++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"node": map[string]string{
			"id": a.nodeID, "name": a.nodeName, "publicUrl": a.publicURL,
		},
		"tracks":       live,
		"outbox":       pending,
		"accountingOn": a.accountingURL != "",
	})
}

func (a *app) adminTracks(w http.ResponseWriter, r *http.Request) {
	tracks, err := a.store.allTracks()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	out := make([]map[string]any, 0, len(tracks))
	for _, t := range tracks {
		out = append(out, map[string]any{
			"id": t.ID, "title": t.Title, "artistName": t.ArtistName, "album": t.Album,
			"durationMs": t.DurationMs, "updatedAt": t.UpdatedAt, "deleted": t.Deleted,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": out})
}

// adminStatement proxies to accounting so the browser never talks to the
// accounting service directly.
func (a *app) adminStatement(w http.ResponseWriter, r *http.Request) {
	if a.accountingURL == "" {
		writeJSON(w, http.StatusOK, contract.Statement{
			ServerID: a.nodeID, Period: r.URL.Query().Get("period"),
			Lines: []contract.StatementLine{},
		})
		return
	}

	period := r.URL.Query().Get("period")
	if period == "" {
		period = time.Now().UTC().Format("2006-01")
	}

	req, err := http.NewRequest(http.MethodGet,
		a.accountingURL+"/v1/statements/"+a.nodeID+"?period="+period, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "accounting unreachable"})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
		return
	}

	var statement contract.Statement
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&statement); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "bad statement from accounting"})
		return
	}

	// Accounting only knows track ids; the catalog lives here.
	tracks, err := a.store.allTracks()
	if err == nil {
		titles := make(map[string]string, len(tracks))
		for _, t := range tracks {
			titles[t.ID] = t.Title
		}
		for i := range statement.Lines {
			if title, ok := titles[statement.Lines[i].TrackID]; ok {
				statement.Lines[i].Title = &title
			}
		}
	}

	writeJSON(w, http.StatusOK, statement)
}

// serveDashboard serves the built React dashboard for this artist server.
func (a *app) serveDashboard(w http.ResponseWriter, r *http.Request) {
	root := a.dashboardRoot
	rest := strings.TrimPrefix(r.URL.Path, "/dashboard")
	rest = strings.TrimPrefix(rest, "/")

	file := filepath.Join(root, filepath.FromSlash(path.Clean("/"+rest)))
	if info, err := os.Stat(file); err == nil && !info.IsDir() {
		http.ServeFile(w, r, file)
		return
	}

	index := filepath.Join(root, "index.html")
	if _, err := os.Stat(index); err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "The dashboard is not built yet. Run: cd web/dashboard && npm install && npm run build\n")
		return
	}
	http.ServeFile(w, r, index)
}
