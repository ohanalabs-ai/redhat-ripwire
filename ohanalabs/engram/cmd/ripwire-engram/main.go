// ripwire-engram is the manifest entrypoint of the ripwire image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	ripwire-engram index   materialize the source, run ripwire's map, write $ENGRAM_OUT/ripwire-ready.json, print the fragment
//	ripwire-engram query   (P7) one code_* row from CODEINTEL_QUERY; refused here until then
//
// Exit codes follow the contract: 0 full, 1 partial (stdout valid), 2 failed (stdout discarded).
// stderr (kept by the runner, never parsed) carries one "ripwire-engram start" and one "ripwire-engram end" line with the
// build identity, the tool version, the inputs and the exit mapping: enough to debug a sandbox run from its log alone.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/ohanalabs-ai/redhat-ripwire/ohanalabs/engram/wrapper"
)

// set with -ldflags "-X main.revision=<commit> -X main.image=<repository>" (ohanalabs/docker/ripwire.Dockerfile)
var (
	revision = ""
	image    = ""
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if revision != "" {
		wrapper.Revision = revision
	}
	if image != "" {
		wrapper.ImageRepo = image
	}
	mode := ""
	if len(args) == 1 {
		mode = args[0]
	}
	if mode != "index" && mode != "query" {
		fmt.Fprintln(os.Stderr, "usage: ripwire-engram index|query")
		return 2
	}
	e, err := wrapper.ReadEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram:", err)
		return 2
	}
	ctx := context.Background()
	wrapper.Runtime = runtime.Version() + "; " + wrapper.ToolVersion(ctx, e, wrapper.Exec{})
	started := time.Now()
	fmt.Fprintf(os.Stderr, "ripwire-engram start: mode=%s wrapper=%s revision=%s image=%s runtime=%q repo=%s sha=%s root=%s out=%s\n",
		mode, wrapper.DefaultVersion, wrapper.Revision, wrapper.ImageRepo, wrapper.Runtime, e.RepoNodeID, e.RepoSHA, e.RepoRoot, e.Out)
	rc := index(ctx, e, mode, started)
	fmt.Fprintf(os.Stderr, "ripwire-engram end: mode=%s exit=%d duration_ms=%d\n", mode, rc, time.Since(started).Milliseconds())
	return rc
}

func index(ctx context.Context, e wrapper.Env, mode string, started time.Time) int {
	if mode == "query" {
		fmt.Fprintln(os.Stderr, "ripwire-engram: query mode ships with vionix-engram R1 P7 (CODEINTEL_QUERY); not in this build")
		return 2
	}
	r, err := wrapper.Index(ctx, e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram index:", err)
		return 2
	}
	fmt.Fprintf(os.Stderr, "ripwire-engram index: effect=%s no_input=%t files=%d\n", r.Outcome.Effect, r.NoInput, len(r.Files))
	if r.Outcome.WrapperExit == 2 {
		fmt.Fprintln(os.Stderr, "ripwire-engram index:", r.Outcome.Warning)
		return 2
	}
	if err := wrapper.WriteFragment(os.Stdout, e, "ripwire-index", "ripwire-index-readiness", r, started, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram: write fragment:", err)
		return 2
	}
	return r.Outcome.WrapperExit
}
