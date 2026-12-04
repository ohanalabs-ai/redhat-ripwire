package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Tool runs ripwire (or git) and returns stdout and the exit code (-1 for a start failure or a signal).
type Tool interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) (stdout []byte, code int, err error)
}

// Exec is the real Tool.
type Exec struct{}

func (Exec) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return out.Bytes(), ee.ExitCode(), nil // ExitCode is -1 for a signal
	}
	return nil, -1, err
}

// Ready is ripwire-ready.json: a readiness manifest, not an index (queries re-index, design §4.3/§4.4). It holds no time,
// host or path, so two runs on the same revision and image are byte-identical (gate C1).
type Ready struct {
	Schema    string         `json:"schema"`
	Revision  string         `json:"revision"`
	Since     *string        `json:"since"`   // the history window's root commit; null in tree mode
	History   bool           `json:"history"` // true when a history snapshot was unbundled
	Files     int            `json:"files"`
	Langs     map[string]int `json:"langs"` // file count by lowercased extension ("" for none), from the tree walk
	Gauges    Gauges         `json:"gauges"`
	MapTokens int            `json:"mapTokens"`
	Unindexed map[string]int `json:"unindexed"`
}

// Gauges are ripwire's own counts from its default map.
type Gauges struct {
	Symbols    int `json:"symbols"`
	Edges      int `json:"edges"`
	Ambiguous  int `json:"ambiguous"`
	Unresolved int `json:"unresolved"`
	External   int `json:"external"`
	Declined   int `json:"declined"`
}

type ripwireMap struct {
	Files      int            `json:"files"`
	Symbols    int            `json:"symbols"`
	Edges      int            `json:"edges"`
	Ambiguous  int            `json:"ambiguous"`
	Unresolved int            `json:"unresolved"`
	External   int            `json:"external"`
	Declined   int            `json:"declined"`
	EstTokens  int            `json:"est_tokens"`
	Unindexed  map[string]int `json:"unindexed"`
}

// IndexResult is one index run.
type IndexResult struct {
	Ready   *Ready
	Outcome Outcome
	Files   []string // every file walked, relative and sorted (the fragment's scanned_files)
	NoInput bool     // the tree holds no file at all (contract §2.1): exit 0, empty graph, no ripwire-ready.json
}

// Index materializes the source (history bundle, else the read-only tree), runs ripwire's default map as JSON on it,
// and writes $ENGRAM_OUT/ripwire-ready.json when ripwire produced a map.
func Index(ctx context.Context, e Env, t Tool) (IndexResult, error) {
	if err := e.PrepareScratch(); err != nil {
		return IndexResult{}, fmt.Errorf("scratch: %w", err)
	}
	root, since, history, err := materialize(ctx, e, t)
	if err != nil {
		return IndexResult{}, err
	}
	files, langs, err := walk(root)
	if err != nil {
		return IndexResult{}, fmt.Errorf("walk %s: %w", root, err)
	}
	if len(files) == 0 { // contract §2.1 "no input": never an empty index reported as a result
		return IndexResult{Outcome: Outcome{0, "unknowns:no-input", ""}, NoInput: true}, nil
	}
	// cwd = scratch: ripwire crawls the tree it is given, never its own output (REFERENCE_GUIDE §8).
	out, code, err := t.Run(ctx, e.Scratch(), e.ToolEnv(), "ripwire", "--json", root)
	if err != nil {
		return IndexResult{}, fmt.Errorf("start ripwire: %w", err)
	}
	res := IndexResult{Outcome: MapExit(code), Files: files}
	if res.Outcome.WrapperExit == 2 {
		return res, nil
	}
	var m ripwireMap
	if err := json.Unmarshal(out, &m); err != nil {
		res.Outcome = Outcome{2, "failed", "ripwire printed no JSON map: " + err.Error()}
		return res, nil
	}
	if m.Unindexed == nil {
		m.Unindexed = map[string]int{}
	}
	res.Ready = &Ready{Schema: "ohanalabs.ripwire-ready.v1", Revision: e.RepoSHA, Since: since, History: history, Files: m.Files,
		Langs: langs, MapTokens: m.EstTokens, Unindexed: m.Unindexed,
		Gauges: Gauges{m.Symbols, m.Edges, m.Ambiguous, m.Unresolved, m.External, m.Declined}}
	b, _ := json.MarshalIndent(res.Ready, "", "  ") // map keys are sorted by encoding/json: deterministic
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return res, err
	}
	return res, os.WriteFile(filepath.Join(e.Out, "ripwire-ready.json"), append(b, '\n'), 0o644)
}

// ToolVersion is the first line of `ripwire --version` (capped), "" when it cannot be read: what actually ran.
func ToolVersion(ctx context.Context, e Env, t Tool) string {
	out, code, err := t.Run(ctx, "/", e.ToolEnv(), "ripwire", "--version")
	if err != nil || code != 0 {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

// materialize returns the directory ripwire indexes. A history snapshot (repo.bundle + engram-history.json staged at
// REPO_ROOT, design §3.2) is unbundled into scratch/repo, never with `git clone` (a clone maps only refs/heads/*).
func materialize(ctx context.Context, e Env, t Tool) (root string, since *string, history bool, err error) {
	bundle := filepath.Join(e.RepoRoot, "repo.bundle")
	if _, statErr := os.Stat(bundle); statErr != nil {
		return e.RepoRoot, nil, false, nil // tree mode: the read-only checkout itself
	}
	var meta struct {
		Revision string `json:"revision"`
		Since    string `json:"since"`
	}
	if b, rerr := os.ReadFile(filepath.Join(e.RepoRoot, "engram-history.json")); rerr == nil {
		_ = json.Unmarshal(b, &meta)
	}
	repo := filepath.Join(e.Scratch(), "repo")
	steps := [][]string{
		{"init", "-q", repo},
		{"-C", repo, "fetch", "-q", "--no-tags", bundle, "refs/engram/rev:refs/engram/rev"},
		{"-C", repo, "checkout", "-q", "--detach", "refs/engram/rev"},
	}
	for _, s := range steps {
		if _, code, rerr := t.Run(ctx, e.Scratch(), e.ToolEnv(), "git", s...); rerr != nil || code != 0 {
			return "", nil, false, fmt.Errorf("unbundle: git %s: exit %d %v", strings.Join(s, " "), code, rerr)
		}
	}
	if meta.Since != "" {
		since = &meta.Since
	}
	return repo, since, true, nil
}

// walk lists every regular file under root (not .git), relative and sorted, and counts them by extension.
func walk(root string) ([]string, map[string]int, error) {
	var files []string
	langs := map[string]int{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		langs[strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))]++
		return nil
	})
	sort.Strings(files)
	return files, langs, err
}
