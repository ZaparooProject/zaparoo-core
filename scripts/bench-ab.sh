#!/usr/bin/env bash
# Compare Go benchmarks between a base commit and the working tree, A/B on the
# same machine in the same session.
#
# Both sides are built as test binaries and run alternately, swapping which goes
# first each round, so machine drift lands on both sides evenly. Nothing is
# stored between runs: the base is rebuilt from git every time.
#
# Usage: scripts/bench-ab.sh [options] [packages...]
#   --base REF          base commit (default: merge base with origin/main)
#   --bench REGEX       -test.bench pattern (default .)
#   --count N           rounds per side (default 10)
#   --out DIR           where results go (default _build/bench-ab)
#   --changed           benchmark only packages with Go changes since the base
#   --fail-on-alloc PCT exit 1 if B/op or allocs/op grow by more than PCT percent
#                       with p < 0.05 (time is reported, never gated)
# Packages default to every package with a benchmark (or, with --changed, every
# changed one). Requires benchstat: go install golang.org/x/perf/cmd/benchstat@latest
set -euo pipefail

base=""
bench="."
count=10
out="_build/bench-ab"
changed=0
fail_pct=""
pkgs=()
while [ $# -gt 0 ]; do
    case "$1" in
    --base) base="$2"; shift 2 ;;
    --bench) bench="$2"; shift 2 ;;
    --count) count="$2"; shift 2 ;;
    --out) out="$2"; shift 2 ;;
    --changed) changed=1; shift ;;
    --fail-on-alloc) fail_pct="$2"; shift 2 ;;
    -h | --help) sed -n '2,19p' "$0"; exit 0 ;;
    *) pkgs+=("$1"); shift ;;
    esac
done

command -v benchstat > /dev/null || {
    echo "benchstat not found: go install golang.org/x/perf/cmd/benchstat@latest" >&2
    exit 1
}

root="$(git rev-parse --show-toplevel)"
cd "$root"
if [ -z "$base" ]; then
    base="$(git merge-base HEAD origin/main)"
fi
base_sha="$(git rev-parse --short "$base")"
head_desc="$(git rev-parse --short HEAD)$(git diff --quiet HEAD -- . && echo "" || echo "+dirty")"

has_bench() {
    grep -lq "^func Benchmark" "$1"/*_test.go 2> /dev/null
}

if [ ${#pkgs[@]} -eq 0 ]; then
    if [ $changed -eq 1 ]; then
        mapfile -t dirs < <(git diff --name-only "$base" -- '*.go' | xargs -r -n1 dirname | sort -u)
    else
        mapfile -t dirs < <(grep -rl --include='*_test.go' "^func Benchmark" pkg internal 2> /dev/null | xargs -r -n1 dirname | sort -u)
    fi
    for d in "${dirs[@]}"; do
        [ -d "$d" ] && has_bench "$d" && pkgs+=("./$d")
    done
fi
# Only what this script writes is cleared; anything else in --out stays.
mkdir -p "$out"
out="$(cd "$out" && pwd)"
git -C "$root" worktree remove --force "$out/base-tree" > /dev/null 2>&1 || true
rm -rf "${out:?}/bin" "${out:?}/base-tree" "$out/base.txt" "$out/head.txt" "$out/benchstat.txt" \
    "$out/alloc-regressions.txt" "$out/no-packages" "$out/failed-run.txt" "$out"/run-*.txt
if [ ${#pkgs[@]} -eq 0 ]; then
    echo "no benchmark packages to compare" | tee "$out/no-packages"
    exit 0
fi
mkdir -p "$out/bin/base" "$out/bin/head"
tree="$out/base-tree"
# shellcheck disable=SC2329 # called by the EXIT trap
cleanup() { git -C "$root" worktree remove --force "$tree" > /dev/null 2>&1 || true; }
trap cleanup EXIT
git worktree add --detach --force "$tree" "$base" > /dev/null

tags="validator_novalidatefn,expr_static_methods"
built=()
for pkg in "${pkgs[@]}"; do
    name="$(echo "${pkg#./}" | tr '/' '_')"
    if [ ! -d "$tree/${pkg#./}" ] || ! has_bench "$tree/${pkg#./}"; then
        echo "skip $pkg: no benchmarks at $base_sha"
        continue
    fi
    echo "build $pkg"
    (cd "$tree" && go test -c -tags "$tags" -o "$out/bin/base/$name.test" "$pkg")
    go test -c -tags "$tags" -o "$out/bin/head/$name.test" "$pkg"
    built+=("$pkg|$name")
done

: > "$out/base.txt"
: > "$out/head.txt"
run_side() { # side pkg name
    # Benchmarks run in their package directory, as go test runs them. A
    # benchmark that fails or panics stops the comparison: partial rows would
    # otherwise slip past the allocation gate.
    local log="$out/run-$1-$3.txt"
    if ! (cd "$root/${2#./}" && "$out/bin/$1/$3.test" -test.run='^$' -test.bench="$bench" \
        -test.benchmem -test.count=1 -test.timeout=60m) > "$log" 2>&1; then
        echo "$1 benchmarks failed in $2:" >&2
        tail -n 40 "$log" >&2
        cp "$log" "$out/failed-run.txt"
        exit 1
    fi
    grep -E '^(Benchmark|goos:|goarch:|pkg:|cpu:)' "$log" >> "$out/$1.txt" || true
    rm -f "$log"
}
for round in $(seq 1 "$count"); do
    echo "round $round/$count"
    for entry in "${built[@]}"; do
        pkg="${entry%%|*}"
        name="${entry##*|}"
        if [ $((round % 2)) -eq 1 ]; then
            run_side base "$pkg" "$name"
            run_side head "$pkg" "$name"
        else
            run_side head "$pkg" "$name"
            run_side base "$pkg" "$name"
        fi
    done
done

benchstat "base=$out/base.txt" "head=$out/head.txt" | tee "$out/benchstat.txt"
echo "base $base_sha vs head $head_desc, $count interleaved rounds; results in $out"

[ -z "$fail_pct" ] && exit 0
# Allocations barely vary between runs, unlike time, so they are what a shared
# CI runner can gate on.
benchstat -format csv "base=$out/base.txt" "head=$out/head.txt" 2> /dev/null |
    awk -F, -v limit="$fail_pct" '
        $2 == "B/op" || $2 == "allocs/op" { unit = $2; next }
        $2 == "sec/op" || ($2 != "" && $3 == "CI" && $2 !~ /op$/) { unit = ""; next }
        unit != "" && $7 ~ /^p=0\.0[0-4]/ {
            # From zero, benchstat prints "?" instead of a percentage.
            if ($2 + 0 == 0 && $4 + 0 > 0) {
                printf "%s %s 0 -> %s (%s)\n", $1, unit, $4, $7; bad = 1
            } else if ($6 ~ /^\+[0-9.]+%$/) {
                pct = $6; gsub(/[+%]/, "", pct)
                if (pct + 0 > limit + 0) { printf "%s %s %s (%s)\n", $1, unit, $6, $7; bad = 1 }
            }
        }
        END { exit bad }' > "$out/alloc-regressions.txt" && exit 0
echo "Allocation regressions above ${fail_pct}%:"
cat "$out/alloc-regressions.txt"
exit 1
