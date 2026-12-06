// ripwire-engram is the manifest entrypoint of the ripwire image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	ripwire-engram [index]  materialize the source, run ripwire's map, write $ENGRAM_OUT/ripwire-ready.json, print the fragment
//	                        (the default use: engram-analyzer.yaml's entrypoint has no argument, contract §1.2)
//	ripwire-engram query    one code_* row from CODEINTEL_QUERY (mode `query`, engram-analyzer.query.yaml args ["query"]):
//	                        write $ENGRAM_OUT/query-result (ripwire's stdout) + query-run.json, print the fragment
//	ripwire-engram verify   the facade's citations re-read in the checkout (mode `verify`, engram-analyzer.verify.yaml args ["verify"]):
//	                        CODEINTEL_VERIFY in, $ENGRAM_OUT/verify-result.json out (no fragment, no file contents)
//
// Exit codes follow the contract: 0 full, 1 partial (stdout valid), 2 failed (stdout discarded).
// stderr (kept by the runner, never parsed) carries one "ripwire-engram start" and one "ripwire-engram end" line with the
// build identity, the tool version, the inputs and the exit mapping: enough to debug a sandbox run from its log alone.
package main

import (
	"context"
	"fmt"
	"io"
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
	diag := wrapper.NewDiag()
	wrapper.Stderr = io.MultiWriter(os.Stderr, diag)
	if revision != "" {
		wrapper.Revision = revision
	}
	if image != "" {
		wrapper.ImageRepo = image
	}
	mode := "index" // the default use (no argument)
	if len(args) == 1 {
		mode = args[0]
	}
	if len(args) > 1 || (mode != "index" && mode != "query" && mode != "verify") {
		fmt.Fprintln(wrapper.Stderr, "usage: ripwire-engram [index|query|verify]")
		return 2
	}
	e, err := wrapper.ReadEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram:", err)
		return 2
	}
	ctx := context.Background()
	wrapper.Runtime = runtime.Version() + "; " + wrapper.ToolVersion(ctx, e, wrapper.Exec{})
	started := time.Now()
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram start: mode=%s wrapper=%s revision=%s image=%s runtime=%q repo=%s sha=%s root=%s out=%s\n",
		mode, wrapper.DefaultVersion, wrapper.Revision, wrapper.ImageRepo, wrapper.Runtime, e.RepoNodeID, e.RepoSHA, e.RepoRoot, e.Out)
	rc := index(ctx, e, mode, started)
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram end: mode=%s exit=%d duration_ms=%d\n", mode, rc, time.Since(started).Milliseconds())
	// diagnostics.txt on EVERY run (collected for exit 0/1; an exit-2 run's artifacts are not, but a local run keeps it)
	if err := diag.WriteFile(e); err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram: write diagnostics.txt:", err)
	}
	return rc
}

func index(ctx context.Context, e wrapper.Env, mode string, started time.Time) int {
	if mode == "query" {
		return query(ctx, e, started)
	}
	if mode == "verify" {
		return verify(e)
	}
	r, err := wrapper.Index(ctx, e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram index:", err)
		return 2
	}
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram index: effect=%s no_input=%t files=%d\n", r.Outcome.Effect, r.NoInput, len(r.Files))
	if r.Outcome.WrapperExit == 2 {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram index:", r.Outcome.Warning)
		return 2
	}
	if err := wrapper.WriteFragment(os.Stdout, e, "ripwire-index", "ripwire-index-readiness", r, started, time.Now()); err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram: write fragment:", err)
		return 2
	}
	return r.Outcome.WrapperExit
}

func query(ctx context.Context, e wrapper.Env, started time.Time) int {
	q, err := wrapper.ParseQuery(os.Getenv("CODEINTEL_QUERY"))
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram query:", err)
		return 2
	}
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram query: row=%s tokens=%q limit=%d depth=%d budget=%d\n", q.Row, q.ArgvTokens, q.Limit, q.Depth, q.Budget)
	r, err := wrapper.RunQuery(ctx, e, wrapper.Exec{}, q)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram query:", err)
		return 2
	}
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram query: ripwire_exit=%d effect=%s snapshot=%s result=%s %dB sha256=%s reason=%q\n",
		r.Run.RipwireExit, r.Run.Effect, r.Run.Snapshot, r.Run.ResultFormat, r.Run.ResultBytes, r.Run.ResultSHA256, r.Run.Reason)
	if r.Outcome.WrapperExit == 2 {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram query:", r.Outcome.Warning)
		return 2
	}
	ir := wrapper.IndexResult{Outcome: r.Outcome}
	if err := wrapper.WriteFragment(os.Stdout, e, "ripwire-query", "ripwire-query", ir, started, time.Now()); err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram: write fragment:", err)
		return 2
	}
	return r.Outcome.WrapperExit
}

func verify(e wrapper.Env) int {
	r, err := wrapper.ParseVerify(os.Getenv("CODEINTEL_VERIFY"))
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram verify:", err)
		return 2
	}
	res, err := wrapper.RunVerify(e, r)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "ripwire-engram verify:", err)
		return 2
	}
	n := map[string]int{}
	for _, x := range res.Results {
		n[x.Status]++
	}
	fmt.Fprintf(wrapper.Stderr, "ripwire-engram verify: citations=%d verified=%d contradicted=%d unverified=%d\n",
		len(res.Results), n[wrapper.StatusVerified], n[wrapper.StatusContradicted], n[wrapper.StatusUnverified])
	return 0
}
