// Command artist is an artist-owned media origin.
//
// It owns the catalog and the audio, streams directly to listeners, and
// decides locally whether to serve a track. It never learns who is listening.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
	"github.com/markpawl/allhands-fairstream/internal/plays"
)

type app struct {
	store     *store_
	dataDir   string
	nodeID    string
	nodeName  string
	publicURL string
	tracker   *plays.Tracker

	accountingURL    string
	accountingSecret string
	dashboardRoot    string

	pushURL    string
	syncSecret string

	dashUser string
	dashPass string

	sessions *sessionCache
}

func main() {
	dataDir := env("DATA_DIR", "data/artist")

	st, err := openStore(env("DB_PATH", dataDir+"/artist.db"))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.close()

	a := &app{
		store:            st,
		dataDir:          dataDir,
		nodeID:           env("NODE_ID", "artist-1"),
		nodeName:         env("NODE_NAME", "Artist One"),
		publicURL:        strings.TrimSuffix(env("PUBLIC_URL", "http://127.0.0.1:12001"), "/"),
		accountingURL:    strings.TrimSuffix(env("ACCOUNTING_URL", ""), "/"),
		accountingSecret: env("ACCOUNTING_SECRET", ""),
		dashboardRoot:    env("DASHBOARD_ROOT", "web/dashboard/dist"),
		pushURL:          env("PUSH_URL", ""),
		sessions:         newSessionCache(),
		dashUser:         env("DASHBOARD_USER", ""),
		dashPass:         env("DASHBOARD_PASSWORD", ""),
		syncSecret:       env("SYNC_SECRET", ""),
	}
	a.tracker = plays.New(func(ev contract.PlayEvent) error {
		if err := a.store.enqueue(ev); err != nil {
			log.Printf("queue play %s: %v", ev.ID, err)
			return err
		}
		return nil
	})

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "ingest":
			if err := runIngest(st, dataDir, env("FFMPEG", "ffmpeg"), os.Args[2:]); err != nil {
				log.Fatalf("ingest: %v", err)
			}
			return
		case "delete":
			if len(os.Args) < 3 {
				log.Fatal("usage: artist delete <trackId>")
			}
			if err := st.deleteTrack(os.Args[2]); err != nil {
				log.Fatalf("delete: %v", err)
			}
			fmt.Println("withdrew", os.Args[2])
			return
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		pending, _ := st.outboxSize()
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok", "node": a.nodeID, "outbox": pending,
		})
	})
	mux.HandleFunc("GET /catalog", a.handleCatalog)
	mux.HandleFunc("GET /admin/status", a.ownerOnly(a.adminStatus))
	mux.HandleFunc("GET /admin/tracks", a.ownerOnly(a.adminTracks))
	mux.HandleFunc("GET /admin/statement", a.ownerOnly(a.adminStatement))
	mux.HandleFunc("/dashboard/", a.ownerOnly(a.serveDashboard))
	mux.HandleFunc("GET /media/{trackId}/master.m3u8", a.handleMaster)
	mux.HandleFunc("GET /media/{trackId}/{segment}", a.handleSegment)

	a.warnOpenDashboard()

	go a.flushLoop()
	if a.pushURL != "" {
		go a.pushLoop()
	}
	go func() {
		for range time.Tick(10 * time.Minute) {
			a.tracker.Forget(2 * time.Hour)
		}
	}()

	log.Printf("artist %s (%s) listening on :%s, public origin %s",
		a.nodeID, a.nodeName, env("PORT", "12001"), a.publicURL)
	if err := http.ListenAndServe(":"+env("PORT", "12001"), cors(mux)); err != nil {
		log.Fatal(err)
	}
}

// flushLoop reports plays to accounting. Failures stay in the outbox and are
// retried with backoff, so an accounting outage cannot lose a play.
func (a *app) flushLoop() {
	for range time.Tick(5 * time.Second) {
		a.flushOnce()
	}
}

func (a *app) flushOnce() {
	if a.accountingURL == "" || a.accountingSecret == "" {
		return
	}

	rows, err := a.store.pending(100)
	if err != nil {
		log.Printf("read outbox: %v", err)
		return
	}
	if len(rows) == 0 {
		return
	}

	batch := contract.PlayBatch{BatchID: newID(), ServerID: a.nodeID, Events: []contract.PlayEvent{}}
	for _, row := range rows {
		var ev contract.PlayEvent
		if err := json.Unmarshal([]byte(row.Payload), &ev); err != nil {
			log.Printf("drop malformed outbox row %s: %v", row.ID, err)
			_ = a.store.sent([]string{row.ID})
			continue
		}
		batch.Events = append(batch.Events, ev)
	}
	if len(batch.Events) == 0 {
		return
	}

	body, err := json.Marshal(batch)
	if err != nil {
		log.Printf("encode batch: %v", err)
		return
	}

	mac := hmac.New(sha256.New, []byte(a.accountingSecret))
	mac.Write(body)

	req, err := http.NewRequest(http.MethodPost, a.accountingURL+"/v1/events/batch", bytes.NewReader(body))
	if err != nil {
		log.Printf("build request: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Server-Id", a.nodeID)
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))

	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		a.failBatch(rows, err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		a.failBatch(rows, fmt.Sprintf("%s: %s", resp.Status, strings.TrimSpace(string(msg))))
		return
	}

	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if err := a.store.sent(ids); err != nil {
		log.Printf("clear outbox: %v", err)
		return
	}
	log.Printf("reported %d play(s) to accounting", len(ids))
}

func (a *app) failBatch(rows []outboxRow, reason string) {
	log.Printf("accounting rejected batch: %s", reason)
	for _, row := range rows {
		if err := a.store.failed(row.ID, row.Attempts); err != nil {
			log.Printf("mark failed %s: %v", row.ID, err)
		}
	}
}

// pushLoop lets an artist server behind NAT publish without central reaching in.
func (a *app) pushLoop() {
	var cursor int64
	for {
		page, err := a.store.changes(cursor, contract.DefaultCatalogPage)
		if err != nil {
			log.Printf("push: read feed: %v", err)
			time.Sleep(10 * time.Second)
			continue
		}
		if len(page.Tracks) > 0 {
			if err := a.pushPage(page); err != nil {
				log.Printf("push: %v", err)
				time.Sleep(10 * time.Second)
				continue
			}
			cursor = page.Cursor
			log.Printf("pushed %d catalog change(s) to central", len(page.Tracks))
		}
		if !page.HasMore {
			time.Sleep(10 * time.Second)
		}
	}
}

func (a *app) pushPage(page contract.CatalogPage) error {
	payload, err := json.Marshal(map[string]any{
		"nodeId":  a.nodeID,
		"name":    a.nodeName,
		"baseUrl": a.publicURL,
		"catalog": page,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, a.pushURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.syncSecret != "" {
		req.Header.Set("X-Sync-Secret", a.syncSecret)
	}

	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

// cors lets the fan app, served from the index origin, fetch media here.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
