# OhanaLabs Vionix integration of redhat-et/ripwire

This fork (https://github.com/ohanalabs-ai/redhat-ripwire) publishes **one image**,
`ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire`. Rekorda (vionix-engram) runs it at query time, in Substrate, behind the
`code_*` tools on the memories MCP. The design is `docs/design/reib20-code-intelligence-and-ripwire.md` in
https://github.com/ohanalabs-ai/vionix-engram.

## Branches

- `main` mirrors upstream `main`.
- `vionix/main` is **an upstream release tag** (today `v0.7.0`, commit `5a3df049e`, tag object `3c7af32`) **plus
  OhanaLabs-only files**. No upstream file is changed. The OhanaLabs files are:
  - `ohanalabs/**`;
  - `docker-compose.vionix.yaml`;
  - `.dockerignore`;
  - `.github/workflows/vionix-*.yaml`.

## Images and tags

| Event | Tag |
|---|---|
| PR to `vionix/main` | `ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire/pr/<n>:<sha7>` (deleted on close) |
| push to `vionix/main` | `ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire:vionix-main-<sha7>` |

The image is amd64 by default. Dispatch the workflow with both platforms when arm64 is needed.

## Local use

```bash
docker compose -f docker-compose.vionix.yaml build ripwire
docker compose -f docker-compose.vionix.yaml --profile smoke run --rm smoke
# against a checkout (read-only, network none):
docker run --rm --network none --read-only --tmpfs /tmp -e HOME=/tmp \
  -v "$PWD/data/<repo>:/workspace/<repo>:ro" ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire:local \
  /workspace/<repo> --callers=<Symbol> --json
```

**The rules Rekorda depends on** (REFERENCE_GUIDE §2, §6, §8, §14):
- never pass a git URL as the root, because Ripwire would shallow-clone it;
- the history verbs need real git history;
- `--json` covers only an allow-list of verbs;
- exit codes 0–5 are part of the contract.

## The Rekorda wrapper (`ohanalabs/engram`)

Rekorda's Substrate runner never starts the image ENTRYPOINT: it starts the manifest entrypoint, with cwd `/`, a fresh env
and a read-only checkout (vionix-engram `docs/design/reib20-code-intelligence-and-ripwire.md` §3.2). The image therefore
carries `/opt/engram/bin/ripwire-engram`, a static Go binary built from `ohanalabs/engram`, and its manifest
`/engram/analyzer.yaml` (`ohanalabs/engram/engram-analyzer.yaml`, analyzer `ripwire-index`, contract `engram-analyzer/v1`).

- `ripwire-engram index`: HOME/TMPDIR/XDG_CACHE_HOME under `$ENGRAM_OUT/.scratch` (never collected); a staged history
  snapshot (`repo.bundle` + `engram-history.json` at `REPO_ROOT`) is unbundled there (never `git clone`), else the tree is
  indexed; writes `$ENGRAM_OUT/ripwire-ready.json` (no time, host or path: byte-identical across runs) and prints an
  empty-graph fragment. An empty tree is the contract's "no input" (exit 0, `metadata.no_input: true`).
- exit codes: ripwire 0 → 0; 1 refused → **1** (effect `refused`; owner 2026-12-04: a partial run keeps its artifacts, so
  the refusal's record and reason survive; the design's §3.2 said 2); 2 gate → 0 (warning); 3 over budget → 1 (partial);
  4 test obligation → 0 (warning); 5 memory guard → 1 (partial); anything else → 2 (`wrapper/exitmap.go`, table-tested).
- `diagnostics.txt` (declared in both manifests): the last 8 KiB of everything written to stderr, the wrapper's lines AND
  ripwire's own, on every run. The Substrate runner keeps stderr only in memory and never logs it; this artifact is the
  stderr of a sandbox run (collected for exit 0 and 1). A refusal's reason is also in `metadata.warnings` of the fragment.
- `ripwire-engram query` (mode `query`, `ohanalabs/engram/engram-analyzer.query.yaml` → `/engram/modes/query.yaml`, analyzer
  `ripwire-query`; contract §1.2: the same entrypoint, `args: ["query"]`): one `code_*` row from `CODEINTEL_QUERY`
  (`api/codeintel/query-request.v1.json`, validated exactly: 4 KiB, no unknown field, row, ≤ 24 allow-listed `--verb[=value]`
  tokens of ≤ 560 bytes, ranges). Runs `ripwire <root> <token>...` as argv (never a shell: a value with spaces stays one
  element) and writes `query-result` (ripwire's stdout, byte for byte; JSON with `--json`, else XML) and `query-run.json`
  (row, tokens, snapshot, both exits, effect, ripwire's refusal reason, result size + sha256; no time: byte-identical
  across runs). The wrapper never merges or verifies: the facade does (vionix-engram P7b). No argument = `index`.
- V03 from the index (voting app @6ffb0a5, 2026-12-04): T1 `--callers=UpdateVote --json` → def `worker/Program.cs:133`,
  caller `Main` `:15` `sites_at ["53"]`; E2 `--expand=UpdateVote` → the body from `l="133"`, whose lines put `INSERT INTO votes`
  at 138 and `UPDATE votes` at 145.
- Tests: `cd ohanalabs/engram && go test ./...` (also run in the image build); smoke step 6 runs the wrapper in the image.

### Debugging a wrapper run

- **Who built it:** every fragment's `metadata` names the build. `version` is the wrapper (= `engram-analyzer.yaml`
  `version`, tested); `revision` is the fork commit (CI: `GITHUB_SHA` through compose `VCS_REF`), so the published tag is
  `vionix-main-<revision[:7]>`; `image` is the repository (or the runner's `ANALYZER_IMAGE`); `analyzer_runtime` is the
  wrapper's Go version plus the first line of `ripwire --version` as it ran. Before 2026-12-04 the version said `local`.
- **What it did:** stderr has one `ripwire-engram start:` line (mode, wrapper, revision, image, runtime, repo, sha, root,
  out), one `ripwire-engram index:` line (effect, no_input, files) and one `ripwire-engram end:` line (exit, duration_ms).
  The Substrate runner keeps only an 8 KiB stderr tail in memory and never logs it (it may name tenant paths), so on a
  sandbox run read the **receipt** (`t/<tk>/receipts/<executionId>.json`: status, exitCode, durationMs, fragmentSha256) and
  the **fragment** (`fragmentKey`); reproduce locally with the contract run below to see stderr.
- **Reproduce a sandbox run locally:** the tree at `/repo` read-only, `--network none --read-only --cap-drop ALL`, a
  non-root uid, cwd `/`, `env -i PATH=… REPO_NODE_ID=… REPO_SHA=… REPO_ROOT=/repo ENGRAM_OUT=/workspace/out/x
  /opt/engram/bin/ripwire-engram index` (`--tmpfs /workspace:uid=<uid>`).
- **A refused query keeps its reason (since 2026-12-04):** ripwire exit 1 → wrapper exit 1 (effect `refused`), so
  `query-run.json` (`reason`), `diagnostics.txt` and the fragment's `warnings` all carry it. Example: `--uses=X --json` →
  "ripwire: --json is not yet supported for --uses". Only a true failure (exit 2: bad request, crash, over cap) loses its
  artifacts; read the receipt's exitCode and reproduce locally.
- **zsh does not word-split** an unquoted `$a`: `ripwire /repo $a` with `a="--callers=X --json"` passes ONE argument, and
  ripwire answers "symbol not found: X --json" (exit 1) while still printing an answer. Not a ripwire bug; use bash arrays.
- **Known traps (2026-12-04):** on an arm64 Mac the amd64 image segfaults in the index run (signal 11: the emulator has no
  AVX) while `--version` works — not a bug, real amd64 nodes run it (0.45 s on rekorda-prd); Docker Desktop mounts an EMPTY
  directory for paths it does not share (`/var/folders/...`), which the wrapper reports as no input; `--tmpfs` is `noexec`
  by default.

## Upgrading to a new upstream release

1. Fetch the upstream tag: `git fetch upstream tag vX.Y.Z`.
2. Branch from it: `git switch -c sync/vX.Y.Z vX.Y.Z^{commit}`.
3. Carry over the OhanaLabs files: `git checkout origin/vionix/main -- ohanalabs docker-compose.vionix.yaml .dockerignore
   .github/workflows/vionix-docker-ripwire.yaml .github/workflows/vionix-smoke-ripwire.yaml
   .github/workflows/vionix-cpp-ripwire.yaml`.
4. Bump `RIPWIRE_UPSTREAM_VERSION` in `docker-compose.vionix.yaml`.
5. Open a PR against `vionix/main`. The smoke workflow must pass.
6. Reset `vionix/main` to the merged result.

## License

Ripwire is Apache-2.0 (`LICENSE`, `THIRD_PARTY.md`), and the image ships both files under `/usr/share/doc/ripwire/`.
The OhanaLabs files are Apache-2.0 as well.
