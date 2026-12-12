# Running Fairstream locally

Five pieces, three processes:

| Piece | Port | What it is |
|---|---|---|
| `central` | 12000 | search index, listener accounts, and the fan app itself |
| `artist` | 12001 | the artist's own server: catalogue, audio, and the dashboard |
| `accounting` | 12002 | tokens and the money ledger |

Central never touches audio. When you press play, the fan app asks central for
permission, then pulls the stream straight from the artist server.

Commands below assume macOS or Linux. There is a Windows section after the
prerequisites, and a `scripts/dev.ps1` that mirrors `dev.sh`.

## 1. Prerequisites

```bash
go version      # need 1.21+; go.mod pins 1.27.5 and Go fetches it automatically
node -v         # 18+
npm -v
ffmpeg -version
```

```bash
brew install go node ffmpeg
```

The first `go build` downloads the pinned toolchain and the two modules
(`modernc.org/sqlite`, `golang.org/x/crypto`), so give it a network and a minute.

### Windows

```powershell
winget install GoLang.Go
winget install OpenJS.NodeJS.LTS
winget install Gyan.FFmpeg
```

Reopen your terminal so `go`, `node` and `ffmpeg` land on `PATH`, then verify
each with `go version`, `node -v`, `ffmpeg -version`.

Install the web dependencies once:

```powershell
cd web\fan; npm install; cd ..\dashboard; npm install; cd ..\..
```

Run everything with the Windows script — it builds the binaries into
`.bin\*.exe`, rebuilds the web apps when their sources changed, and starts all
three services:

```bat
scripts\dev.cmd
```

`dev.cmd` calls `powershell -ExecutionPolicy Bypass -File scripts\dev.ps1`, so
you don't need to change your execution policy. If you prefer Git Bash, plain
`scripts/dev.sh` works there too, provided the file kept LF endings — that is
what `.gitattributes` enforces.

Windows will ask about firewall access the first time the binaries listen.
Allow it on private networks, otherwise the browser cannot reach the artist
server and playback fails. Everything after this point — health checks,
publishing a track, the dashboard — matches the steps below, using `curl` from
Git Bash or `curl.exe` from PowerShell.

## 2. Build

From the root of the repo:

```bash
go build ./...                                  # no output means success

(cd web/fan && npm install && npm run build)
(cd web/dashboard && npm install && npm run build)
```

Each web app ends with `✓ built in …` and writes a `dist/` directory.

## 3. Start everything

```bash
scripts/dev.sh
```

It compiles the three binaries into `.bin/` and runs them together. You should
see interleaved lines prefixed `[accounting]`, `[artist]`, `[central]`, ending
with something like:

```
[accounting] listening on :12002
[artist] artist artist-1 (Artist One) listening on :12001, public origin http://127.0.0.1:12001
[central] central listening on :12000
```

Leave it running and use a second terminal for the next steps. Ctrl-C stops all
three.

No `.env` is needed for localhost: the defaults point at `127.0.0.1:12001`,
which is right when the browser is on the same machine.

## 4. Check they are alive

```bash
curl -s localhost:12000/health localhost:12001/health localhost:12002/health
```

Three `{"status":"ok"}` bodies. If one is missing, see Troubleshooting.

## 5. Publish a track

You need audio. A 45-second sine wave is enough:

```bash
ffmpeg -f lavfi -i "sine=frequency=440:duration=45" -ac 2 -ar 44100 /tmp/test.wav
.bin/artist ingest -file /tmp/test.wav -title "Night Drive" -artist "Ava Lune" -album "Neon Hours"
```

It prints the new track id and the segment count, and writes HLS into
`data/artist/media/<trackId>/`. Central pulls the catalogue every ten seconds,
so after a moment:

```bash
curl -s "localhost:12000/api/search?q=night"
```

returns the track, with a `streamUrl` pointing at
`http://127.0.0.1:12001/media/<trackId>/master.m3u8`.

## 6. Listen

Open <http://localhost:12000>.

1. Register with an email and a password of at least 8 characters.
2. Click **Buy 20 tokens**. No card is charged — `chargeCard()` is a stub.
3. Click the track. Audio starts and the progress bar moves.
4. The play counts once you pass 30 seconds or half the track. Skip before that
   and the token comes back.

## 7. Check the money side

```bash
curl -s localhost:12002/v1/ledger/invariants
# {"moneySumMicros":0,...,"booksBalance":true,"tokensConserved":true}

curl -s -u artist:dev-dashboard localhost:12001/admin/statement
```

The statement shows the captured play, its duration, and the artist's share.
The dashboard is at <http://localhost:12001/dashboard/> with the same
credentials, `artist` / `dev-dashboard`.

## 8. Confirm media is gated

Take the track id from step 5, then:

```bash
curl -o /dev/null -w '%{http_code}\n' "http://localhost:12001/media/<trackId>/seg0.m4s"
# 402 — no session, no audio
```

The artist server asks accounting whether the session may stream before it
serves a byte. Without one it refuses.

## 9. Reaching it from other devices

The only thing that changes is the address the browser uses to reach the artist
server. In `.env`:

```bash
cp .env.example .env
```

Set **both** `ARTIST_PUBLIC_URL` and `PUBLIC_URL` to the same reachable origin,
for example `http://192.168.1.20:12001`. They are separate keys on purpose:
central advertises the origin, the artist believes it. Leave `ARTIST_SYNC_URL`
alone — that is the private address central uses to pull the catalogue.

Once `.env` exists, the dashboard password comes from it (`change-me` as
shipped), not `dev-dashboard`.

## 10. Reset

```bash
# stop with Ctrl-C, then:
rm -rf data        # drops both databases and all audio
```

## Troubleshooting

| Symptom | Cause |
|---|---|
| `go: command not found` | `brew install go`. `dev.sh` also looks in `/usr/local/go/bin`, `~/sdk/go/bin`, `~/go/bin` |
| `go: toolchain not available` | Go older than 1.21 — upgrade |
| `bind: address already in use` | `lsof -nP -iTCP:12000 -sTCP:LISTEN`, kill the stale process |
| Dashboard says "not built yet" | `cd web/dashboard && npm install && npm run build` |
| Fan app is blank or 404 | `web/fan/dist` is missing — build it, restart `dev.sh` |
| Browser reports a network error on play | `PUBLIC_URL` is not reachable from the browser |
| Every segment returns 402 | no token or no session; check `curl localhost:12002/health` |
| Search returns nothing | sync failing; `curl localhost:12001/catalog` should list the track, and `SYNC_SECRET` must match on both sides |
| Login seems to do nothing | `COOKIE_SECURE=1` while browsing over plain http |
| `database is locked` | two `dev.sh` instances against the same `data/` |
