package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"testing"
	"time"
)

// The manifest's version and the wrapper's DefaultVersion are one value: a fragment must never claim another version.
func TestManifestVersionIsTheWrapperVersion(t *testing.T) {
	b, err := os.ReadFile("../engram-analyzer.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^version:\s*(\S+)\s*$`).FindSubmatch(b)
	if m == nil || string(m[1]) != DefaultVersion {
		t.Fatalf("engram-analyzer.yaml version %q != wrapper DefaultVersion %q", m, DefaultVersion)
	}
}

func TestFragmentCarriesTheBuildIdentity(t *testing.T) {
	defer func(r, i, rt string) { Revision, ImageRepo, Runtime = r, i, rt }(Revision, ImageRepo, Runtime)
	Revision, ImageRepo, Runtime = "017e6a11d0000000000000000000000000000000", "ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire", "go1.23; ripwire 0.7.0"
	e := env(t, tree(t))
	md := func(e Env) map[string]any {
		var buf bytes.Buffer
		WriteFragment(&buf, e, "ripwire-index", "c", IndexResult{Files: []string{"a"}}, time.Now(), time.Now())
		var m map[string]any
		json.Unmarshal(buf.Bytes(), &m)
		return m["metadata"].(map[string]any)
	}
	got := md(e)
	if got["revision"] != Revision || got["image"] != ImageRepo || got["analyzer_runtime"] != Runtime || got["version"] != DefaultVersion {
		t.Errorf("identity: %v", got)
	}
	e.Image, e.Version = "ghcr.io/x/y:vionix-main-017e6a1@sha256:abc", "vionix-main-017e6a1"
	if got := md(e); got["image"] != e.Image || got["version"] != e.Version {
		t.Errorf("the runner's ANALYZER_IMAGE / ANALYZER_VERSION win over the baked values: %v", got)
	}
}

type versionTool struct{ out string }

func (v versionTool) Run(_ context.Context, _ string, _ []string, _ string, _ ...string) ([]byte, int, error) {
	return []byte(v.out), 0, nil
}

func TestToolVersionFirstLine(t *testing.T) {
	e := env(t, tree(t))
	if got := ToolVersion(context.Background(), e, versionTool{"ripwire 0.7.0-dev (Release)\nmore\n"}); got != "ripwire 0.7.0-dev (Release)" {
		t.Errorf("got %q", got)
	}
}
