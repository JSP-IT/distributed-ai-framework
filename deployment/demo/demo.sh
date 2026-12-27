#!/usr/bin/env bash
# Runs the whole demo: starts a controller, enrolls three workers, shares a batch between them, kills one of them in the
# middle, recovers its work, and shows the results and the history. Needs Docker with Compose, openssl, and nothing else.
#
#   ./demo.sh          run the demo; the controller and the workers stay on for the console
#   ./demo.sh bench    compare one worker with three (after the demo; about a minute)
#   ./demo.sh down     remove everything that the demo made
set -euo pipefail
cd "$(dirname "$0")"

run=run
compose() { docker compose --env-file "$run/env" "$@"; }
ctl() { compose exec -T controller /usr/local/bin/dafctl "$@"; }
step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
fail() { echo "DEMO FAILED: $*" >&2; exit 1; }
port=${DEMO_PORT:-8520}

case "${1:-run}" in
down)
  [ -f "$run/env" ] || { mkdir -p "$run"; : > "$run/env"; }
  compose down --volumes --remove-orphans
  rm -rf "$run"
  exit ;;
bench)
  echo "Load of this computer before the measurement: $(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null || uptime)"
  echo "All three workers run on this one computer."
  ctl bench --single worker-1 --kind model --items 12 --rounds 3
  ctl bench --single worker-1 --kind cpu --items 24 --rounds 3
  exit ;;
run) ;;
*) sed -n '2,8p' "$0"; exit 2 ;;
esac

if [ -f "$run/env" ]; then
  fail "an earlier demo is still there; remove it first with ./demo.sh down"
fi
mkdir -p "$run"
umask 077
password="demo-$(openssl rand -hex 8)"
{
  echo "DEMO_DB_PASSWORD=$(openssl rand -hex 24)"
  echo "DEMO_SECRET_KEY=$(openssl rand -base64 32)"
  echo "DEMO_ADMIN_PASSWORD=$password"
  echo "DEMO_PORT=$port"
} > "$run/env"

step "1. Start the controller"
if [ -z "${DEMO_SKIP_BUILD:-}" ]; then compose build controller worker-1; fi
compose up -d --wait controller
echo "Console: http://localhost:$port   admin@example.com / $password"

step "2. Enroll three workers"
for n in 1 2 3; do echo "DEMO_TOKEN_$n=$(ctl enroll-token --label "worker-$n")" >> "$run/env"; done
compose up -d worker-1 worker-2 worker-3
for n in 1 2 3; do
  # The agent shows the fingerprint of its key; the administrator approves exactly that one.
  print=""
  for _ in $(seq 60); do
    print=$(compose logs worker-$n 2>/dev/null | sed -n 's/.*keyFingerprint[="]*:*"*\([0-9a-f]\{64\}\).*/\1/p' | head -1)
    if [ -n "$print" ]; then break; fi
    sleep 0.5
  done
  [ -n "$print" ] || fail "worker-$n did not ask for membership"
  ctl approve --fingerprint "$print" "worker-$n"
  echo "worker-$n approved, key ${print:0:16}..."
done
for _ in $(seq 60); do
  [ "$(ctl nodes | grep -c ' true .* yes ' || true)" = 3 ] && break
  sleep 0.5
done

step "3. Inspect the resources"
ctl nodes
[ "$(ctl nodes | grep -c ' true .* yes ')" = 3 ] || fail "not all workers are ready"

step "4. Submit a batch of 60 documents"
job=$(ctl submit --key demo-batch - < batch.json)
echo "Job $job"

step "5. Watch the work spread"
for _ in $(seq 60); do
  busy=$(ctl nodes | awk '$3 ~ /^[1-9]/' | wc -l)
  [ "$busy" = 3 ] && break
  sleep 0.2
done
ctl nodes
[ "$busy" = 3 ] || fail "the work did not spread to all workers"

step "6. Pull the plug of worker-2"
compose kill worker-2
echo "worker-2 is gone, with its unfinished tasks"

step "7. The others finish its work"
ctl wait "$job"
ctl history --status lost
[ "$(ctl history --status lost | grep -c 'worker-2')" -ge 1 ] || fail "worker-2 had no tasks when it was killed"

step "8. Retrieve the results"
count=$(ctl results "$job" | grep -c '"status":"succeeded"')
[ "$count" = 60 ] || fail "$count results, 60 expected"
ctl results "$job" | head -3
echo "... $count results, one for each document"
echo
echo "A pipeline: extract, classify and summarize each document, then combine everything into one result"
pipeline=$(ctl submit --key demo-pipeline - < pipeline.json)
ctl wait "$pipeline"
ctl results "$pipeline"

step "9. Review the history"
ctl history

step "worker-2 comes back with the membership that it has"
compose start worker-2
for _ in $(seq 60); do
  ctl nodes | grep -q 'worker-2 *true' && break
  sleep 0.5
done
ctl nodes
ctl nodes | grep -q 'worker-2 *true' || fail "worker-2 did not come back"

echo
echo "The demo works. Console: http://localhost:$port   admin@example.com / $password"
echo "Compare one worker with three: ./demo.sh bench      Remove everything: ./demo.sh down"
