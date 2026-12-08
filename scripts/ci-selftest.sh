#!/bin/bash
# CI: runs the macOS app's --selftest COUNT times (default 1). It takes a few
# seconds; a run still going after 60 seconds is a hang. Then this prints that
# run's output, the processes, and a sample of every thread of the app (and of
# any core it started), and fails.
#
#   scripts/ci-selftest.sh dist/Scriptcast.app/Contents/MacOS/Scriptcast "examples/Sample Episode.txt" 30
set -uo pipefail

app=$1
file=$2
count=${3:-1}
tmp=${RUNNER_TEMP:-$(mktemp -d)}

for n in $(seq 1 "$count"); do
  log="$tmp/selftest-$n.txt"
  "$app" --selftest "$file" >"$log" 2>&1 &
  pid=$!
  tenths=0
  while kill -0 "$pid" 2>/dev/null && [ "$tenths" -lt 600 ]; do
    sleep 0.1
    tenths=$((tenths + 1))
  done
  if kill -0 "$pid" 2>/dev/null; then
    echo "::error::self-test run $n of $count is still running after 60 seconds"
    echo "--- its output so far"
    cat "$log"
    echo "--- processes"
    ps -axo pid,ppid,stat,etime,command | grep -i '[s]criptcast' || true
    echo "--- threads of the app (pid $pid)"
    sudo sample "$pid" 3 -file "$tmp/hang-$pid.sample.txt" >/dev/null 2>&1 || true
    cat "$tmp/hang-$pid.sample.txt" 2>/dev/null || echo "sample failed"
    for c in $(pgrep -P "$pid"); do
      echo "--- threads of child $c"
      sudo sample "$c" 2 -file "$tmp/hang-$c.sample.txt" >/dev/null 2>&1 || true
      cat "$tmp/hang-$c.sample.txt" 2>/dev/null || echo "sample failed"
    done
    kill -9 "$pid"
    exit 1
  fi
  wait "$pid"
  code=$?
  oks=$(grep -c '^ok ' "$log" || true)
  fails=$(grep -c '^FAIL ' "$log" || true)
  echo "self-test run $n of $count: exit $code, $oks ok, $fails FAIL, about $((tenths / 10)).$((tenths % 10)) s"
  if [ "$code" -ne 0 ] || [ "$fails" -ne 0 ] || [ "$oks" -eq 0 ]; then
    cat "$log"
    echo "::error::self-test run $n of $count failed"
    exit 1
  fi
done

echo "--- output of run 1"
cat "$tmp/selftest-1.txt"
echo "The self-test passed $count time(s)."
