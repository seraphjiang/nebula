#!/usr/bin/env bash
# Start a new binary against a COPY of a live data directory on a loopback port
# and require /healthz before the real service is restarted. Catches schema
# migrations that fail on real data (a unit test starts from empty databases).
# The binary starts with NEBULA_NO_EFFECTS=true (scheduler clock and notify dispatcher off), so the copy never repeats a real effect.
# usage: scripts/predeploy-smoke.sh <binary> <live-data-dir> [extra serve flags...]
set -euo pipefail
bin=${1:?binary}; live=${2:?live data dir}; shift 2
tmp=$(mktemp -d); trap 'kill "${pid:-0}" 2>/dev/null || true; rm -rf "$tmp"' EXIT
cp -a "$live" "$tmp/data"; chmod -R go-rwx "$tmp"
port=${SMOKE_PORT:-18211}
# R92-06: the copy holds live jobs, channels and secrets; no scheduler clock and no notification delivery may run
NEBULA_NO_EFFECTS=true "$bin" serve --addr "127.0.0.1:$port" --db "$tmp/data/nebula.db" "$@" >"$tmp/log" 2>&1 &
pid=$!
for _ in $(seq 1 40); do
  if curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then echo "smoke ok"; exit 0; fi
  kill -0 "$pid" 2>/dev/null || { echo "smoke FAILED: the binary exited"; tail -5 "$tmp/log"; exit 1; }
  sleep 0.5
done
echo "smoke FAILED: no healthz"; tail -5 "$tmp/log"; exit 1
