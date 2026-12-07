#!/bin/bash
# Sweep all argv-corpus sources into ~/scaleplex-corpus/.
#
# Pulls:
#   1. Worker NFS captures from a prod `plex` worker pod
#      (<corpus dir>/<sid>.json — written by the worker's
#      persistArgvCapture when WORKER_DUMP_ARGV=1 is set on the DS).
#      The corpus dir is the worker's $WORKER_ARGV_CORPUS_DIR (default
#      /transcode/_argv-corpus); it is read from the pod, so a corpus
#      mounted only into the workers (not PMS) works.
#   2. Worker NFS captures from a `plex-test` worker pod (same model).
#   3. Worker stderr lines from kubectl logs (Go %q-printed argv
#      slices + rewriter changes + outcome). Captures both `plex` and
#      `plex-test` worker DSes.
#
# Auto-detects each file's format (JSON vs NUL-args). Idempotent —
# only adds new captures to the corpus.
#
# Run anytime to refresh the corpus from current cluster state. Logs
# rotate after a few hours, NFS captures persist longer; sweep
# regularly if you care about the log-only outcome data
# (segments_created, exit_reason, encode_speed).

set -euo pipefail

CORPUS_DIR="${CORPUS_DIR:-$HOME/scaleplex-corpus}"
TMP="$(mktemp -d -t argv-sweep.XXXXXX)"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$CORPUS_DIR"

EXTRACT_BIN="$(dirname "$(readlink -f "$0")")/argv-extract"
if [ ! -x "$EXTRACT_BIN" ]; then
  EXTRACT_BIN="$(go env GOPATH)/bin/argv-extract"
fi
if [ ! -x "$EXTRACT_BIN" ]; then
  # Fall back to building on-the-fly.
  EXTRACT_BIN="$TMP/argv-extract"
  go build -o "$EXTRACT_BIN" "$(dirname "$(readlink -f "$0")")"
fi

SWEEP_ARGS=()

# Sweep the argv corpus via a worker pod in $ns. The worker writes the
# captures as its own uid, so it can read them back without root
# (NFS root_squash). Only top-level *.json files are copied:
# argv-extract reads the dir flat, and archived subdirs (e.g.
# legacy-YYYY-MM-DD) can hold millions of files.
sweep_ns() {
  local ns="$1"
  local pod dir
  pod="$(kubectl -n "$ns" get pod -l app.kubernetes.io/controller=worker \
    -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [ -z "$pod" ] && { echo "→ $ns: no worker pod, skipping"; return; }
  if ! dir="$(kubectl -n "$ns" exec "$pod" -- \
    sh -c 'printf %s "${WORKER_ARGV_CORPUS_DIR:-/transcode/_argv-corpus}"')" \
    || [ -z "$dir" ]; then
    echo "→ $ns: could not read the corpus dir from $pod, skipping"
    return
  fi
  echo "→ sweeping $ns corpus $dir via $pod"
  mkdir -p "$TMP/$ns/corpus"
  kubectl -n "$ns" exec "$pod" -- sh -c \
    'cd "$1" && find . -maxdepth 1 -type f -name "*.json" -print0 | tar cf - --null -T -' \
    _ "$dir" 2>/dev/null | tar xf - -C "$TMP/$ns/corpus" 2>/dev/null || true
  if [ -z "$(ls -A "$TMP/$ns/corpus")" ]; then
    echo "→ $ns: WARN no captures copied from $dir"
    return
  fi
  SWEEP_ARGS+=(-sweep "$TMP/$ns/corpus")
}

# 1. Prod plex corpus.
sweep_ns plex

# 2. Plex-test corpus.
sweep_ns plex-test

# 3. Worker logs — argv lines + outcome metadata (rewriter changes,
# segments_created, exit_reason, encode_speed). Tail both ns worker DSes.
echo "→ extracting from worker logs + sweep dirs"
{
  for ns in plex plex-test; do
    kubectl -n "$ns" logs -l app.kubernetes.io/controller=worker \
      --tail=99999 --since="${SINCE:-24h}" --prefix=true 2>/dev/null || true
  done
} | "$EXTRACT_BIN" -corpus "$CORPUS_DIR" "${SWEEP_ARGS[@]}"

echo "→ corpus at $CORPUS_DIR ($(ls "$CORPUS_DIR" | wc -l) entries)"
