#!/usr/bin/env bash
# Runs every fuzz target for a while (an hour by default), one worker each, at low
# priority, and logs to consistency/out/fuzz. A crash leaves its input in the
# package's testdata/fuzz, where it becomes a regression test.
#
#   consistency/fuzz.sh [duration]
set -u
cd "$(dirname "$0")/.."
time=${1:-1h}
out=consistency/out/fuzz
mkdir -p "$out"
: > "$out/summary.txt"
run() {
	pkg=$1 target=$2
	nice -n 19 go test "$pkg" -run '^$' -fuzz "^$target\$" -fuzztime "$time" -fuzzminimizetime 10s -parallel 1 > "$out/$target.log" 2>&1
	code=$?
	execs=$(grep -E 'execs: [0-9]+' "$out/$target.log" | tail -1 | sed -E 's/.*execs: ([0-9]+).*/\1/')
	echo "$target exit=$code execs=${execs:-0} time=$time" >> "$out/summary.txt"
}
for t in FuzzParseHeader FuzzParseRecords FuzzPoints; do run ./las "$t" & done
for t in FuzzDecodePointwise FuzzDecodeLayered FuzzEncodeDecode FuzzParseVLR FuzzParseChunkTable; do run ./laz "$t" & done
for t in FuzzOpenLAZ FuzzOpenCOPC; do run . "$t" & done
wait
cat "$out/summary.txt"
! grep -qv 'exit=0' "$out/summary.txt"
