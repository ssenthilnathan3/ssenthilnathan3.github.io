#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export GOMAXPROCS="${GOMAXPROCS:-4}"
export CGO_ENABLED=1
work=$(mktemp -d)
pid=
cleanup() {
    if [[ -n "$pid" ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
go build -o "$work/bench" .

start_service() {
    "$work/bench" -mode "$1" -dir "$dir" "${@:2}" > "$work/ready" &
    pid=$!
    until [[ -S "$dir/socket" ]]; do
        kill -0 "$pid"
        sleep 0.02
    done
}

stop_service() {
    kill "$pid"
    wait "$pid" 2>/dev/null || true
    pid=
    rm -- "$dir/socket"
}

header='urls,mode,workers,lookups,p50_ns,p95_ns,lookups_per_s,client_pss_kib,service_pss_kib,index_bytes,db_bytes'
echo "repeat,$header"
for urls in 10000 100000 1000000; do
    dir="$work/$urls"
    mkdir "$dir"
    "$work/bench" -mode prepare -dir "$dir" -urls "$urls"
    for repeat in 1 2 3; do
        for workers in 1 4; do
            for mode in mmap sqlite-local echo sqlite-ipc; do
                server=0
                case "$mode" in
                    echo) start_service serve-echo; server="$pid" ;;
                    sqlite-ipc) start_service serve-sqlite; server="$pid" ;;
                esac
                printf '%s,' "$repeat"
                "$work/bench" -mode "$mode" -dir "$dir" -urls "$urls" \
                    -workers "$workers" -server-pid "$server"
                if [[ "$server" != 0 ]]; then stop_service; fi
            done
        done
    done
done

# Optional: collect separate profiles, outside the timed comparison.
if [[ $# -eq 1 ]]; then
    profiles=$(realpath "$1")
    mkdir -p "$profiles"
    "$work/bench" -mode mmap -dir "$dir" -urls "$urls" -lookups 8000000 \
        -profile "$profiles/mmap.pprof" > /dev/null
    start_service serve-sqlite -profile "$profiles/sqlite-service.pprof"
    "$work/bench" -mode sqlite-ipc -dir "$dir" -urls "$urls" -lookups 500000 \
        -profile "$profiles/sqlite-client.pprof" > /dev/null
    wait "$pid"
    pid=
fi
