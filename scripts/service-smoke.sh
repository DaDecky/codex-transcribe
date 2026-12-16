#!/usr/bin/env bash
# End-to-end check of `codex-transcribe service` on a real OS service manager.
# Used by CI on Linux (systemd --user), macOS (launchd) and Windows (Run key).
set -euo pipefail
exe=${1:?usage: service-smoke.sh <codex-transcribe binary>}
listen=127.0.0.1:18378

health() { curl -fsS --max-time 2 "http://$listen/healthz"; }
up() {
    for _ in $(seq 1 40); do health >/dev/null 2>&1 && return 0; sleep 0.5; done
    echo "service is not answering on $listen" >&2; return 1
}
down() {
    for _ in $(seq 1 40); do health >/dev/null 2>&1 || return 0; sleep 0.5; done
    echo "service is still answering on $listen" >&2; return 1
}
step() { echo; echo "== $*"; }
# Print the status output and check it contains $1 (no /dev/stderr on Git Bash).
status_has() { local out; out=$("$exe" service status); echo "$out"; grep -q "$1" <<<"$out"; }

step install
"$exe" service install -listen "$listen" -compat-mode
up
health | grep -q '"service":"codex-transcribe"'

step status
status_has "Running: yes"
if [ "${RUNNER_OS:-}" = Windows ]; then
    reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' //v "Codex Transcribe"
fi

step stop
"$exe" service stop
down
status_has "Running: no"

step start
"$exe" service start
up

step "reinstall while running (upgrade path)"
"$exe" service install -listen "$listen"
up

status_has "Compatibility mode: true"

step "explicitly disable compatibility mode"
"$exe" service install -listen "$listen" -compat-mode=false
up
status_has "Compatibility mode: false"

step uninstall
"$exe" service uninstall
down
status_has "Not installed"
echo; echo "service lifecycle OK"
