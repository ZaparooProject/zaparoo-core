#!/usr/bin/env bash
# Measure Zaparoo Core on a real Linux device (MiSTer by default) over SSH.
#
# Performance work is judged A/B on the device: deploy the base build, run the
# scenarios, deploy the changed build, run them again with another label, then
# compare. No numbers are stored in the repository.
#
# Usage: scripts/device-perf/device-perf.sh <command> <label> [args]
#   idle <label> [seconds]           Core CPU, RSS, wakeups and storage writes at rest
#                                    (default 600 s)
#   scan <label> <tokens-file> [n]   scan-to-launch per ZapScript line, n rounds (default 5)
#   index <label> [update|rebuild]   time a full index (default update) and its sampled peak RSS
#   scrape <label> <scraper> [force] time one scraper over the library and its sampled peak RSS
#   api <label> [apiload flags]      media-browser API round trips through the
#                                    apiload driver (scripts/device-perf/apiload),
#                                    run here over an SSH tunnel to Core
#   startup <label> [warm|staged|cold] [n]
#                                    time a service start, n runs (default 3):
#                                    warm restarts, starts that first make the
#                                    staged service copy (as after an update),
#                                    or reboots of the device
#   compare <labelA> <labelB>        print two labels' summaries side by side
#
# Environment:
#   DEVICE      ssh target (default root@$MISTER_IP)
#   OUT         results directory (default _build/device-perf)
#   TOKEN_FILE  file reader token path on the device (default the MiSTer
#               Operator token, /tmp/zaparoo-operator.token)
#   CORE_LOGS   Core log glob on the device (default /tmp/zaparoo/core*.log)
#   SERVICE     startup: the launcher run with -service start and stop
#               (default /media/fat/Scripts/zaparoo.sh)
#   SCAN        startup: a ZapScript written to TOKEN_FILE as soon as the API
#               answers, timing the first launch after a start
#   READERS     startup: readers expected to connect (default: as many as
#               were connected before the first start)
#   SETTLE      startup: seconds after the start to wait before reading the
#               log, so deferred startup work is in it (default 20)
#
# scan needs debug logging on the device: it reads the "scan to launch" lines.
# api runs the driver on this machine so its own work stays off the device's
# CPU. It keeps the covers each run fetched in $OUT/used-covers.txt and gives
# later runs others; delete the file after clearing Core's thumbnail cache.
# startup times each run from the start command (or, for cold, from the
# kernel's boot) to Core's API answering, the launcher cache being ready, the
# expected readers being connected and the media search caches being loaded,
# and keeps the start's log with each line's offset. The cache milestone and
# the per-phase lines need debug logging switched on in config.toml. cold
# reboots the device, so hold its lease, and reads the boot from Core's log:
# a clock step from NTP during the boot is reported, not corrected.
# Every command records the device's top processes before and after, so a busy
# frontend or another job shows up next to the numbers.
set -euo pipefail

cmd="${1:-}"
label="${2:-}"
if [ -z "$cmd" ] || [ -z "$label" ]; then
    awk 'NR > 1 && /^set -euo/ { exit } NR > 1' "$0"
    exit 1
fi
shift 2

out="${OUT:-_build/device-perf}"
token_file="${TOKEN_FILE:-/tmp/zaparoo-operator.token}"
core_logs="${CORE_LOGS:-/tmp/zaparoo/core*.log}"
ssh_opts=(-o ConnectTimeout=20 -o ServerAliveInterval=30 -o ServerAliveCountMax=4)

remote() { # runs stdin as a script on the device; arguments go through base64
    local args=()
    # ssh joins the arguments into one command line, where an empty one would
    # vanish and shift the rest, so an empty argument goes as a quoted ''.
    for a in "$@"; do
        enc="$(printf '%s' "$a" | base64 -w0)"
        [ -n "$enc" ] || enc="''"
        args+=("$enc")
    done
    # Resolved here so compare, which only reads local results, needs no device.
    ssh "${ssh_opts[@]}" "${DEVICE:-root@${MISTER_IP:?set DEVICE or MISTER_IP}}" sh -s -- "${args[@]}"
}

api() { # method [params-json]
    remote "$1" "${2:-null}" << 'EOF'
m="$(echo "$1" | base64 -d)"
p="$(echo "$2" | base64 -d)"
curl -s -m60 -H 'Content-Type: application/json' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"$m\",\"params\":$p}" \
    http://127.0.0.1:7497/api/v0.1
EOF
}

api_ok() { # method [params-json]: the response, or exit when Core rejects it
    local resp
    for attempt in 1 2 3; do
        if resp="$(api "$@")" && echo "$resp" | jq -e 'has("result") or has("error")' > /dev/null 2>&1; then
            if echo "$resp" | jq -e 'has("error")' > /dev/null; then
                echo "$1 failed: $(echo "$resp" | jq -c .error)" >&2
                exit 1
            fi
            echo "$resp"
            return
        fi
        [ "$attempt" -lt 3 ] && sleep 10
    done
    echo "$1: no valid response from Core" >&2
    exit 1
}

reset_peak() { # makes VmHWM measure from now (Linux 4.0+)
    remote << 'EOF'
p="$(ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1)"
[ -n "$p" ] && echo 5 > "/proc/$p/clear_refs" 2> /dev/null || true
EOF
}

core_rss_mb() {
    remote << 'EOF'
p="$(ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1)"
if [ -n "$p" ]; then awk '/^VmRSS/{print int($2/1024)}' "/proc/$p/status"; else echo 0; fi
EOF
}

core_status() { # pid, RSS, anonymous RSS and high-water mark of Core
    remote << 'EOF'
p="$(ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1)"
[ -n "$p" ] || { echo "core not running"; exit 0; }
printf 'pid=%s ' "$p"
grep -E '^(VmRSS|RssAnon|VmHWM):' "/proc/$p/status" | awk '{printf "%s=%sMB ", $1, int($2/1024)}' | tr -d ':'
echo
EOF
}

load_snapshot() { # name
    remote << 'EOF' > "$dir/load-$1.txt"
cat /proc/loadavg
top -b -n1 | head -15
EOF
}

dir="$out/$label"

begin() { # name
    mkdir -p "$dir"
    api_ok version | jq -r '.result | "Core \(.version) on \(.platform)"' > "$dir/$1-meta.txt" || true
    date '+%Y-%m-%dT%H:%M:%S%z' >> "$dir/$1-meta.txt"
    load_snapshot "$1-before"
}

finish() { # name
    load_snapshot "$1-after"
    echo "results: $dir/$1.txt (device load in $dir/load-$1-*.txt)"
}

case "$cmd" in
idle)
    seconds="${1:-600}"
    begin idle
    remote "$seconds" << 'EOF' > "$dir/idle-samples.txt"
dur="$(echo "$1" | base64 -d)"
p="$(ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1)"
[ -n "$p" ] || { echo "core not running" >&2; exit 1; }
# Writes go to the storage holding Core's data, which is where its service
# binary runs from: Core's own write calls, and every write that storage
# completed from any process.
# The mount table can name the device /dev/root, so the block device is found
# from the device number of the mount df reports.
mnt="$(df -P "$(dirname "$(readlink "/proc/$p/exe")")" | awk 'NR == 2 { print $6 }')"
majmin="$(awk -v m="$mnt" '$5 == m { print $3; exit }' /proc/self/mountinfo)"
part="$(basename "$(readlink "/sys/dev/block/$majmin")")"
echo "hz=$(getconf CLK_TCK 2> /dev/null || echo 100) pid=$p part=$part"
end=$(( $(date +%s) + dur ))
while :; do
    now=$(date +%s)
    set -- $(cut -d' ' -f14,15 "/proc/$p/stat")
    mem="$(awk '/^VmRSS/{r=$2} /^RssAnon/{a=$2} END{print r, a}' "/proc/$p/status")"
    # Wakeups: voluntary context switches summed over every thread.
    ctx="$(cat /proc/"$p"/task/*/status 2> /dev/null | awk '/^voluntary_ctxt/{v+=$2} END{print v+0}')"
    io="$(awk '/^syscw/{w=$2} /^write_bytes/{b=$2} END{print w+0, b+0}' "/proc/$p/io" 2> /dev/null)"
    disk="$(awk '{print $5, $7}' "/sys/class/block/$part/stat" 2> /dev/null)"
    threads="$(ls "/proc/$p/task" | wc -l)"
    echo "$now $(( $1 + $2 )) $mem $ctx ${io:-0 0} ${disk:-0 0} $threads"
    [ "$now" -ge "$end" ] && break
    sleep 10
done
EOF
    awk 'NR == 1 { split($1, h, "="); hz = h[2]; next }
        { if (!t0) { t0 = $1; c0 = $2; v0 = $5; w0 = $6; b0 = $7; d0 = $8; s0 = $9 }
          t1 = $1; c1 = $2; v1 = $5; w1 = $6; b1 = $7; d1 = $8; s1 = $9; rss = $3; anon = $4; th = $10
          if (!min || rss < min) min = rss; if (rss > max) max = rss }
        END { dt = t1 - t0; if (dt <= 0) dt = 1
          printf "cpu_pct_of_one_core %.3f\nseconds %d\nrss_mb_last %.1f\nrss_mb_min %.1f\nrss_mb_max %.1f\nanon_mb_last %.1f\nwakeups_per_s %.2f\n",
            100 * (c1 - c0) / hz / dt, dt, rss / 1024, min / 1024, max / 1024, anon / 1024, (v1 - v0) / dt
          printf "core_write_calls_per_min %.2f\ncore_write_kb_per_min %.1f\nstorage_writes_per_min %.2f\nstorage_write_kb_per_min %.1f\nthreads_last %d\n",
            60 * (w1 - w0) / dt, 60 * (b1 - b0) / 1024 / dt, 60 * (d1 - d0) / dt, 60 * (s1 - s0) / 2 / dt, th }' \
        "$dir/idle-samples.txt" | tee "$dir/idle.txt"
    finish idle
    ;;
scan)
    tokens="${1:?tokens file: one ZapScript per line}"
    rounds="${2:-5}"
    begin scan
    since="$(remote << 'EOF'
date '+%Y-%m-%dT%H:%M:%S'
EOF
)"
    for r in $(seq 1 "$rounds"); do
        while IFS= read -r zs; do
            [ -z "$zs" ] && continue
            case "$zs" in \#*) continue ;; esac
            echo "round $r: $zs"
            # Hold the token long enough to launch, then remove it (hold mode
            # exits the game) and let the device settle before the next tap.
            remote "$token_file" "$zs" << 'EOF'
f="$(echo "$1" | base64 -d)"
echo "$2" | base64 -d > "$f"
EOF
            sleep 8
            remote "$token_file" << 'EOF'
: > "$(echo "$1" | base64 -d)"
EOF
            sleep 6
        done < "$tokens"
    done
    remote "$core_logs" << 'EOF' > "$dir/scan-log.jsonl"
for f in $(ls -tr $(echo "$1" | base64 -d) 2> /dev/null); do grep -h '^{' "$f"; done
EOF
    jq -R -r --arg s "$since" 'fromjson? | select(.time >= $s)
        | select(.message == "scan to launch" or (.message | startswith("new token: ")))
        | if .message == "scan to launch" then "L\t\(.sinceScan)" else "T\t\(.message | ltrimstr("new token: "))" end' \
        "$dir/scan-log.jsonl" |
        awk -F'\t' '$1 == "T" { t = $2 } $1 == "L" && t != "" { printf "%s\t%.1f\n", t, $2 }' > "$dir/scan-samples.tsv"
    sort -t$'\t' -k1,1 -k2,2n "$dir/scan-samples.tsv" |
        awk -F'\t' '{ v[$1] = v[$1] " " $2; n[$1]++ }
            END { for (k in v) { split(substr(v[k], 2), s, " "); printf "scan_ms_median %s\tn=%d min=%s max=%s\t%s\n", s[int((n[k] + 1) / 2)], n[k], s[1], s[n[k]], k } }' |
        sort -t$'\t' -k3 | tee "$dir/scan.txt"
    [ -s "$dir/scan.txt" ] || echo "no scan-to-launch lines: is debug logging on?" >&2
    finish scan
    ;;
index)
    mode="${1:-update}"
    params="null"
    [ "$mode" = "rebuild" ] && params='{"rebuild":true}'
    begin index
    reset_peak
    peak=0
    start=$(date +%s)
    api_ok media.generate "$params" > /dev/null
    sleep 10
    indexed=""
    while :; do
        db="$(api_ok media | jq -c '.result.database')"
        rss=$(core_rss_mb)
        [ "$rss" -gt "$peak" ] && peak=$rss
        if [ "$(echo "$db" | jq -r .indexing)" = false ] && [ -z "$indexed" ]; then
            indexed=$(( $(date +%s) - start ))
        fi
        if [ -n "$indexed" ] && [ "$(echo "$db" | jq -r .optimizing)" = false ]; then
            break
        fi
        sleep 20
    done
    {
        echo "index_mode $mode"
        echo "index_seconds $indexed"
        echo "index_with_optimize_seconds $(( $(date +%s) - start ))"
        echo "total_media $(echo "$db" | jq -r .totalMedia)"
        echo "rss_mb_peak_sampled $peak"
        echo "core $(core_status)"
    } | tee "$dir/index.txt"
    finish index
    ;;
scrape)
    scraper="${1:?scraper id, from the scrapers API method}"
    force=false
    [ "${2:-}" = force ] && force=true
    begin scrape
    reset_peak
    peak=0
    start=$(date +%s)
    api_ok media.scrape "{\"scraperId\":\"$scraper\",\"force\":$force}" > /dev/null
    sleep 10
    while :; do
        status="$(api_ok media.scrape.status | jq -c .result)"
        rss=$(core_rss_mb)
        [ "$rss" -gt "$peak" ] && peak=$rss
        [ "$(echo "$status" | jq -r .scraping)" = true ] || break
        sleep 20
    done
    # Only a run that reports completing counts; a failed or cancelled one
    # would otherwise look like a fast scrape.
    if [ "$(echo "$status" | jq -r .state)" != completed ]; then
        echo "scrape did not complete: $status" >&2
        exit 1
    fi
    {
        echo "scrape_scraper $scraper force=$force"
        echo "scrape_seconds $(( $(date +%s) - start ))"
        echo "rss_mb_peak_sampled $peak"
        echo "core $(core_status)"
    } | tee "$dir/scrape.txt"
    finish scrape
    ;;
api)
    begin api
    port="${API_PORT:-27497}"
    ssh "${ssh_opts[@]}" -o ExitOnForwardFailure=yes -f -N -M -S "$dir/tunnel.sock" \
        -L "$port:127.0.0.1:7497" "${DEVICE:-root@${MISTER_IP:?set DEVICE or MISTER_IP}}"
    trap 'ssh -S "$dir/tunnel.sock" -O exit x 2> /dev/null || true' EXIT
    core_cpu_ticks() {
        remote << 'EOF'
p="$(ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1)"
cut -d' ' -f14,15 "/proc/$p/stat" | awk '{print $1 + $2}'
EOF
    }
    cpu_before="$(core_cpu_ticks)"
    start=$(date +%s)
    # Covers any earlier run on this device fetched are not cold again; the
    # list lives beside the labels and grows with each run.
    go run ./scripts/device-perf/apiload -url "ws://127.0.0.1:$port/api/v0.1" -out "$dir/api.json" \
        -used-covers "$out/used-covers.txt" "$@" |
        tee "$dir/api.txt"
    cpu_after="$(core_cpu_ticks)"
    echo "core_cpu_seconds $(( (cpu_after - cpu_before) / 100 )) over $(( $(date +%s) - start )) s" |
        tee -a "$dir/api.txt"
    echo "core $(core_status)" | tee -a "$dir/api.txt"
    finish api
    ;;
startup)
    mode="${1:-warm}"
    runs="${2:-3}"
    case "$mode" in warm | staged | cold) ;; *)
        echo "startup mode must be warm, staged or cold" >&2
        exit 1
        ;;
    esac
    service="${SERVICE:-/media/fat/Scripts/zaparoo.sh}"
    begin "startup-$mode"
    want_readers="${READERS:-$(api_ok readers | jq '.result.readers | length')}"
    : > "$dir/startup-$mode-runs.txt"
    for r in $(seq 1 "$runs"); do
        if [ "$mode" = cold ]; then
            remote << 'EOF' || true
sync
reboot
EOF
            sleep 20
            until remote <<< 'true' 2> /dev/null; do sleep 2; done
        fi
        # Prints the run's milestones in ms from t0, then "---" and every
        # Core log line, which the host times against t0.
        remote "$service" "$mode" "$want_readers" "${SCAN:-}" "$token_file" "$core_logs" "${SETTLE:-20}" << 'EOF' > "$dir/startup-$mode-$r.raw"
svc="$(echo "$1" | base64 -d)"
mode="$(echo "$2" | base64 -d)"
want="$(echo "$3" | base64 -d)"
scan="$(echo "$4" | base64 -d)"
token="$(echo "$5" | base64 -d)"
logs="$(echo "$6" | base64 -d)"
settle="$(echo "$7" | base64 -d)"
ms() { date +%s%3N; }
core_pid() { ps -o pid,args | grep '[z]aparoo[^ ]* -service exec' | awk '{print $1}' | head -1; }
rpc() {
    curl -s -m 10 -H 'Content-Type: application/json' \
        -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"$1\",\"params\":${2:-null}}" \
        http://127.0.0.1:7497/api/v0.1
}
if [ "$mode" = cold ]; then
    # Booted at: now less uptime, read back to back.
    now=$(ms)
    up=$(awk '{ printf "%d", $1 * 1000 }' /proc/uptime)
    t0=$((now - up))
    echo "boot_t0 $t0 core_started_ticks $(cut -d' ' -f22 "/proc/$(core_pid)/stat" 2> /dev/null)"
else
    p="$(core_pid)"
    staged=""
    [ -n "$p" ] && staged="$(readlink "/proc/$p/exe")"
    "$svc" -service stop > /dev/null 2>&1 || true
    i=0
    while [ -n "$(core_pid)" ] && [ $i -lt 150 ]; do sleep 0.2; i=$((i + 1)); done
    # Removing the staged copy and its manifest makes the start hash and copy
    # the launcher again, which is what the first start of a new build does.
    if [ "$mode" = staged ] && [ -n "$staged" ]; then
        rm -f "$staged" "$(dirname "$staged")/service_manifest.json"
    fi
    sync
    sleep 2
    t0=$(ms)
    "$svc" -service start > /dev/null 2>&1
    echo "start_cmd $(($(ms) - t0))"
fi
echo "t0 $t0"
until rpc version | grep -q '"version"'; do
    [ $(($(ms) - t0)) -gt 300000 ] && { echo "api never answered"; exit 1; }
    sleep 0.1
done
echo "api $(($(ms) - t0))"
if [ -n "$scan" ]; then
    printf '%s' "$scan" > "$token"
    echo "scan_written $(($(ms) - t0))"
fi
rpc launchers > /dev/null
echo "launchers $(($(ms) - t0))"
last=-1
end=$(($(ms) + 20000))
while [ "$(ms)" -lt "$end" ]; do
    n=$(rpc readers | grep -o '"readerId"' | wc -l)
    if [ "$n" != "$last" ]; then
        echo "readers_$n $(($(ms) - t0))"
        last=$n
    fi
    [ "$n" -ge "$want" ] && break
    sleep 0.25
done
[ -n "$scan" ] && : > "$token"
# Startup work deferred to the first quiet moment logs its milestones later.
while [ $(($(ms) - t0)) -lt $((settle * 1000)) ]; do sleep 1; done
p="$(core_pid)"
echo "pid $p $(readlink "/proc/$p/exe")"
echo "rss_kb $(awk '/^VmRSS/{print $2}' "/proc/$p/status")"
echo ---
for f in $(ls -tr $logs 2> /dev/null); do grep -h '^{' "$f"; done
EOF
        t0="$(awk '$1 == "t0" { print $2 }' "$dir/startup-$mode-$r.raw")"
        # Log lines from this start, as ms after t0 and the gap since the
        # line before; trace and per-poll reader chatter left out.
        sed '1,/^---$/d' "$dir/startup-$mode-$r.raw" |
            jq -R -r --argjson t0 "$t0" '
                def epoch_ms: capture("^(?<d>[0-9-]+T[0-9:]+)(?<f>\\.[0-9]+)?(?<z>Z|[+-][0-9]{2}:[0-9]{2})$")
                    | ((.d + "Z") | fromdateiso8601) as $s
                    | ((.f // ".0") | tonumber) as $f
                    | (if .z == "Z" then 0 else ((.z[1:3] | tonumber) * 3600 + (.z[4:6] | tonumber) * 60)
                        * (if .z[0:1] == "+" then 1 else -1 end) end) as $off
                    | (($s - $off) * 1000 + $f * 1000 | floor);
                fromjson? | select(.level != "trace") | select(.time) | (.time | epoch_ms) as $t
                | select($t >= $t0 - 1000) | "\($t - $t0)\t\(.level)\t\(.message)\(if .duration then " (" + (.duration | tostring) + ")" else "" end)"' |
            awk -F'\t' 'BEGIN { p = "" } { g = (p == "") ? 0 : $1 - p; p = $1; printf "%7d %6d %-5s %s\n", $1, g, $2, $3 }' \
                > "$dir/startup-$mode-$r.log"
        {
            echo "== run $r"
            sed -n '1,/^---$/p' "$dir/startup-$mode-$r.raw" | grep -v -e '^---$' -e '^t0 '
            # The same milestones as Core logged them, free of the polling
            # interval; the first match of each.
            awk '{ m = substr($0, 22) }
                !a && m ~ /^API service reported ready/ { a = 1; print "log_api", $1 }
                !d && m ~ /^databases opened/ { d = 1; print "log_databases", $1 }
                !l && m ~ /^launcher cache initialized \(/ { l = 1; print "log_launchers", $1 }
                !c && m ~ /^cached slug search cache load completed/ { c = 1; print "log_search_cache", $1 }
                !f && m ~ /service fully initialized/ { f = 1; print "log_initialized", $1 }
                !s && m ~ /^scan to launch/ { s = 1; print "log_scan_launch", $1 }' "$dir/startup-$mode-$r.log"
        } | tee -a "$dir/startup-$mode-runs.txt"
        [ "$r" -lt "$runs" ] && sleep 30
    done
    awk '$1 ~ /^(start_cmd|api|launchers|readers_[0-9]+|log_[a-z_]+)$/ { v[$1] = v[$1] " " $2; n[$1]++ }
        END { for (k in v) { m = split(substr(v[k], 2), s, " "); asort(s)
            printf "startup_%s_ms_median %s\tn=%d min=%s max=%s\n", k, s[int((m + 1) / 2)], m, s[1], s[m] } }' \
        "$dir/startup-$mode-runs.txt" | sort | tee "$dir/startup-$mode.txt"
    finish "startup-$mode"
    ;;
compare)
    other="${1:?second label}"
    if [ -f "$out/$label/api.json" ] && [ -f "$out/$other/api.json" ]; then
        echo "== api: $label | $other"
        go run ./scripts/device-perf/apiload -compare "$out/$label/api.json,$out/$other/api.json"
    fi
    for f in idle index scrape scan startup-warm startup-staged startup-cold; do
        a="$out/$label/$f.txt"
        b="$out/$other/$f.txt"
        [ -f "$a" ] && [ -f "$b" ] || continue
        echo "== $f: $label | $other"
        paste -d'|' "$a" "$b" | column -t -s'|'
    done
    ;;
*)
    echo "unknown command $cmd" >&2
    exit 1
    ;;
esac
