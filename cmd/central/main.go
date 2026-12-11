// Command central is the search index and identity service.
//
// It indexes what artist servers publish and holds listener accounts. It is
// not in the streaming path: playback URLs point at the artist origin, and
// central never decides whether a track may be served.
package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/markpawl/allhands-fairstream/internal/contract"
)

type app struct {
	store         *centralStore
	accountingURL string
	syncSecret    string
	cookieSecure  bool
	webRoot       string
}

func main() {
	st, err := openCentral(env("DB_PATH", "data/central/central.db"))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.close()

	a := &app{
		store:         st,
		accountingURL: strings.TrimSuffix(env("ACCOUNTING_URL", "http://127.0.0.1:12002"), "/"),
		syncSecret:    env("SYNC_SECRET", ""),
		cookieSecure:  env("COOKIE_SECURE", "0") == "1",
		webRoot:       env("WEB_ROOT", "web/fan/dist"),
	}

	// Dev bootstrap: register the local artist node from the environment.
	if id := os.Getenv("ARTIST_NODE_ID"); id != "" {
		if err := st.upsertNode(nodeRow{
			ID:      id,
			Name:    env("ARTIST_NODE_NAME", id),
			BaseURL: strings.TrimSuffix(env("ARTIST_PUBLIC_URL", "http://127.0.0.1:12001"), "/"),
			SyncURL: strings.TrimSuffix(env("ARTIST_SYNC_URL", "http://127.0.0.1:12001"), "/"),
			Status:  string(contract.NodeOffline),
		}); err != nil {
			log.Fatalf("bootstrap node: %v", err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("GET /api/search", a.search)
	mux.HandleFunc("GET /api/nodes", a.nodes)

	mux.HandleFunc("POST /api/auth/register", a.register)
	mux.HandleFunc("POST /api/auth/login", a.login)
	mux.HandleFunc("POST /api/auth/logout", a.logout)
	mux.HandleFunc("GET /api/me", a.requireUser(a.me))

	mux.HandleFunc("POST /api/listener/topup", a.requireUser(a.topup))
	mux.HandleFunc("POST /api/listener/auto-topup", a.requireUser(a.autoTopup))
	mux.HandleFunc("POST /api/play", a.requireUser(a.play))
	mux.HandleFunc("POST /api/play/skip", a.requireUser(a.skip))

	mux.HandleFunc("POST /api/sync/push", a.pushCatalog)

	mux.HandleFunc("/", a.serveWeb)

	go a.syncLoop()

	log.Printf("central listening on :%s, web root %s", env("PORT", "12000"), a.webRoot)
	if err := http.ListenAndServe(":"+env("PORT", "12000"), mux); err != nil {
		log.Fatal(err)
	}
}

func (a *app) search(w http.ResponseWriter, r *http.Request) {
	results, err := a.store.search(strings.TrimSpace(r.URL.Query().Get("q")))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *app) nodes(w http.ResponseWriter, r *http.Request) {
	rows, err := a.store.nodes()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]contract.ArtistNode, 0, len(rows))
	for _, n := range rows {
		out = append(out, contract.ArtistNode{
			ID: n.ID, Name: n.Name, BaseURL: n.BaseURL,
			Status: contract.NodeStatus(n.Status), LastSyncAt: n.LastSyncAt, LastError: n.LastError,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
}

// serveWeb serves the built React app, falling back to index.html so client
// side routes work on refresh.
func (a *app) serveWeb(w http.ResponseWriter, r *http.Request) {
	clean := path.Clean(r.URL.Path)
	file := filepath.Join(a.webRoot, filepath.FromSlash(clean))

	if info, err := os.Stat(file); err == nil && !info.IsDir() {
		http.ServeFile(w, r, file)
		return
	}

	index := filepath.Join(a.webRoot, "index.html")
	if _, err := os.Stat(index); err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "The web app is not built yet. Run: cd web/fan && npm install && npm run build\n")
		return
	}
	http.ServeFile(w, r, index)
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
