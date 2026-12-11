package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/ledger"
)

type ctxKey int

const userKey ctxKey = 0

func withUser(ctx context.Context, u user) context.Context {
	return context.WithValue(ctx, userKey, u)
}

func userFrom(ctx context.Context) user {
	u, _ := ctx.Value(userKey).(user)
	return u
}

// walletAccount maps an identity in central to a wallet in accounting.
// Identity and money stay in separate services.
func walletAccount(u user) string { return "listener:" + u.ID }

// accounting calls the internal ledger service.
func (a *app) accounting(method, path string, body any, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, a.accountingURL+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, fmt.Errorf("accounting unreachable: %w", err)
	}
	defer resp.Body.Close()

	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil && resp.StatusCode == http.StatusOK {
			return resp.StatusCode, fmt.Errorf("bad accounting response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// ensureWallet creates the listener's wallet on first use.
func (a *app) ensureWallet(u user) (ledger.Account, error) {
	var acct ledger.Account
	status, err := a.accounting(http.MethodPost, "/v1/accounts", map[string]string{
		"id": walletAccount(u), "kind": "listener", "name": u.Email,
	}, &acct)
	if err != nil {
		return acct, err
	}
	if status != http.StatusOK {
		return acct, fmt.Errorf("accounting returned %d", status)
	}
	return acct, nil
}

// me returns the signed-in identity and its wallet in one round trip.
func (a *app) me(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	acct, err := a.ensureWallet(u)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"user": u, "wallet": nil, "walletError": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "wallet": acct})
}

func (a *app) topup(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var in struct {
		Tokens  int64  `json:"tokens"`
		CardRef string `json:"cardRef"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Tokens <= 0 {
		in.Tokens = 20
	}

	if _, err := a.ensureWallet(u); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}

	var acct ledger.Account
	status, err := a.accounting(http.MethodPost, "/v1/accounts/"+walletAccount(u)+"/topup",
		map[string]any{"tokens": in.Tokens, "cardRef": in.CardRef}, &acct)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, "top-up failed")
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (a *app) autoTopup(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var in struct {
		Enabled          bool   `json:"enabled"`
		Pack             int64  `json:"pack"`
		MonthlyCapMicros *int64 `json:"monthlyCapMicros"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Pack <= 0 {
		in.Pack = 20
	}

	if _, err := a.ensureWallet(u); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}

	var acct ledger.Account
	status, err := a.accounting(http.MethodPost, "/v1/accounts/"+walletAccount(u)+"/auto-topup", in, &acct)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, "could not update auto top-up")
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

// play authorises one play against the listener's wallet.
//
// This is the spending decision, not the playback decision: the artist
// server still decides whether it will serve the track.
func (a *app) play(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var in struct {
		TrackID   string `json:"trackId"`
		SessionID string `json:"sessionId"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.TrackID == "" || in.SessionID == "" {
		fail(w, http.StatusBadRequest, "trackId and sessionId are required")
		return
	}

	if _, err := a.ensureWallet(u); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}

	node, ok, err := a.store.nodeForTrack(in.TrackID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "track not found")
		return
	}

	var res ledger.AuthorizeResult
	status, err := a.accounting(http.MethodPost, "/v1/play/authorize", map[string]string{
		"accountId": walletAccount(u),
		"sessionId": in.SessionID,
		"trackId":   in.TrackID,
		"serverId":  node.ID,
	}, &res)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, "authorization failed")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// skip hands a held token back when the listener leaves before the play
// counts. Releasing an already captured session is a no-op.
func (a *app) skip(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var in struct {
		SessionID string `json:"sessionId"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.SessionID == "" {
		fail(w, http.StatusBadRequest, "sessionId is required")
		return
	}

	var out struct {
		Released bool `json:"released"`
	}
	status, err := a.accounting(http.MethodPost, "/v1/play/release", map[string]string{
		"accountId": walletAccount(u),
		"sessionId": in.SessionID,
	}, &out)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, "release failed")
		return
	}
	writeJSON(w, http.StatusOK, out)
}
