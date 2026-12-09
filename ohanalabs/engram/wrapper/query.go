package wrapper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The query mode (vionix-engram reib20 design §4.4, §4.7; R1 P7a): one code_* row as ONE cold ripwire call. The request is
// CODEINTEL_QUERY (api/codeintel/query-request.v1.json, validated here exactly as the schema does, then once more by
// ripwire itself). The wrapper never interprets the answer: the facade merges and verifies (P7b). It keeps what a
// debugger needs: the raw stdout byte for byte, and a deterministic run record with ripwire's own refusal reason.

// MaxQueryBytes is the CODEINTEL_QUERY cap (design §4.4: "at most 4 KiB").
const MaxQueryBytes = 4096

// MaxResultBytes caps ripwire's stdout kept as query-result (the runner's MaxArtifactBytes default, 16 MiB).
const MaxResultBytes = 16 << 20

var (
	rowRe   = regexp.MustCompile(`^(S[12]|T[1-4]|I[1-3]|K[1-3]|H[1-3]|X[12]|E[12]|P)$`)
	tokenRe = regexp.MustCompile(`^--(for|in|json|token-budget|callers|callees|path|impact|uses|lego|cochange|since|hotspots|owners|pack-task|affected|expand|defs|plan-lanes)(=[^\x00-\x1f\x7f]*)?$`)
)

// Query is CODEINTEL_QUERY, v1.
type Query struct {
	Row        string   `json:"row"`
	ArgvTokens []string `json:"argvTokens"`
	Limit      int      `json:"limit"`
	Depth      int      `json:"depth"`
	Budget     int      `json:"budget"`
}

// ErrBadQuery is every refusal of the request itself (the facade's `refused: bad-argument`).
var ErrBadQuery = errors.New("bad CODEINTEL_QUERY")

// ParseQuery validates raw against query-request.v1.json: size, no unknown field, every required field, row, at most 24
// tokens of at most 560 bytes each from the allow-list (`--verb` or `--verb=value`, no control character), and ranges.
func ParseQuery(raw string) (Query, error) {
	var q Query
	bad := func(f string, a ...any) (Query, error) {
		return Query{}, fmt.Errorf("%w: %s", ErrBadQuery, fmt.Sprintf(f, a...))
	}
	if raw == "" {
		return bad("CODEINTEL_QUERY is empty")
	}
	if len(raw) > MaxQueryBytes {
		return bad("%d bytes > %d", len(raw), MaxQueryBytes)
	}
	var present map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &present); err != nil {
		return bad("not a JSON object: %v", err)
	}
	for _, k := range []string{"row", "argvTokens", "limit", "depth", "budget"} {
		if _, ok := present[k]; !ok {
			return bad("missing %q", k)
		}
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return bad("%v", err)
	}
	if !rowRe.MatchString(q.Row) {
		return bad("row %q", q.Row)
	}
	if len(q.ArgvTokens) > 24 {
		return bad("%d argvTokens > 24", len(q.ArgvTokens))
	}
	for i, tok := range q.ArgvTokens {
		if len(tok) > 560 {
			return bad("argvTokens[%d]: %d bytes > 560", i, len(tok))
		}
		if !tokenRe.MatchString(tok) {
			return bad("argvTokens[%d] %q is not an allow-listed --verb[=value]", i, tok)
		}
	}
	if q.Limit < 1 || q.Limit > 100 || q.Depth < 1 || q.Depth > 4 || q.Budget < 1 || q.Budget > 32000 {
		return bad("limit %d (1-100), depth %d (1-4), budget %d (1-32000)", q.Limit, q.Depth, q.Budget)
	}
	return q, nil
}

// Capturer is a Tool that also returns the tail of stderr (Exec does; test fakes may). Query mode uses it to keep
// ripwire's refusal reason, which the Substrate runner itself never logs.
type Capturer interface {
	Capture(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderrTail []byte, code int, err error)
}

// Capture runs like Run and also keeps the last 4 KiB of stderr (still streamed to Stderr, so diagnostics.txt has it too).
func (Exec) Capture(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	tail := &tailBuf{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = &out, io.MultiWriter(Stderr, tail)
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), tail.b, 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return out.Bytes(), tail.b, ee.ExitCode(), nil
	}
	return nil, tail.b, -1, err
}

type tailBuf struct {
	b   []byte
	max int
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

// Run is query-run.json: what ran and what came back, deterministic (no time, host or absolute path), so two identical
// queries produce identical bytes (gate C1) and a failed run explains itself.
type Run struct {
	Schema       string   `json:"schema"`
	Row          string   `json:"row"`
	ArgvTokens   []string `json:"argvTokens"`
	Limit        int      `json:"limit"`
	Depth        int      `json:"depth"`
	Budget       int      `json:"budget"`
	Snapshot     string   `json:"snapshot"` // "history" (a bundle was unbundled) or "tree"
	Revision     string   `json:"revision"`
	RipwireExit  int      `json:"ripwireExit"`
	WrapperExit  int      `json:"wrapperExit"`
	Effect       string   `json:"effect"`
	Reason       string   `json:"reason,omitempty"` // ripwire's stderr reason line on a non-zero exit
	ResultFormat string   `json:"resultFormat"`     // "json" when --json was asked, else "xml"
	ResultBytes  int      `json:"resultBytes"`
	ResultSHA256 string   `json:"resultSha256"`
}

// QueryResult is one query run.
type QueryResult struct {
	Run     Run
	Outcome Outcome
}

// RunQuery materializes the source like Index, runs `ripwire <root> <token>...` (argv elements, never a shell: a value
// with spaces stays ONE element), and writes $ENGRAM_OUT/query-result (stdout, byte for byte) and query-run.json.
func RunQuery(ctx context.Context, e Env, t Tool, q Query) (QueryResult, error) {
	if err := e.PrepareScratch(); err != nil {
		return QueryResult{}, fmt.Errorf("scratch: %w", err)
	}
	root, _, history, err := materialize(ctx, e, t)
	if err != nil {
		return QueryResult{}, err
	}
	argv := append([]string{root}, q.ArgvTokens...)
	var stdout, stderr []byte
	var code int
	if c, ok := t.(Capturer); ok {
		stdout, stderr, code, err = c.Capture(ctx, e.Scratch(), e.ToolEnv(), "ripwire", argv...)
	} else {
		stdout, code, err = t.Run(ctx, e.Scratch(), e.ToolEnv(), "ripwire", argv...)
	}
	if err != nil {
		return QueryResult{}, fmt.Errorf("start ripwire: %w", err)
	}
	out := MapExit(code)
	run := Run{Schema: "ohanalabs.ripwire-query-run.v1", Row: q.Row, ArgvTokens: q.ArgvTokens, Limit: q.Limit, Depth: q.Depth,
		Budget: q.Budget, Snapshot: map[bool]string{true: "history", false: "tree"}[history], Revision: e.RepoSHA,
		RipwireExit: code, Effect: out.Effect, ResultFormat: "xml", ResultBytes: len(stdout)}
	for _, tok := range q.ArgvTokens {
		if tok == "--json" {
			run.ResultFormat = "json"
		}
	}
	if code != 0 {
		run.Reason = reasonLine(stderr)
		if run.Reason != "" {
			out.Warning += ": " + run.Reason
		}
	}
	if len(stdout) > MaxResultBytes {
		out = Outcome{2, "failed", fmt.Sprintf("ripwire output %d bytes > %d", len(stdout), MaxResultBytes)}
		run.Effect = out.Effect
	}
	sum := sha256.Sum256(stdout)
	run.ResultSHA256, run.WrapperExit = hex.EncodeToString(sum[:]), out.WrapperExit
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return QueryResult{}, err
	}
	b, _ := json.MarshalIndent(run, "", "  ")
	if err := os.WriteFile(filepath.Join(e.Out, "query-run.json"), append(b, '\n'), 0o644); err != nil {
		return QueryResult{}, err
	}
	if out.WrapperExit != 2 {
		if err := os.WriteFile(filepath.Join(e.Out, "query-result"), stdout, 0o644); err != nil {
			return QueryResult{}, err
		}
	}
	return QueryResult{Run: run, Outcome: out}, nil
}

// reasonLine is ripwire's last "ripwire: ..." stderr line (its refusal reason), capped; else the last non-empty line.
func reasonLine(stderr []byte) string {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	pick := ""
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "ripwire:") {
			pick = l
		}
	}
	if pick == "" && len(lines) > 0 {
		pick = strings.TrimSpace(lines[len(lines)-1])
	}
	if len(pick) > 300 {
		pick = pick[:300]
	}
	return pick
}
