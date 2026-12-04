// ripwire-engram is the manifest entrypoint of the ripwire image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	ripwire-engram index   materialize the source, run ripwire's map, write $ENGRAM_OUT/ripwire-ready.json, print the fragment
//	ripwire-engram query   (P7) one code_* row from CODEINTEL_QUERY; refused here until then
//
// Exit codes follow the contract: 0 full, 1 partial (stdout valid), 2 failed (stdout discarded).
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ohanalabs-ai/redhat-ripwire/ohanalabs/engram/wrapper"
)

var version = "" // -ldflags "-X main.version=<tag>"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if version != "" {
		wrapper.DefaultVersion = version
	}
	if len(args) != 1 || (args[0] != "index" && args[0] != "query") {
		fmt.Fprintln(os.Stderr, "usage: ripwire-engram index|query")
		return 2
	}
	e, err := wrapper.ReadEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram:", err)
		return 2
	}
	if args[0] == "query" {
		fmt.Fprintln(os.Stderr, "ripwire-engram: query mode ships with vionix-engram R1 P7 (CODEINTEL_QUERY); not in this build")
		return 2
	}
	started := time.Now()
	r, err := wrapper.Index(context.Background(), e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ripwire-engram index:", err)
		return 2
	}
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
