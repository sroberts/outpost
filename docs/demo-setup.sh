#!/usr/bin/env bash
# Starts a throwaway Outpost for docs/demo.tape: a scratch home with four
# stand-in apps (internal/runtime/testdata/fakeservice), Tailscale off, and
# the shared services on ports that don't clash with a real daemon.
#   start: bash docs/demo-setup.sh start   (prints the home to use)
#   stop:  bash docs/demo-setup.sh stop <home>
set -euo pipefail
cd "$(dirname "$0")/.."

case "${1:-start}" in
start)
  # /tmp rather than $TMPDIR keeps the paths the dashboard shows short.
  home="$(mktemp -d /tmp/outpost-demo.XXXXXX)"
  mkdir -p "$home/services" "$home/bin"
  [ -x ./outpost ] || make build >/dev/null
  go build -o "$home/bin/fakeservice" ./internal/runtime/testdata/fakeservice
  cat > "$home/config.toml" <<CFG
[tailscale]
enabled = false

[ai]
listen = "127.0.0.1:48901"

[mail]
listen = "127.0.0.1:48902"

[notifications]
listen = "127.0.0.1:48903"

[bus]
listen = "127.0.0.1:48904"
CFG
  port=18101
  for app in feeds recipes notes photos; do
    cat > "$home/services/$app.toml" <<SVC
binary = "$home/bin/fakeservice"
args = ["-port", "$port"]
port = $port
storage = "$home/data/$app"
healthcheck = "/up"
SVC
    port=$((port + 1))
  done
  nohup ./outpost --home "$home" serve --tailnet=false >"$home/serve.log" 2>&1 &
  until ./outpost --home "$home" list 2>/dev/null | grep -q running; do sleep 0.5; done
  echo "$home"
  ;;
stop)
  home="${2:?usage: demo-setup.sh stop <home>}"
  case "$home" in /tmp/outpost-demo.*) ;; *) echo "not a demo home: $home" >&2; exit 1 ;; esac
  if [ -f "$home/outpost.pid" ]; then
    pid="$(cat "$home/outpost.pid")"
    kill "$pid" 2>/dev/null || true
    while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
  fi
  rm -rf "$home"
  ;;
esac
