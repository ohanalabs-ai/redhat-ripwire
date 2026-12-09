package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func q(t *testing.T, row string, toks ...string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"row": row, "argvTokens": toks, "limit": 10, "depth": 1, "budget": 16000})
	return string(b)
}

// T-M6 and the schema: every shape that must be refused, and the ones that must pass.
func TestParseQuery(t *testing.T) {
	ok := []string{
		q(t, "T1", "--callers=UpdateVote", "--json"),
		q(t, "E2", "--expand=UpdateVote"),
		q(t, "X2", "--affected=worker/Program.cs"), // vionix-engram PR 299: the tests that reach a file (live 2026-12-09: was refused)
		q(t, "I2", "--impact=worker/Program.cs", "--json"),
		q(t, "S1", "--for=which components assume two candidates", "--json", "--token-budget=16000"),
		q(t, "H3", "--hotspots", "--since=2a1b3c"),
	}
	for _, s := range ok {
		if _, err := ParseQuery(s); err != nil {
			t.Errorf("valid request refused: %s: %v", s, err)
		}
	}
	bad := map[string]string{
		"empty":           "",
		"not json":        "nope",
		"unknown field":   `{"row":"T1","argvTokens":[],"limit":1,"depth":1,"budget":1,"x":1}`,
		"missing budget":  `{"row":"T1","argvTokens":[],"limit":1,"depth":1}`,
		"bad row":         q(t, "Z9", "--json"),
		"--mcp (T-M6a)":   q(t, "T1", "--mcp"),
		"-x (T-M6b)":      q(t, "T1", "-x"),
		"value as argv":   q(t, "T1", "--callers", "UpdateVote"),
		"control char":    q(t, "T1", "--callers=Update\x01Vote"),
		"newline":         q(t, "T1", "--for=a\nb"),
		"token > 560":     q(t, "T1", "--for="+strings.Repeat("a", 560)),
		"25 tokens":       q(t, "T1", strings.Split(strings.Repeat("--json ", 25), " ")[:25]...),
		"limit 0":         `{"row":"T1","argvTokens":[],"limit":0,"depth":1,"budget":1}`,
		"depth 5":         `{"row":"T1","argvTokens":[],"limit":1,"depth":5,"budget":1}`,
		"budget 32001":    `{"row":"T1","argvTokens":[],"limit":1,"depth":1,"budget":32001}`,
		"over 4 KiB":      q(t, "S1", "--for="+strings.Repeat("a", 500), "--in="+strings.Repeat("b", 500), "--for="+strings.Repeat("c", 500), "--for="+strings.Repeat("d", 500), "--for="+strings.Repeat("e", 500), "--for="+strings.Repeat("f", 500), "--for="+strings.Repeat("g", 500), "--for="+strings.Repeat("h", 500), "--for="+strings.Repeat("i", 500)),
		"trailing object": q(t, "T1", "--json") + `{}`,
	}
	for name, s := range bad {
		if _, err := ParseQuery(s); !errors.Is(err, ErrBadQuery) {
			t.Errorf("MUST FAIL: %s accepted (err %v)", name, err)
		}
	}
}

// capFake answers ripwire with canned stdout/stderr/exit and records the argv (as argv elements, never a shell line).
type capFake struct {
	args     [][]string
	out, err string
	code     int
}

func (c *capFake) Run(_ context.Context, _ string, _ []string, name string, args ...string) ([]byte, int, error) {
	c.args = append(c.args, append([]string{name}, args...))
	return []byte(c.out), c.code, nil
}

func (c *capFake) Capture(_ context.Context, _ string, _ []string, name string, args ...string) ([]byte, []byte, int, error) {
	c.args = append(c.args, append([]string{name}, args...))
	return []byte(c.out), []byte(c.err), c.code, nil
}

const callers = `{"of":"UpdateVote","defs":1,"count":1,"def_table":[{"ix":1,"t":"method","p":"worker/Program.cs:133"}],"callers":[{"t":"method","n":"Main","p":"worker/Program.cs:15","sites_at":["53"]}]}`

func TestRunQueryArgvAndOutputs(t *testing.T) {
	root := tree(t)
	e := env(t, root)
	qq, err := ParseQuery(q(t, "T1", "--callers=UpdateVote", "--json"))
	if err != nil {
		t.Fatal(err)
	}
	f := &capFake{out: callers}
	r, err := RunQuery(context.Background(), e, f, qq)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ripwire", root, "--callers=UpdateVote", "--json"}
	if len(f.args) != 1 || strings.Join(f.args[0], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv: got %q, want %q (root first, one element per token)", f.args, want)
	}
	res, _ := os.ReadFile(filepath.Join(e.Out, "query-result"))
	if string(res) != callers {
		t.Errorf("query-result must be ripwire's stdout byte for byte, got %q", res)
	}
	if r.Run.ResultFormat != "json" || r.Run.Snapshot != "tree" || r.Run.RipwireExit != 0 || r.Outcome.WrapperExit != 0 || r.Run.ResultBytes != len(callers) {
		t.Errorf("run record: %+v", r.Run)
	}
	b1, _ := os.ReadFile(filepath.Join(e.Out, "query-run.json"))
	if regexp.MustCompile(`20\d\d-\d\d-\d\dT|"/`).Match(b1) {
		t.Errorf("query-run.json must hold no time and no absolute path: %s", b1)
	}
	e2 := e
	e2.Out = t.TempDir()
	RunQuery(context.Background(), e2, &capFake{out: callers}, qq)
	b2, _ := os.ReadFile(filepath.Join(e2.Out, "query-run.json"))
	if !bytes.Equal(b1, b2) {
		t.Errorf("query-run.json differs across two identical runs:\n%s\n%s", b1, b2)
	}
}

func TestRunQueryValueWithSpacesIsOneArgvElement(t *testing.T) {
	e := env(t, tree(t))
	qq, _ := ParseQuery(q(t, "S1", "--for=which components assume two candidates", "--json"))
	f := &capFake{out: "{}"}
	RunQuery(context.Background(), e, f, qq)
	if got := f.args[0]; len(got) != 4 || got[2] != "--for=which components assume two candidates" {
		t.Errorf("a value with spaces must stay ONE argv element (the 2026-12-04 zsh trap), got %q", got)
	}
}

func TestRunQueryRefusalKeepsTheReason(t *testing.T) {
	e := env(t, tree(t))
	qq, _ := ParseQuery(q(t, "I1", "--uses=UpdateVote", "--json"))
	f := &capFake{code: 1, err: "some noise\nripwire: --json is not yet supported for --uses — supported: the default map, --for\n"}
	r, err := RunQuery(context.Background(), e, f, qq)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome.WrapperExit != 1 || r.Run.Effect != "refused" || !strings.HasPrefix(r.Run.Reason, "ripwire: --json is not yet supported for --uses") {
		t.Errorf("a refusal is exit 1 (its record survives), effect refused, and keeps ripwire's reason: %+v", r)
	}
	if !strings.Contains(r.Outcome.Warning, "--uses") {
		t.Errorf("the reason reaches the warning (stderr line): %q", r.Outcome.Warning)
	}
	if _, err := os.Stat(filepath.Join(e.Out, "query-result")); err != nil {
		t.Errorf("a refused query keeps query-result (ripwire's found=0 answer names what to retry): %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(e.Out, "query-run.json"))
	if !bytes.Contains(b, []byte(`"reason": "ripwire: --json is not yet supported`)) {
		t.Errorf("query-run.json keeps the reason: %s", b)
	}
}

func TestRunQueryExitMapping(t *testing.T) {
	for code, want := range map[int]int{0: 0, 1: 1, 2: 0, 3: 1, 4: 0, 5: 1, 9: 2} {
		e := env(t, tree(t))
		qq, _ := ParseQuery(q(t, "T1", "--callers=UpdateVote", "--json"))
		r, err := RunQuery(context.Background(), e, &capFake{out: "{}", code: code}, qq)
		if err != nil {
			t.Fatal(err)
		}
		if r.Outcome.WrapperExit != want {
			t.Errorf("ripwire exit %d -> wrapper %d, want %d", code, r.Outcome.WrapperExit, want)
		}
	}
}

// Contract §1.2: a mode manifest has the SAME entrypoint as the default manifest, its own name, mode + args, and here the
// same version (one wrapper build).
func TestQueryModeManifest(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	field := func(s, k string) string {
		m := regexp.MustCompile(`(?m)^` + k + `:\s*(.+?)\s*$`).FindStringSubmatch(s)
		if m == nil {
			return ""
		}
		return m[1]
	}
	def, qm := read("../engram-analyzer.yaml"), read("../engram-analyzer.query.yaml")
	if field(def, "entrypoint") != field(qm, "entrypoint") || field(def, "entrypoint") != `["/opt/engram/bin/ripwire-engram"]` {
		t.Errorf("entrypoints differ (that would be a second image): %q vs %q", field(def, "entrypoint"), field(qm, "entrypoint"))
	}
	if field(qm, "name") != "ripwire-query" || field(qm, "mode") != "query" || field(qm, "args") != `["query"]` || field(qm, "check") != "ripwire-query" {
		t.Errorf("mode manifest: name %q mode %q args %q check %q", field(qm, "name"), field(qm, "mode"), field(qm, "args"), field(qm, "check"))
	}
	if field(qm, "version") != DefaultVersion || field(def, "version") != DefaultVersion {
		t.Errorf("versions: default %q, query %q, wrapper %q", field(def, "version"), field(qm, "version"), DefaultVersion)
	}
}

func TestDiagKeepsTheTail(t *testing.T) {
	d := NewDiag()
	d.Write([]byte(strings.Repeat("a", DiagMax)))
	d.Write([]byte("ripwire: the reason\n"))
	b := d.Bytes()
	if len(b) != DiagMax || !strings.HasSuffix(string(b), "ripwire: the reason\n") {
		t.Errorf("the tail keeps the LAST %d bytes: len %d, suffix %q", DiagMax, len(b), b[len(b)-20:])
	}
	e := env(t, tree(t))
	if err := d.WriteFile(e); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(e.Out, "diagnostics.txt"))
	if !bytes.Equal(got, b) {
		t.Errorf("diagnostics.txt = the tail")
	}
}

func TestManifestsDeclareDiagnostics(t *testing.T) {
	for _, p := range []string{"../engram-analyzer.yaml", "../engram-analyzer.query.yaml"} {
		b, _ := os.ReadFile(p)
		if !bytes.Contains(b, []byte("path: diagnostics.txt")) {
			t.Errorf("%s must declare diagnostics.txt in produces (the runner collects only declared paths)", p)
		}
	}
}
