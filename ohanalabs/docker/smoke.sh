#!/usr/bin/env bash
# OhanaLabs Vionix integration (not upstream): a smoke test of the ripwire image, covering the calls Rekorda makes.
# It runs inside the image with network none (docker-compose.vionix.yaml, profile smoke). It builds a tiny git fixture
# with history, then checks:
#   1. --version;
#   2. the determinism contract: the default map twice, byte-identical, and the warm run equals --no-cache;
#   3. a --callers --json answer that names the known caller, with its path:line;
#   4. a history verb (--cochange) on a two-commit history;
#   5. a refusal (exit 1) for an unknown symbol, never a silent empty answer.
set -euo pipefail

fail() { echo "FAIL $*"; exit 1; }
ok() { echo "ok $*"; }

W="$(mktemp -d)"
OUT="$(mktemp -d)" # outside the tree: an output written inside it is crawled by the next run (REFERENCE_GUIDE §8)
cd "$W"
git init -q -b main .
git config user.email smoke # any string works; no "@", so upstream's public-content gate (arm 5b) passes
git config user.name smoke
mkdir -p worker vote
cat > worker/Program.cs <<'CS'
namespace Worker {
  public class Program {
    public static void Main(string[] args) {
      UpdateVote("a", "b");
    }
    private static void UpdateVote(string voterId, string vote) {
      System.Console.WriteLine(voterId + vote);
    }
  }
}
CS
cat > vote/app.py <<'PY'
def get_redis():
    return None

def hello():
    r = get_redis()
    return r
PY
git add -A && git commit -qm "fixture: first"
# --cochange reports a pair only with 3+ shared commits in its window (observed on v0.7.0), so co-change them 3 more times.
for i in 1 2 3; do
  echo "// touch $i" >> worker/Program.cs && echo "# touch $i" >> vote/app.py
  git add -A && git commit -qm "fixture: co-change $i"
done

echo "==> 1 version"
ripwire --version || fail "--version"
ok version

echo "==> 2 determinism"
ripwire . > "$OUT/a"
ripwire . > "$OUT/b"
ripwire . --no-cache > "$OUT/c"
cmp -s "$OUT/a" "$OUT/b" || fail "two runs differ"
cmp -s "$OUT/a" "$OUT/c" || fail "warm run differs from --no-cache"
ok "byte-identical ($(wc -c < "$OUT/a") bytes)"

echo "==> 3 callers --json"
ripwire . --callers=UpdateVote --json > "$OUT/callers.json" || fail "--callers exit $?"
grep -q 'Main' "$OUT/callers.json" || { cat "$OUT/callers.json"; fail "Main is not a caller of UpdateVote"; }
grep -q 'worker/Program.cs:3' "$OUT/callers.json" || { cat "$OUT/callers.json"; fail "no path:line for Main"; }
ok "callers name Main at worker/Program.cs:3"

echo "==> 4 cochange (history)"
ripwire . --cochange > "$OUT/cochange.xml" || fail "--cochange exit $?"
grep -q 'Program.cs' "$OUT/cochange.xml" || { cat "$OUT/cochange.xml"; fail "cochange does not name Program.cs"; }
ok cochange

echo "==> 5 refusal on an unknown symbol"
set +e
ripwire . --callers=NoSuchSymbolAnywhere > "$OUT/refused.out" 2> "$OUT/refused.err"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "unknown symbol: exit $rc, want 1"
ok "refused (exit 1): $(head -c 160 "$OUT/refused.err")"

echo "==> 6 the Rekorda wrapper (engram-analyzer/v1 index run, ohanalabs/engram)"
W6="$OUT/engram"
mkdir -p "$W6"
# the wrapper: in the image at /opt/engram/bin; elsewhere (the C++ workflow) built by the caller and passed as RIPWIRE_ENGRAM
WR="${RIPWIRE_ENGRAM:-/opt/engram/bin/ripwire-engram}"
[ -x "$WR" ] || fail "no wrapper at $WR (set RIPWIRE_ENGRAM to a built ohanalabs/engram/cmd/ripwire-engram)"
# exactly what the Substrate runner does: cwd /, a fresh env, the manifest entrypoint (never the image ENTRYPOINT)
(cd / && env -i PATH="$PATH" REPO_NODE_ID=devsecops::repo::github.com/smoke/fixture REPO_SHA="$(git -C "$W" rev-parse HEAD)" \
  REPO_ROOT="$W" ENGRAM_OUT="$W6/a" "$WR" index > "$W6/frag-a.json") || fail "wrapper index exit $?"
(cd / && env -i PATH="$PATH" REPO_NODE_ID=devsecops::repo::github.com/smoke/fixture REPO_SHA="$(git -C "$W" rev-parse HEAD)" \
  REPO_ROOT="$W" ENGRAM_OUT="$W6/b" "$WR" index > "$W6/frag-b.json") || fail "wrapper index exit $? (2nd)"
grep -q '"symbols"' "$W6/a/ripwire-ready.json" || { cat "$W6/a/ripwire-ready.json"; fail "no gauges in ripwire-ready.json"; }
cmp -s "$W6/a/ripwire-ready.json" "$W6/b/ripwire-ready.json" || fail "ripwire-ready.json differs across two runs"
grep -q '"analyzer":"ripwire-index"' "$W6/frag-a.json" || { cat "$W6/frag-a.json"; fail "fragment without metadata.analyzer"; }
set +e
(cd / && env -i PATH="$PATH" REPO_ROOT="$W" ENGRAM_OUT="$W6/c" "$WR" index > /dev/null 2>&1)
rc=$?
set -e
[ "$rc" -eq 2 ] || fail "wrapper without REPO_NODE_ID: exit $rc, want 2"
ok "wrapper: ripwire-ready.json byte-identical twice, fragment ok, no REPO_NODE_ID -> exit 2"

echo "==> 7 the Rekorda wrapper, query mode (CODEINTEL_QUERY, mode query: engram-analyzer.query.yaml)"
Q='{"row":"T1","argvTokens":["--callers=UpdateVote","--json"],"limit":10,"depth":1,"budget":16000}'
for n in a b; do
  (cd / && env -i PATH="$PATH" REPO_NODE_ID=devsecops::repo::github.com/smoke/fixture REPO_SHA="$(git -C "$W" rev-parse HEAD)" \
    REPO_ROOT="$W" ENGRAM_OUT="$W6/q$n" CODEINTEL_QUERY="$Q" "$WR" query > "$W6/qfrag-$n.json") || fail "wrapper query exit $?"
done
grep -q 'worker/Program.cs:3' "$W6/qa/query-result" || { cat "$W6/qa/query-result"; fail "query-result does not name Main at worker/Program.cs:3"; }
cmp -s "$W6/qa/query-result" "$W6/qb/query-result" || fail "query-result differs across two runs"
cmp -s "$W6/qa/query-run.json" "$W6/qb/query-run.json" || fail "query-run.json differs across two runs"
grep -q '"analyzer":"ripwire-query"' "$W6/qfrag-a.json" || { cat "$W6/qfrag-a.json"; fail "query fragment without metadata.analyzer"; }
set +e
(cd / && env -i PATH="$PATH" REPO_NODE_ID=devsecops::repo::github.com/smoke/fixture REPO_ROOT="$W" ENGRAM_OUT="$W6/qc" \
  CODEINTEL_QUERY='{"row":"T1","argvTokens":["--mcp"],"limit":1,"depth":1,"budget":1}' "$WR" query > /dev/null 2>&1); rc=$?
set -e
[ "$rc" -eq 2 ] || fail "a non-allow-listed token (--mcp): exit $rc, want 2"
# a RIPWIRE refusal (unknown symbol): exit 1 so its record survives (owner 2026-12-04), reason in query-run.json + diagnostics.txt
set +e
(cd / && env -i PATH="$PATH" REPO_NODE_ID=devsecops::repo::github.com/smoke/fixture REPO_ROOT="$W" ENGRAM_OUT="$W6/qd" \
  CODEINTEL_QUERY='{"row":"T1","argvTokens":["--callers=NoSuchSymbolAnywhere","--json"],"limit":1,"depth":1,"budget":1}' "$WR" query > /dev/null 2>&1); rc=$?
set -e
[ "$rc" -eq 1 ] || fail "a ripwire refusal: exit $rc, want 1 (partial: the run record survives)"
grep -q '"effect": "refused"' "$W6/qd/query-run.json" || { cat "$W6/qd/query-run.json"; fail "query-run.json effect is not refused"; }
grep -q '"reason": "ripwire: --callers symbol not found' "$W6/qd/query-run.json" || { cat "$W6/qd/query-run.json"; fail "query-run.json lacks ripwire's reason"; }
grep -q 'symbol not found' "$W6/qd/diagnostics.txt" || { cat "$W6/qd/diagnostics.txt"; fail "diagnostics.txt lacks ripwire's stderr"; }
ok "query: callers name Main at worker/Program.cs:3, byte-identical twice; --mcp refused (exit 2); ripwire refusal -> exit 1 with its reason kept"

echo "==> all smoke checks passed"
