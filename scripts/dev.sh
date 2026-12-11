#!/usr/bin/env bash
# Runs accounting, artist and central together for local development.
#
# The ports are fixed by the environment's public hostnames:
#   12000 central (and the fan app)   12001 artist   12002 accounting
set -u

cd "$(dirname "$0")/.." || exit 1

# A local .env (gitignored) wins over the defaults below.
if [ -f .env ]; then
  set -a
  # shellcheck disable=SC1091
  . ./.env
  set +a
fi

export ACCOUNTING_URL="${ACCOUNTING_URL:-http://127.0.0.1:12002}"
export ACCOUNTING_SECRET="${ACCOUNTING_SECRET:-dev-secret-artist-1}"
export ARTIST_PUBLIC_URL="${ARTIST_PUBLIC_URL:-http://127.0.0.1:12001}"
export ARTIST_NODE_ID="${ARTIST_NODE_ID:-artist-1}"
export ARTIST_NODE_NAME="${ARTIST_NODE_NAME:-Artist One}"
export SYNC_SECRET="${SYNC_SECRET:-dev-sync-secret}"
export TOKEN_PRICE_MICROS="${TOKEN_PRICE_MICROS:-30000}"
export ARTIST_SHARE_BPS="${ARTIST_SHARE_BPS:-7000}"
# Local dashboard login. Clear both to work on an open dashboard.
export DASHBOARD_USER="${DASHBOARD_USER-artist}"
export DASHBOARD_PASSWORD="${DASHBOARD_PASSWORD-dev-dashboard}"

# A stock Go install is not always on PATH in a fresh shell.
for dir in /usr/local/go/bin "$HOME/sdk/go/bin" "$HOME/go/bin"; do
  case ":$PATH:" in
    *":$dir:"*) ;;
    *) [ -d "$dir" ] && PATH="$dir:$PATH" ;;
  esac
done
export PATH

command -v go >/dev/null || { echo "[dev] go is not installed: https://go.dev/dl/" >&2; exit 1; }

mkdir -p .bin data
go build -o .bin/accounting ./cmd/accounting || exit 1
go build -o .bin/artist ./cmd/artist || exit 1
go build -o .bin/central ./cmd/central || exit 1

# Rebuild a web app when its sources are newer than the last bundle.
for app in web/fan web/dashboard; do
  if [ ! -d "$app/node_modules" ]; then
    echo "[dev] $app has no node_modules: (cd $app && npm install)" >&2
  elif [ ! -f "$app/dist/index.html" ] || [ -n "$(find "$app/src" -newer "$app/dist/index.html" -print -quit)" ]; then
    echo "[dev] building $app"
    (cd "$app" && npm run build >/dev/null) || echo "[dev] build failed for $app" >&2
  fi
done

# A locally downloaded static build wins over whatever is on PATH.
if [ -x tools/bin/ffmpeg ]; then
  export FFMPEG="$PWD/tools/bin/ffmpeg"
fi

cleanup() { kill 0 2>/dev/null; }
trap cleanup EXIT INT TERM

PORT=12002 \
DB_PATH=data/accounting/ledger.db \
BOOTSTRAP_SERVER_ID="$ARTIST_NODE_ID" \
BOOTSTRAP_SERVER_SECRET="$ACCOUNTING_SECRET" \
  .bin/accounting 2>&1 | sed 's/^/[accounting] /' &

PORT=12001 \
NODE_ID="$ARTIST_NODE_ID" \
NODE_NAME="$ARTIST_NODE_NAME" \
PUBLIC_URL="$ARTIST_PUBLIC_URL" \
DATA_DIR=data/artist \
ACCOUNTING_URL="$ACCOUNTING_URL" \
ACCOUNTING_SECRET="$ACCOUNTING_SECRET" \
DASHBOARD_USER="$DASHBOARD_USER" \
DASHBOARD_PASSWORD="$DASHBOARD_PASSWORD" \
  .bin/artist 2>&1 | sed 's/^/[artist] /' &

PORT=12000 \
DB_PATH=data/central/central.db \
ACCOUNTING_URL="$ACCOUNTING_URL" \
ARTIST_NODE_ID="$ARTIST_NODE_ID" \
ARTIST_NODE_NAME="$ARTIST_NODE_NAME" \
ARTIST_PUBLIC_URL="$ARTIST_PUBLIC_URL" \
ARTIST_SYNC_URL="${ARTIST_SYNC_URL:-http://127.0.0.1:12001}" \
SYNC_SECRET="$SYNC_SECRET" \
WEB_ROOT=web/fan/dist \
  .bin/central 2>&1 | sed 's/^/[central] /' &

wait
