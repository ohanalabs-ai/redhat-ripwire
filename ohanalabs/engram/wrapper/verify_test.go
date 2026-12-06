package wrapper

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func vtree(t *testing.T) (Env, string) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(root, "worker"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := func(rel, body string) {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("worker/Program.cs", "using System;\nclass Program {\n  void UpdateVote() {\n    INSERT INTO votes\n  }\n}\n")
	w("crlf.txt", "alpha\r\nbeta needle\r\ngamma\r\n")
	w("nonl.txt", "one\ntwo") // no final newline
	w("big.txt", strings.Repeat("x", MaxVerifyFileBytes+1))
	secret := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("worker/Program.cs", filepath.Join(root, "inside.cs")); err != nil {
		t.Fatal(err)
	}
	return Env{RepoNodeID: "devsecops::repo::github.com/o/r", RepoSHA: strings.Repeat("a", 40), RepoRoot: root, Out: filepath.Join(base, "out")}, base
}

func ip(n int) *int { return &n }

func TestVerifyRules(t *testing.T) {
	e, _ := vtree(t)
	for _, tc := range []struct {
		name   string
		c      Citation
		status string
		reason string
	}{
		{"hit", Citation{Path: "worker/Program.cs", StartLine: 3, EndLine: ip(5), Symbol: "UpdateVote"}, StatusVerified, ""},
		{"single line hit", Citation{Path: "worker/Program.cs", StartLine: 4, EndLine: ip(4), Symbol: "INSERT INTO votes"}, StatusVerified, ""},
		{"case sensitive", Citation{Path: "worker/Program.cs", StartLine: 3, EndLine: ip(3), Symbol: "updatevote"}, StatusContradicted, reasonNoSymbol},
		{"moved line", Citation{Path: "worker/Program.cs", StartLine: 1, EndLine: ip(2), Symbol: "UpdateVote"}, StatusContradicted, reasonNoSymbol},
		{"no end line", Citation{Path: "worker/Program.cs", StartLine: 3, Symbol: "UpdateVote"}, StatusUnverified, reasonNoEnd},
		{"no literal", Citation{Path: "worker/Program.cs", StartLine: 3, EndLine: ip(3)}, StatusUnverified, reasonNoLit},
		{"start past end of file", Citation{Path: "worker/Program.cs", StartLine: 7, EndLine: ip(7), Symbol: "x"}, StatusContradicted, reasonRange},
		{"end past end of file", Citation{Path: "worker/Program.cs", StartLine: 6, EndLine: ip(7), Symbol: "}"}, StatusContradicted, reasonRange},
		{"last line", Citation{Path: "worker/Program.cs", StartLine: 6, EndLine: ip(6), Symbol: "}"}, StatusVerified, ""},
		{"end before start", Citation{Path: "worker/Program.cs", StartLine: 4, EndLine: ip(3), Symbol: "UpdateVote"}, StatusContradicted, reasonRange},
		{"missing file", Citation{Path: "worker/Nope.cs", StartLine: 1, EndLine: ip(1), Symbol: "x"}, StatusContradicted, reasonNoFile},
		{"a directory", Citation{Path: "worker", StartLine: 1, EndLine: ip(1), Symbol: "x"}, StatusContradicted, reasonNoFile},
		{"crlf", Citation{Path: "crlf.txt", StartLine: 2, EndLine: ip(2), Symbol: "needle"}, StatusVerified, ""},
		{"crlf symbol with CR is not found", Citation{Path: "crlf.txt", StartLine: 2, EndLine: ip(2), Symbol: "needle\r"}, StatusContradicted, reasonNoSymbol},
		{"no final newline", Citation{Path: "nonl.txt", StartLine: 2, EndLine: ip(2), Symbol: "two"}, StatusVerified, ""},
		{"no final newline, one past", Citation{Path: "nonl.txt", StartLine: 3, EndLine: ip(3), Symbol: "two"}, StatusContradicted, reasonRange},
		{"symlink escape", Citation{Path: "escape.txt", StartLine: 1, EndLine: ip(1), Symbol: "needle"}, StatusUnverified, reasonOutside},
		{"symlink inside", Citation{Path: "inside.cs", StartLine: 3, EndLine: ip(3), Symbol: "UpdateVote"}, StatusVerified, ""},
		{"dotdot", Citation{Path: "../secret.txt", StartLine: 1, EndLine: ip(1), Symbol: "needle"}, StatusUnverified, reasonOutside},
		{"dotdot inside", Citation{Path: "worker/../worker/Program.cs", StartLine: 3, EndLine: ip(3), Symbol: "UpdateVote"}, StatusUnverified, reasonOutside},
		{"absolute", Citation{Path: "/etc/passwd", StartLine: 1, EndLine: ip(1), Symbol: "root"}, StatusUnverified, reasonOutside},
		{"empty path", Citation{Path: "", StartLine: 1, EndLine: ip(1), Symbol: "x"}, StatusUnverified, reasonOutside},
		{"too large", Citation{Path: "big.txt", StartLine: 1, EndLine: ip(1), Symbol: "x"}, StatusUnverified, reasonTooBig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, why := verifyOne(mustRoot(t, e), tc.c)
			if st != tc.status || why != tc.reason {
				t.Errorf("got %s %q, want %s %q", st, why, tc.status, tc.reason)
			}
		})
	}
}

func mustRoot(t *testing.T, e Env) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(e.RepoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func vreq(cs ...Citation) string {
	b, _ := json.Marshal(VerifyRequest{Schema: VerifySchema, Citations: cs})
	return string(b)
}

// The result is request-ordered, deterministic (two runs, same bytes), carries the revision, and never a file's content.
func TestRunVerifyWritesADeterministicResult(t *testing.T) {
	e, _ := vtree(t)
	raw := vreq(
		Citation{ID: 7, Path: "worker/Program.cs", StartLine: 3, EndLine: ip(3), Symbol: "UpdateVote"},
		Citation{ID: 2, Path: "escape.txt", StartLine: 1, EndLine: ip(1), Symbol: "needle"},
		Citation{ID: 5, Path: "worker/Program.cs", StartLine: 1, EndLine: ip(1), Symbol: "UpdateVote"})
	var outs [][]byte
	for i := 0; i < 2; i++ {
		r, err := ParseVerify(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RunVerify(e, r); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(e.Out, "verify-result.json"))
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, b)
	}
	if string(outs[0]) != string(outs[1]) {
		t.Fatalf("two runs differ:\n%s\n%s", outs[0], outs[1])
	}
	want := fmt.Sprintf(`{
  "schema": "ohanalabs.codeintel-verify-result.v1",
  "revision": %q,
  "results": [
    {
      "id": 7,
      "status": "verified"
    },
    {
      "id": 2,
      "status": "unverified",
      "reason": "path outside the tree"
    },
    {
      "id": 5,
      "status": "contradicted",
      "reason": "symbol not in lines"
    }
  ]
}
`, e.RepoSHA)
	if string(outs[0]) != want {
		t.Errorf("result:\n%s\nwant:\n%s", outs[0], want)
	}
	for _, leak := range []string{"INSERT", "class Program", "outside needle"} {
		if strings.Contains(string(outs[0]), leak) {
			t.Errorf("result leaks file content %q", leak)
		}
	}
}

func TestParseVerifyRefusals(t *testing.T) {
	good := Citation{ID: 0, Path: "a", StartLine: 1, EndLine: ip(1), Symbol: "x"}
	many := make([]Citation, MaxVerifyCitations+1)
	for i := range many {
		many[i] = Citation{ID: i, Path: "a", StartLine: 1, EndLine: ip(1), Symbol: "x"}
	}
	for name, raw := range map[string]string{
		"empty":            "",
		"not json":         "{",
		"array":            "[]",
		"missing schema":   `{"citations":[]}`,
		"missing cites":    `{"schema":"` + VerifySchema + `"}`,
		"wrong schema":     `{"schema":"x","citations":[]}`,
		"unknown field":    `{"schema":"` + VerifySchema + `","citations":[],"extra":1}`,
		"unknown in item":  `{"schema":"` + VerifySchema + `","citations":[{"id":0,"path":"a","startLine":1,"endLine":1,"symbol":"x","z":1}]}`,
		"missing endLine":  `{"schema":"` + VerifySchema + `","citations":[{"id":0,"path":"a","startLine":1,"symbol":"x"}]}`,
		"startLine 0":      vreq(Citation{ID: 0, Path: "a", StartLine: 0, EndLine: ip(1), Symbol: "x"}),
		"negative id":      vreq(Citation{ID: -1, Path: "a", StartLine: 1, EndLine: ip(1), Symbol: "x"}),
		"repeated id":      vreq(good, good),
		"65 citations":     vreq(many...),
		"over 32 KiB":      vreq(Citation{ID: 0, Path: strings.Repeat("a", MaxVerifyBytes), StartLine: 1, EndLine: ip(1), Symbol: "x"}),
		"trailing garbage": vreq(good) + `{}`,
	} {
		if _, err := ParseVerify(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseVerify(vreq(many[:MaxVerifyCitations]...)); err != nil {
		t.Errorf("64 citations refused: %v", err)
	}
	if _, err := ParseVerify(`{"schema":"` + VerifySchema + `","citations":[{"id":0,"path":"a","startLine":1,"endLine":null,"symbol":""}]}`); err != nil {
		t.Errorf("null endLine refused: %v", err)
	}
}
