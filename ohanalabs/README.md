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
- exit codes: ripwire 0 → 0; 1 refused → 2; 2 gate → 0 (warning); 3 over budget → 1 (partial); 4 test obligation → 0
  (warning); 5 memory guard → 1 (partial); anything else → 2 (`wrapper/exitmap.go`, table-tested).
- `ripwire-engram query` (the `code_*` rows from `CODEINTEL_QUERY`) ships with vionix-engram R1 P7.
- Tests: `cd ohanalabs/engram && go test ./...` (also run in the image build); smoke step 6 runs the wrapper in the image.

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
