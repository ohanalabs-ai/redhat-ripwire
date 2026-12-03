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

echo "==> all smoke checks passed"
