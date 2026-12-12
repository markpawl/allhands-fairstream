# allhands-fairstream

A federated music streaming POC: every artist runs their own server that owns the
catalog and the audio, listeners stream straight from that server, and a small
central service handles discovery and identity. Money moves as play tokens in a
separate accounting service that nobody on the public internet can reach.

```
listener ──► central (:12000)          search, sign-in, wallet, node registry
   │             │
   │             └── registry only: central never proxies audio
   │
   └──► artist origin (:12001)         catalog, HLS packaging, playback authority
              │
              └──► accounting (:12002) tokens, reservations, ledger, statements
```

Three rules keep the federation honest:

1. **The artist origin is the playback authority.** It decides whether a session
   token is valid and it is the only place that knows which bytes were served.
2. **Central only indexes.** Search results carry the artist's own stream URL.
   Nothing about a track is played through the index.
3. **A server never knows its own public address.** It is told (`PUBLIC_URL`), and
   central learns where a node lives from that node's registration and
   heartbeats. No public hostname is hardcoded anywhere in the tree.

## Layout

```
cmd/central       index, identity, wallet proxy, fan app host
cmd/artist        origin: ingest, HLS, session tokens, play detection, dashboard host
cmd/accounting    tokens, reservations, ledger, statements, invariants
internal/auth     password hashing, sessions, HMAC signing
internal/contract shared request/response types
internal/ledger   the money and token books
internal/plays    play detection and the durable report outbox
internal/store    sqlite helpers
web/fan           listener app (React + Vite + hls.js)
web/dashboard     artist dashboard (React + Vite)
scripts/dev.sh    builds and runs all three services
```

## Requirements

- Go 1.27.5+ (the version `go.mod` declares)
- Node 18+ and npm for the two web apps
- `ffmpeg` on `PATH`, or a static build at `tools/bin/ffmpeg` (preferred)

SQLite is compiled in through `modernc.org/sqlite`, so there is no C toolchain
requirement and no database server to run.

## Quick start

Step-by-step instructions, including verification and troubleshooting, live in
[SETUP.md](SETUP.md). The short version:

```bash
# 1. build the web apps
(cd web/fan && npm install && npm run build)
(cd web/dashboard && npm install && npm run build)

# 2. point the services at your own hostnames (optional for localhost)
cp .env.example .env   # dev.sh sources .env, and it is gitignored

# 3. run central, artist and accounting together
scripts/dev.sh        # Windows: scripts\dev.cmd
```

`scripts/dev.sh` builds the three binaries into `.bin/`, defaults every port and
secret for local use, and rebuilds the web apps if their `node_modules` are
missing. Open <http://localhost:12000> for the listener app and
<http://localhost:12001/dashboard/> for the artist dashboard.

Publish a track:

```bash
FFMPEG=$PWD/tools/bin/ffmpeg \
  .bin/artist ingest -file ./song.flac -title "Glass Hour" -artist "Mira Sol" -album "Coastal"
```

Ingest transcodes to HLS under `data/artist/media/<trackID>/`, writes the catalog
row, and pushes the new catalog to central. Central's search results carry
`<PUBLIC_URL>/media/<trackID>/master.m3u8`.

## Configuration

Everything is environment-driven; see `.env.example` for the full set.

### central

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `12000` | listen port |
| `DB_PATH` | `data/central/central.db` | sqlite file |
| `WEB_ROOT` | `web/fan/dist` | built listener app |
| `ACCOUNTING_URL` | `http://127.0.0.1:12002` | internal accounting endpoint |
| `COOKIE_SECURE` | `0` | set to `1` behind TLS |
| `SYNC_SECRET` | `dev-sync-secret` | shared secret for catalog pushes |
| `ARTIST_NODE_ID`, `ARTIST_NODE_NAME`, `ARTIST_PUBLIC_URL`, `ARTIST_SYNC_URL` | unset | optional bootstrap of one node; leave unset in production and let nodes register themselves |

### artist

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `12001` | listen port |
| `NODE_ID`, `NODE_NAME` | `artist-1`, `Artist One` | identity in the registry |
| `PUBLIC_URL` | `http://127.0.0.1:<PORT>` | **the only source of truth** for this node's public address |
| `DATA_DIR` | `data/artist` | catalog db and media |
| `DB_PATH` | `<DATA_DIR>/artist.db` | sqlite file |
| `DASHBOARD_ROOT` | `web/dashboard/dist` | built dashboard |
| `DASHBOARD_USER`, `DASHBOARD_PASSWORD` | unset | basic-auth for `/dashboard/` and `/admin/*`; unset means open, which is only for a laptop |
| `ACCOUNTING_URL`, `ACCOUNTING_SECRET` | — | report endpoint and signing key |
| `PUSH_URL` | unset | when central cannot reach this node, push catalog pages here instead |
| `SYNC_SECRET` | `dev-sync-secret` | shared secret used with `PUSH_URL` |
| `FFMPEG` | `ffmpeg` | transcoder binary |

### accounting

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `12002` | listen port; keep it private |
| `DB_PATH` | `data/accounting/ledger.db` | sqlite file |
| `TOKEN_PRICE_MICROS` | `30000` | price of one play token (30 000 = $0.03) |
| `ARTIST_SHARE_BPS` | `7000` | artist share of a play, in basis points |
| `RESERVATION_TTL_MINUTES` | `5` | how long a hold survives an abandoned play |
| `BOOTSTRAP_SERVER_ID`, `BOOTSTRAP_SERVER_SECRET` | unset | pre-enrol one artist server |

## How a play is paid for

1. The listener presses play. The fan app asks central for authorization, and
   central asks accounting to **hold** one token against that session id.
2. The fan app appends the session id to the playlist request:
   `<PUBLIC_URL>/media/<track>/master.m3u8?s=<sessionId>`. Every segment URI in the
   playlist carries the same `?s=` value, and the artist server asks accounting
   whether that session is still good for that track before it serves a byte.
   Without a live session the origin answers `402 Payment Required`. Verdicts are
   cached for 30 seconds, so one verification covers a whole track.
3. The artist server watches playback progress. Once the play qualifies — half the
   track or 30 seconds, whichever is shorter — it writes a `PlayEvent` to a local
   outbox and reports it, retrying on failure, so a flaky accounting service never
   costs an artist revenue.
4. Accounting **captures** the hold: the token is spent, split into an artist
   share and a platform share. Below the threshold it **releases** the hold
   instead. A listener who switches tracks or closes the tab releases the hold
   from the client too, so a skip is free.

`GET /v1/ledger/invariants` on accounting re-derives everything from the books:
token issuance equals available + held + spent, the cached balances agree with the
postings, the money postings sum to zero, and no token exists twice.

## Federation and self-hosting

- `PUBLIC_URL` is the only place a node's address appears. The same binary runs on
  a laptop or behind a tunnel; nothing else needs to change.
- A node enrols with accounting (`POST /v1/servers`) and with central, then
  heartbeats. Central stores whatever address the node advertises.
- Catalog sync works in both directions. By default central pulls
  (`ARTIST_SYNC_URL`); set `PUSH_URL` on the artist and the node pushes instead,
  which is the mode to use when the artist host accepts no inbound traffic.
- Central marks a node unreachable when heartbeats stop; search still lists its
  tracks but flags them as unavailable, and the fan app refuses to start them.

## Security notes

- `ACCOUNTING_SECRET`, `SYNC_SECRET` and the bootstrap secrets are development
  values. Generate real ones before this leaves a laptop.
- Accounting has no authentication of its own by design: it is meant to be
  reachable only from central and the artist servers. Put it on a private network.
- Play reports are HMAC-signed per server; the ledger rejects anything it cannot
  verify or has already seen.
- The artist dashboard and `/admin/*` are behind basic auth only when
  `DASHBOARD_USER` and `DASHBOARD_PASSWORD` are set; the artist logs a warning at
  startup when they are not.
- `chargeCard()` in `cmd/accounting/main.go` is a stub. No card is ever charged
  until a real processor is wired in there.
- Set `COOKIE_SECURE=1` when central runs behind TLS.

## Tests

```bash
go test ./...
```

The interesting ones are in `internal/plays` (a failed report is retried until it
lands) and `internal/ledger` (invariants, double-spend attempts, capture and
release, ownership of a hold).

## What this is not

No payments, no DRM, no transcoding ladder (one HLS variant per track), no
multi-region accounting, and no rate limiting. It is a working end-to-end slice:
search, token-gated playback, play accounting, artist statements, dashboard.
