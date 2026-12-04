package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type call struct {
	dir, name string
	env, args []string
}

// fake records every command and answers ripwire with a canned map and exit code.
type fake struct {
	calls []call
	code  int
	out   string
}

func (f *fake) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, int, error) {
	f.calls = append(f.calls, call{dir, name, env, args})
	if name == "ripwire" {
		return []byte(f.out), f.code, nil
	}
	if name == "git" && len(args) == 3 && args[0] == "init" {
		os.MkdirAll(args[2], 0o755) // what `git init <dir>` leaves behind
		os.WriteFile(filepath.Join(args[2], "f.go"), []byte("package f"), 0o644)
	}
	return nil, 0, nil
}

const canned = `{"files":3,"symbols":12,"edges":5,"shown":12,"est_tokens":321,"ambiguous":1,"unresolved":2,"external":0,"declined":0,"unindexed":{"css":1},"root":"/repo","r":[]}`

func tree(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for p, c := range map[string]string{"worker/Program.cs": "class P{}", "vote/app.py": "x=1", "README": "r", ".git/HEAD": "ref"} {
		os.MkdirAll(filepath.Join(d, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(d, p), []byte(c), 0o644)
	}
	return d
}

func env(t *testing.T, root string) Env {
	e, err := ReadEnv(func(k string) string {
		return map[string]string{"REPO_NODE_ID": "devsecops::repo::github.com/o/r", "REPO_SHA": strings.Repeat("a", 40),
			"REPO_ROOT": root, "ENGRAM_OUT": t.TempDir()}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestIndexTreeMode(t *testing.T) {
	root := tree(t)
	e := env(t, root)
	f := &fake{out: canned}
	r, err := Index(context.Background(), e, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].name != "ripwire" || strings.Join(f.calls[0].args, " ") != "--json "+root {
		t.Fatalf("want exactly `ripwire --json <root>`, got %+v", f.calls)
	}
	if f.calls[0].dir != e.Scratch() {
		t.Errorf("ripwire must run in scratch (never inside the tree it crawls), ran in %s", f.calls[0].dir)
	}
	for _, want := range []string{"HOME=" + filepath.Join(e.Scratch(), "home"), "TMPDIR=" + filepath.Join(e.Scratch(), "tmp"), "XDG_CACHE_HOME=" + filepath.Join(e.Scratch(), "cache")} {
		if !strings.Contains(strings.Join(f.calls[0].env, "\n"), want) {
			t.Errorf("tool env lacks %s: %v", want, f.calls[0].env)
		}
	}
	if len(f.calls[0].env) != 5 {
		t.Errorf("only PATH, HOME, TMPDIR, XDG_CACHE_HOME, LC_ALL are passed, got %v", f.calls[0].env)
	}
	if strings.Join(r.Files, ",") != "README,vote/app.py,worker/Program.cs" {
		t.Errorf("walk: sorted relative files without .git, got %v", r.Files)
	}
	b, err := os.ReadFile(filepath.Join(e.Out, "ripwire-ready.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got Ready
	json.Unmarshal(b, &got)
	if got.History || got.Since != nil || got.Revision != e.RepoSHA || got.Gauges.Symbols != 12 || got.MapTokens != 321 || got.Langs["py"] != 1 || got.Langs[""] != 1 {
		t.Errorf("ready manifest: %s", b)
	}
	if bytes.Contains(b, []byte(root)) || bytes.Contains(b, []byte("20")) && bytes.Contains(b, []byte("T")) && bytes.Contains(b, []byte("Z\"")) {
		t.Errorf("ripwire-ready.json must hold no path or time (byte-identical across runs): %s", b)
	}
	// a second run writes the same bytes (C1 determinism of the readiness manifest)
	e2 := e
	e2.Out = t.TempDir()
	if _, err := Index(context.Background(), e2, &fake{out: canned}); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(filepath.Join(e2.Out, "ripwire-ready.json"))
	if !bytes.Equal(b, b2) {
		t.Errorf("two runs differ:\n%s\n%s", b, b2)
	}
}

func TestIndexHistoryModeUnbundlesWithoutClone(t *testing.T) {
	root := tree(t)
	os.WriteFile(filepath.Join(root, "repo.bundle"), []byte("bundle"), 0o644)
	os.WriteFile(filepath.Join(root, "engram-history.json"), []byte(`{"revision":"aaa","since":"bbb"}`), 0o644)
	e := env(t, root)
	f := &fake{out: canned}
	r, err := Index(context.Background(), e, f)
	if err != nil {
		t.Fatal(err)
	}
	var git []string
	for _, c := range f.calls {
		if c.name == "git" {
			git = append(git, strings.Join(c.args, " "))
		}
	}
	repo := filepath.Join(e.Scratch(), "repo")
	want := []string{"init -q " + repo, "-C " + repo + " fetch -q --no-tags " + filepath.Join(root, "repo.bundle") + " refs/engram/rev:refs/engram/rev",
		"-C " + repo + " checkout -q --detach refs/engram/rev"}
	if strings.Join(git, "|") != strings.Join(want, "|") {
		t.Errorf("unbundle steps:\n got %q\nwant %q", git, want)
	}
	for _, g := range git {
		if strings.Contains(g, "clone") {
			t.Errorf("never `git clone` a bundle (clone maps only refs/heads/*): %s", g)
		}
	}
	last := f.calls[len(f.calls)-1]
	if last.name != "ripwire" || last.args[1] != repo {
		t.Errorf("ripwire must index the unbundled repo, got %+v", last)
	}
	if !r.Ready.History || r.Ready.Since == nil || *r.Ready.Since != "bbb" {
		t.Errorf("history mode: %+v", r.Ready)
	}
}

func TestIndexExitCodes(t *testing.T) {
	for code, want := range map[int]int{0: 0, 1: 1, 3: 1, 5: 1, 9: 2} {
		e := env(t, tree(t))
		r, err := Index(context.Background(), e, &fake{out: canned, code: code})
		if err != nil {
			t.Fatal(err)
		}
		if r.Outcome.WrapperExit != want {
			t.Errorf("ripwire exit %d -> wrapper %d, want %d", code, r.Outcome.WrapperExit, want)
		}
		_, statErr := os.Stat(filepath.Join(e.Out, "ripwire-ready.json"))
		if (want == 2) != (statErr != nil) {
			t.Errorf("ripwire exit %d: ripwire-ready.json written iff not failed (stat err %v)", code, statErr)
		}
	}
	e := env(t, tree(t))
	if r, _ := Index(context.Background(), e, &fake{out: "not json"}); r.Outcome.WrapperExit != 2 {
		t.Errorf("MUST FAIL: exit 0 without a JSON map is a failure, got %+v", r.Outcome)
	}
}

func TestIndexNoInput(t *testing.T) {
	e := env(t, t.TempDir()) // an empty checkout (e.g. a mount that did not arrive)
	f := &fake{out: canned}
	r, err := Index(context.Background(), e, f)
	if err != nil {
		t.Fatal(err)
	}
	if !r.NoInput || r.Outcome.WrapperExit != 0 || len(f.calls) != 0 {
		t.Errorf("MUST FAIL: an empty tree is no-input (exit 0, ripwire not run), got %+v calls %d", r, len(f.calls))
	}
	if _, err := os.Stat(filepath.Join(e.Out, "ripwire-ready.json")); err == nil {
		t.Errorf("MUST FAIL: no ripwire-ready.json for no input (an empty index is not a readiness)")
	}
	var buf bytes.Buffer
	WriteFragment(&buf, e, "ripwire-index", "c", r, time.Now(), time.Now())
	var m map[string]any
	json.Unmarshal(buf.Bytes(), &m)
	md := m["metadata"].(map[string]any)
	if md["no_input"] != true || md["files_scanned"].(float64) != 0 || md["partial"] != nil || len(m["scanned_files"].([]any)) != 0 {
		t.Errorf("no-input fragment (contract §2.1: no_input true, files_scanned 0, no partial, empty scanned_files): %s", buf.Bytes())
	}
}

func TestReadEnv(t *testing.T) {
	if _, err := ReadEnv(func(string) string { return "" }); err != ErrNoRepoNodeID {
		t.Errorf("MUST FAIL: no REPO_NODE_ID is fatal, got %v", err)
	}
	e, _ := ReadEnv(func(k string) string { return map[string]string{"REPO_NODE_ID": "x", "ENGRAM_OUT": "relative/out"}[k] })
	if e.Out != "/out" || e.RepoRoot != "/repo" {
		t.Errorf("defaults: a relative ENGRAM_OUT is ignored (-> /out), REPO_ROOT -> /repo; got %+v", e)
	}
}

func TestFragmentShape(t *testing.T) {
	e := env(t, tree(t))
	var buf bytes.Buffer
	r := IndexResult{Outcome: MapExit(3), Files: []string{"a", "b"}}
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	if err := WriteFragment(&buf, e, "ripwire-index", "ripwire-index-readiness", r, t0, t0.Add(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"repo", "sha", "scanned_files", "nodes", "edges", "metadata"} {
		if _, ok := m[k]; !ok {
			t.Errorf("fragment lacks required %q", k)
		}
	}
	md := m["metadata"].(map[string]any)
	for _, k := range []string{"analyzer", "version", "image", "phase", "sub_phase", "check", "analyzed_at", "duration_ms", "files_scanned"} {
		if _, ok := md[k]; !ok {
			t.Errorf("metadata lacks required %q", k)
		}
	}
	if md["partial"] != true || md["files_scanned"].(float64) != 2 || md["duration_ms"].(float64) != 1500 || md["phase"] != "source" || md["sub_phase"] != "code" {
		t.Errorf("metadata: %v", md)
	}
}
