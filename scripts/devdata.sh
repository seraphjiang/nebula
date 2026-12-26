#!/usr/bin/env bash
# Local dev data stack: up | down | seed | status | reset. Only touches containers and volumes named nebula-dev-*.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
compose="$root/deploy/dev/datastack/compose.yml"
envfile="${NEBULA_DEVDATA_ENV:-$HOME/.config/nebula/devdata.env}"

ensure_env() {
  if [ ! -f "$envfile" ]; then
    mkdir -p "$(dirname "$envfile")"
    umask 077
    printf 'NEBULA_DEV_CH_PASSWORD=%s\n' "$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)" > "$envfile"
    echo "created $envfile (ClickHouse dev password, mode 600, not in git)"
  fi
}
# down/status must not create the env file: compose only needs the variable to be set, so use a dummy then.
dc() {
  if [ -f "$envfile" ]; then docker compose -f "$compose" --env-file "$envfile" "$@"
  else NEBULA_DEV_CH_PASSWORD=unused docker compose -f "$compose" "$@"; fi
}
gorun() { (cd "$root" && go run ./cmd/nebula-devdata "$@"); }

case "${1:-}" in
  up)     ensure_env; dc up -d --wait; gorun seed --if-empty ;;
  down)   dc down ;;
  reset)  ensure_env; dc down -v ;;
  seed)   ensure_env; gorun seed ;;
  status) dc ps; gorun status ;;
  *) echo "usage: $0 up|down|reset|seed|status" >&2; exit 2 ;;
esac
