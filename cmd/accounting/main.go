// Command accounting owns play tokens and the money ledger.
//
// It is internal: it never needs a public port. Artist servers report plays
// here over signed batches, and central asks it to reserve tokens.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
	"github.com/markpawl/allhands-fairstream/internal/ledger"
)

type api struct {
	ledger *ledger.Ledger
}

func main() {
	port := env("PORT", "12002")
	dbPath := env("DB_PATH", "data/accounting/ledger.db")

	l, err := ledger.Open(dbPath, ledger.Config{
		PriceMicros:    envInt("TOKEN_PRICE_MICROS", 30_000),
		ArtistShareBPS: envInt("ARTIST_SHARE_BPS", 7000),
		ReservationTTL: time.Duration(envInt("RESERVATION_TTL_MINUTES", 5)) * time.Minute,
	}, chargeCard)
	if err != nil {
		log.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	// Dev bootstrap: in production a server enrols and receives its secret.
	if id, secret := os.Getenv("BOOTSTRAP_SERVER_ID"), os.Getenv("BOOTSTRAP_SERVER_SECRET"); id != "" && secret != "" {
		if err := l.BootstrapServer(id, id, secret); err != nil {
			log.Fatalf("bootstrap server: %v", err)
		}
	}

	a := &api{ledger: l}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/servers", a.enroll)
	mux.HandleFunc("POST /v1/accounts", a.createAccount)
	mux.HandleFunc("GET /v1/accounts/{id}", a.getAccount)
	mux.HandleFunc("POST /v1/accounts/{id}/topup", a.topup)
	mux.HandleFunc("POST /v1/accounts/{id}/auto-topup", a.autoTopup)
	mux.HandleFunc("POST /v1/play/authorize", a.authorize)
	mux.HandleFunc("POST /v1/play/release", a.release)
	mux.HandleFunc("POST /v1/play/verify", a.verify)
	mux.HandleFunc("POST /v1/events/batch", a.ingestBatch)
	mux.HandleFunc("GET /v1/statements/{serverId}", a.statement)
	mux.HandleFunc("GET /v1/ledger/invariants", a.invariants)

	go func() {
		for range time.Tick(30 * time.Second) {
			if n, err := l.Expire(); err != nil {
				log.Printf("expire reservations: %v", err)
			} else if n > 0 {
				log.Printf("released %d expired reservation(s)", n)
			}
		}
	}()

	log.Printf("accounting listening on :%s", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatal(err)
	}
}

// chargeCard is the payment boundary. Nothing is charged until a real
// processor replaces this, which is why it is the only place to change.
func chargeCard(cardRef string, amountMicros int64) error {
	if cardRef == "" {
		return errors.New("no payment method")
	}
	log.Printf("STUB charge %d micros for %s", amountMicros, cardRef)
	return nil
}

func (a *api) enroll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ID == "" {
		fail(w, http.StatusBadRequest, "id is required")
		return
	}
	secret, err := a.ledger.EnrollServer(in.ID, in.Name)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": in.ID, "secret": secret})
}

func (a *api) createAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ID == "" {
		fail(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Kind == "" {
		in.Kind = "listener"
	}
	acct, err := a.ledger.EnsureAccount(in.ID, in.Kind, in.Name)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (a *api) getAccount(w http.ResponseWriter, r *http.Request) {
	acct, ok, err := a.ledger.Account(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "account not found")
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (a *api) topup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tokens  int64  `json:"tokens"`
		CardRef string `json:"cardRef"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.CardRef == "" {
		in.CardRef = "card_default"
	}
	acct, err := a.ledger.Topup(r.PathValue("id"), in.Tokens, in.CardRef)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (a *api) autoTopup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled          bool   `json:"enabled"`
		Pack             int64  `json:"pack"`
		MonthlyCapMicros *int64 `json:"monthlyCapMicros"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.ledger.SetAutoTopup(r.PathValue("id"), in.Enabled, in.Pack, in.MonthlyCapMicros); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	acct, ok, err := a.ledger.Account(r.PathValue("id"))
	if err != nil || !ok {
		fail(w, http.StatusInternalServerError, "account not found")
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (a *api) authorize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccountID string `json:"accountId"`
		SessionID string `json:"sessionId"`
		TrackID   string `json:"trackId"`
		ServerID  string `json:"serverId"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.AccountID == "" || in.SessionID == "" || in.TrackID == "" || in.ServerID == "" {
		fail(w, http.StatusBadRequest, "accountId, sessionId, trackId and serverId are required")
		return
	}
	res, err := a.ledger.Authorize(in.AccountID, in.SessionID, in.TrackID, in.ServerID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *api) release(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccountID string `json:"accountId"`
		SessionID string `json:"sessionId"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.SessionID == "" {
		fail(w, http.StatusBadRequest, "sessionId is required")
		return
	}
	released, err := a.ledger.ReleaseFor(in.SessionID, in.AccountID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"released": released})
}

// verify is what the artist origin calls before serving a segment: the token is
// checked here, so an origin never has to trust the listener's client.
func (a *api) verify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SessionID string `json:"sessionId"`
		TrackID   string `json:"trackId"`
		ServerID  string `json:"serverId"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.SessionID == "" || in.TrackID == "" || in.ServerID == "" {
		fail(w, http.StatusBadRequest, "sessionId, trackId and serverId are required")
		return
	}
	valid, status, err := a.ledger.Session(in.SessionID, in.TrackID, in.ServerID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": valid, "status": status})
}

func (a *api) ingestBatch(w http.ResponseWriter, r *http.Request) {
	serverID := r.Header.Get("X-Server-Id")
	signature := r.Header.Get("X-Signature")
	if serverID == "" || signature == "" {
		fail(w, http.StatusUnauthorized, "missing signature")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		fail(w, http.StatusBadRequest, "unreadable body")
		return
	}

	secret, ok, err := a.ledger.ServerSecret(serverID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		fail(w, http.StatusUnauthorized, "unknown server")
		return
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		fail(w, http.StatusUnauthorized, "bad signature")
		return
	}

	var batch contract.PlayBatch
	if err := json.Unmarshal(body, &batch); err != nil {
		fail(w, http.StatusBadRequest, "invalid json")
		return
	}
	if batch.ServerID != "" && batch.ServerID != serverID {
		fail(w, http.StatusBadRequest, "batch serverId does not match signature")
		return
	}
	if len(batch.Events) > contract.MaxBatchEvents {
		fail(w, http.StatusRequestEntityTooLarge, "batch too large")
		return
	}

	receipt := contract.BatchReceipt{Rejected: []contract.RejectedEvent{}}
	for _, ev := range batch.Events {
		if reason := validate(ev); reason != "" {
			receipt.Rejected = append(receipt.Rejected, contract.RejectedEvent{ID: ev.ID, Reason: reason})
			_ = a.ledger.RejectEvent(serverID, ev.ID, reason)
			continue
		}

		seen, err := a.ledger.HasEvent(ev.ID)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if seen {
			receipt.Duplicates++
			continue
		}

		if err := a.ledger.AcceptEvent(serverID, ev); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		receipt.Accepted++

		// Accounting is the only authority on whether a play is billable.
		if ev.MsPlayed >= contract.BillableThresholdMs(ev.ReportedDurationMs) {
			if _, err := a.ledger.Capture(ev.ID, ev.SessionID, serverID, ev.TrackID, periodOf(ev.StartedAt)); err != nil {
				log.Printf("capture %s: %v", ev.ID, err)
			}
		} else if _, err := a.ledger.Release(ev.SessionID); err != nil {
			log.Printf("release %s: %v", ev.ID, err)
		}
	}

	writeJSON(w, http.StatusOK, receipt)
}

func validate(ev contract.PlayEvent) string {
	switch {
	case ev.ID == "":
		return "missing_id"
	case ev.SessionID == "":
		return "missing_session"
	case ev.TrackID == "":
		return "missing_track"
	case ev.ReportedDurationMs <= 0:
		return "invalid_duration"
	case ev.MsPlayed < 0:
		return "invalid_ms_played"
	case ev.MsPlayed > ev.ReportedDurationMs+5_000:
		return "invalid_ms_played"
	case ev.StartedAt <= 0:
		return "invalid_started_at"
	case ev.StartedAt > time.Now().Add(time.Hour).UnixMilli():
		return "invalid_started_at"
	case ev.StartedAt < time.Now().AddDate(0, 0, -90).UnixMilli():
		return "stale_event"
	}
	return ""
}

func periodOf(startedAt int64) string {
	return time.UnixMilli(startedAt).UTC().Format("2006-01")
}

func (a *api) statement(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = time.Now().UTC().Format("2006-01")
	}
	stmt, err := a.ledger.Statement(r.PathValue("serverId"), period)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stmt)
}

func (a *api) invariants(w http.ResponseWriter, r *http.Request) {
	inv, err := a.ledger.Invariants()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, "invalid json")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}
