// Package wrapper is the OhanaLabs-only bridge between Rekorda's Substrate runner (analyzer contract engram-analyzer/v1)
// and the ripwire CLI. Rekorda starts the manifest entrypoint (this wrapper), never the image's ENTRYPOINT, with cwd "/",
// a fresh env (no HOME/TMPDIR/XDG_CACHE_HOME) and a read-only checkout, and collects only declared paths under ENGRAM_OUT.
// Design: vionix-engram docs/design/reib20-code-intelligence-and-ripwire.md §3.2 (M11), §4.3.
package wrapper

import "fmt"

// Outcome is what one ripwire exit code means for the contract-v1 run.
type Outcome struct {
	WrapperExit int    // 0 full, 1 partial (stdout still valid), 2 failed (stdout discarded)
	Effect      string // what the answer gets: "claims", "unknowns:<why>", "failed"
	Warning     string // a metadata.warnings entry, "" for none
}

// MapExit is the design's §3.2 table, the only place a ripwire exit code is interpreted.
//
//	0 ok                    -> 0, claims
//	1 refused (flag/verb)   -> 1, refused: kept as a partial run so its record survives (owner 2026-12-04; the design's
//	                          §3.2 said 2, and an exit-2 run's artifacts are never collected, so the reason was lost)
//	2 gate fired            -> 0, the gate as an unknowns row
//	3 over budget           -> 1, partial: truncated output kept
//	4 test obligation open  -> 0, the obligation as an unknowns row
//	5 memory guard stopped  -> 1, partial: memory_stop
//	anything else / signal  -> 2, failed
func MapExit(code int) Outcome {
	switch code {
	case 0:
		return Outcome{0, "claims", ""}
	case 1:
		return Outcome{1, "refused", "ripwire refused the request (exit 1)"}
	case 2:
		return Outcome{0, "unknowns:gate", "ripwire gate fired (exit 2)"}
	case 3:
		return Outcome{1, "unknowns:truncated", "ripwire output over budget, truncated (exit 3)"}
	case 4:
		return Outcome{0, "unknowns:test-obligation", "ripwire test obligation open (exit 4)"}
	case 5:
		return Outcome{1, "unknowns:memory_stop", "ripwire memory guard stopped the ingest (exit 5)"}
	default:
		return Outcome{2, "failed", fmt.Sprintf("ripwire failed (exit %d)", code)}
	}
}
