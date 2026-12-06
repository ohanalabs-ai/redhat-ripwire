package wrapper

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The verify mode (vionix-engram reib20 design §4.6, §14.2 F4; R1 P7b-5): the facade's citations re-read in the checkout, inside the
// sandbox, so tenant bytes never leave for it. Each citation is `verified` (the symbol occurs in the cited lines), `contradicted`
// (it does not, or the lines/file are not there) or `unverified` (nothing to check). The request is CODEINTEL_VERIFY. Neither the
// result nor stderr ever carries file contents: only ids, statuses and the fixed reasons below.

// Limits of CODEINTEL_VERIFY and of one file.
const (
	MaxVerifyBytes     = 32 << 10
	MaxVerifyCitations = 64
	MaxVerifyFileBytes = 4 << 20
)

// Schemas of the request and of verify-result.json.
const (
	VerifySchema       = "ohanalabs.codeintel-verify.v1"
	VerifyResultSchema = "ohanalabs.codeintel-verify-result.v1"
)

// Statuses and reasons (the reasons are a closed set).
const (
	StatusVerified     = "verified"
	StatusContradicted = "contradicted"
	StatusUnverified   = "unverified"

	reasonOutside  = "path outside the tree"
	reasonNoFile   = "file not found"
	reasonNoEnd    = "no end line"
	reasonNoLit    = "no literal to check"
	reasonRange    = "line range not in file"
	reasonNoSymbol = "symbol not in lines"
	reasonTooBig   = "file too large"
)

// ErrBadVerify is every refusal of the request itself (wrapper exit 2).
var ErrBadVerify = errors.New("bad CODEINTEL_VERIFY")

// Citation is one cited range. EndLine nil = the claim has no end line.
type Citation struct {
	ID        int    `json:"id"`
	Path      string `json:"path"`
	StartLine int    `json:"startLine"`
	EndLine   *int   `json:"endLine"`
	Symbol    string `json:"symbol"`
}

// VerifyRequest is CODEINTEL_VERIFY, v1.
type VerifyRequest struct {
	Schema    string     `json:"schema"`
	Citations []Citation `json:"citations"`
}

// VerifyEntry is one result row.
type VerifyEntry struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// VerifyResult is verify-result.json.
type VerifyResult struct {
	Schema   string        `json:"schema"`
	Revision string        `json:"revision"`
	Results  []VerifyEntry `json:"results"`
}

// ParseVerify validates raw: size, strict decode (no unknown field, nothing after the object), the schema, every required member,
// at most 64 citations, unique ids >= 0, startLine >= 1.
func ParseVerify(raw string) (VerifyRequest, error) {
	bad := func(f string, a ...any) (VerifyRequest, error) {
		return VerifyRequest{}, fmt.Errorf("%w: %s", ErrBadVerify, fmt.Sprintf(f, a...))
	}
	if raw == "" {
		return bad("CODEINTEL_VERIFY is empty")
	}
	if len(raw) > MaxVerifyBytes {
		return bad("%d bytes > %d", len(raw), MaxVerifyBytes)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return bad("not a JSON object: %v", err)
	}
	for _, k := range []string{"schema", "citations"} {
		if _, ok := top[k]; !ok {
			return bad("missing %q", k)
		}
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(top["citations"], &items); err != nil {
		return bad("citations: %v", err)
	}
	for i, it := range items {
		for _, k := range []string{"id", "path", "startLine", "endLine", "symbol"} {
			if _, ok := it[k]; !ok {
				return bad("citations[%d]: missing %q", i, k)
			}
		}
	}
	var r VerifyRequest
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return bad("%v", err)
	}
	if r.Schema != VerifySchema {
		return bad("schema %q", r.Schema)
	}
	if len(r.Citations) > MaxVerifyCitations {
		return bad("%d citations > %d", len(r.Citations), MaxVerifyCitations)
	}
	seen := map[int]bool{}
	for i, c := range r.Citations {
		if c.ID < 0 || seen[c.ID] {
			return bad("citations[%d]: id %d is negative or repeated", i, c.ID)
		}
		seen[c.ID] = true
		if c.StartLine < 1 {
			return bad("citations[%d]: startLine %d < 1", i, c.StartLine)
		}
	}
	return r, nil
}

// RunVerify checks every citation against the tree at e.RepoRoot and writes $ENGRAM_OUT/verify-result.json. It is deterministic:
// results are in request order and carry nothing from the host.
func RunVerify(e Env, r VerifyRequest) (VerifyResult, error) {
	root, err := filepath.EvalSymlinks(e.RepoRoot)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("REPO_ROOT: %w", err)
	}
	res := VerifyResult{Schema: VerifyResultSchema, Revision: e.RepoSHA, Results: make([]VerifyEntry, 0, len(r.Citations))}
	for _, c := range r.Citations {
		st, why := verifyOne(root, c)
		res.Results = append(res.Results, VerifyEntry{ID: c.ID, Status: st, Reason: why})
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return VerifyResult{}, err
	}
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return VerifyResult{}, err
	}
	if err := os.WriteFile(filepath.Join(e.Out, "verify-result.json"), append(b, '\n'), 0o644); err != nil {
		return VerifyResult{}, err
	}
	return res, nil
}

func verifyOne(root string, c Citation) (string, string) {
	p := c.Path
	if p == "" || filepath.IsAbs(p) || strings.ContainsRune(p, 0) || filepath.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return StatusUnverified, reasonOutside
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, p))
	if err != nil {
		return StatusContradicted, reasonNoFile
	}
	if full != root && !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return StatusUnverified, reasonOutside
	}
	fi, err := os.Stat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return StatusContradicted, reasonNoFile
	}
	if fi.Size() > MaxVerifyFileBytes {
		return StatusUnverified, reasonTooBig
	}
	if c.EndLine == nil {
		return StatusUnverified, reasonNoEnd
	}
	if c.Symbol == "" {
		return StatusUnverified, reasonNoLit
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return StatusContradicted, reasonNoFile
	}
	lines := bytes.Split(data, []byte("\n"))
	if n := len(lines); n > 0 && len(lines[n-1]) == 0 { // a final newline ends the last line, it does not start another
		lines = lines[:n-1]
	}
	end := *c.EndLine
	if c.StartLine > len(lines) || end < c.StartLine || end > len(lines) {
		return StatusContradicted, reasonRange
	}
	sym := []byte(c.Symbol)
	for _, l := range lines[c.StartLine-1 : end] {
		if bytes.Contains(bytes.TrimSuffix(l, []byte("\r")), sym) {
			return StatusVerified, ""
		}
	}
	return StatusContradicted, reasonNoSymbol
}
