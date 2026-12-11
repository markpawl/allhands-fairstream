package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

// syncLoop pulls catalogs from nodes that can be reached directly.
//
// A node with no sync URL is push-only: it lives behind NAT and posts its
// own pages, which is how a laptop-hosted artist server participates.
func (a *app) syncLoop() {
	for range time.Tick(10 * time.Second) {
		a.syncAll()
	}
}

func (a *app) syncAll() {
	nodes, err := a.store.nodes()
	if err != nil {
		log.Printf("sync: list nodes: %v", err)
		return
	}
	for _, n := range nodes {
		if n.SyncURL == "" {
			continue
		}
		a.syncNode(n)
	}
}

func (a *app) syncNode(n nodeRow) {
	cursor := n.Cursor

	for page := 0; page < 20; page++ {
		url := fmt.Sprintf("%s/catalog?since=%d&limit=%d", n.SyncURL, cursor, contract.DefaultCatalogPage)

		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			a.markOffline(n.ID, err)
			return
		}

		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			a.markOffline(n.ID, err)
			return
		}

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			resp.Body.Close()
			a.markOffline(n.ID, fmt.Errorf("%s: %s", resp.Status, body))
			return
		}

		var result contract.CatalogPage
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result)
		resp.Body.Close()
		if err != nil {
			a.markOffline(n.ID, err)
			return
		}

		if err := a.store.applyCatalog(n.ID, result.Tracks); err != nil {
			a.markOffline(n.ID, err)
			return
		}
		if result.Cursor != cursor {
			cursor = result.Cursor
			if err := a.store.setCursor(n.ID, cursor); err != nil {
				log.Printf("sync: save cursor: %v", err)
			}
		}

		if !result.HasMore || len(result.Tracks) == 0 {
			break
		}
	}

	if err := a.store.setNodeStatus(n.ID, string(contract.NodeOnline), nil); err != nil {
		log.Printf("sync: mark online: %v", err)
	}
}

func (a *app) markOffline(nodeID string, cause error) {
	msg := cause.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	log.Printf("node %s offline: %s", nodeID, msg)
	_ = a.store.setNodeStatus(nodeID, string(contract.NodeOffline), &msg)
}

// pushCatalog accepts a catalog page from a node that cannot be reached
// inbound. The payload is the same shape the pull path reads.
func (a *app) pushCatalog(w http.ResponseWriter, r *http.Request) {
	if a.syncSecret != "" && r.Header.Get("X-Sync-Secret") != a.syncSecret {
		fail(w, http.StatusUnauthorized, "bad sync secret")
		return
	}

	var in struct {
		NodeID  string               `json:"nodeId"`
		Name    string               `json:"name"`
		BaseURL string               `json:"baseUrl"`
		Catalog contract.CatalogPage `json:"catalog"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.NodeID == "" || in.BaseURL == "" {
		fail(w, http.StatusBadRequest, "nodeId and baseUrl are required")
		return
	}
	if in.Name == "" {
		in.Name = in.NodeID
	}

	if err := a.store.upsertNode(nodeRow{
		ID: in.NodeID, Name: in.Name, BaseURL: in.BaseURL, Status: string(contract.NodeOnline),
	}); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := a.store.applyCatalog(in.NodeID, in.Catalog.Tracks); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := a.store.setNodeStatus(in.NodeID, string(contract.NodeOnline), nil); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"accepted": len(in.Catalog.Tracks), "cursor": in.Catalog.Cursor})
}
