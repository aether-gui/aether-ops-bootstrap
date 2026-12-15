package builder

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

func writeTarGz(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aether-ops_1.0.7_linux_amd64.tar.gz")
	createTarGz(t, path, files)
	return path
}

func TestBuildAetherOpsLocalArchiveReadsVersions(t *testing.T) {
	archive := writeTarGz(t, map[string]string{
		"aether-ops":         "binary",
		"aether-ops.service": "[Unit]\n",
		"versions.json":      testVersionsJSON(testOnrampRef),
	})
	spec := &bundle.AetherOpsSpec{Version: "v1.0.7", Source: archive, Repo: bundle.DefaultAetherOpsRepo}

	entry, versions, err := BuildAetherOps(context.Background(), &Downloader{}, spec, t.TempDir())
	if err != nil {
		t.Fatalf("BuildAetherOps: %v", err)
	}
	if entry == nil || versions == nil {
		t.Fatalf("entry=%v versions=%v", entry, versions)
	}
	if versions.OnRamp.Ref != testOnrampRef {
		t.Errorf("onramp ref = %q", versions.OnRamp.Ref)
	}

	// The resolve-only path reads the same document without staging.
	v2, err := ResolveAetherOpsVersions(context.Background(), &Downloader{}, spec)
	if err != nil || v2 == nil || v2.OnRamp.Ref != testOnrampRef {
		t.Errorf("ResolveAetherOpsVersions = %+v, %v", v2, err)
	}
}

func TestBuildAetherOpsLocalArchiveWithoutVersions(t *testing.T) {
	archive := writeTarGz(t, map[string]string{
		"aether-ops":         "binary",
		"aether-ops.service": "[Unit]\n",
	})
	spec := &bundle.AetherOpsSpec{Version: "v1.0.6", Source: archive, Repo: bundle.DefaultAetherOpsRepo}

	_, versions, err := BuildAetherOps(context.Background(), &Downloader{}, spec, t.TempDir())
	if err != nil {
		t.Fatalf("BuildAetherOps: %v", err)
	}
	if versions != nil {
		t.Errorf("versions = %+v, want nil for a release without versions.json", versions)
	}
}

func TestBuildAetherOpsLocalArchiveBadVersions(t *testing.T) {
	archive := writeTarGz(t, map[string]string{
		"aether-ops":         "binary",
		"aether-ops.service": "[Unit]\n",
		"versions.json":      `{"schema_version":9}`,
	})
	spec := &bundle.AetherOpsSpec{Version: "v9", Source: archive, Repo: bundle.DefaultAetherOpsRepo}
	if _, _, err := BuildAetherOps(context.Background(), &Downloader{}, spec, t.TempDir()); err == nil {
		t.Fatal("expected error for an unknown versions.json schema")
	}
}

func TestBuildAetherOpsLocalBinaryReadsSiblingVersions(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"aether-ops":         "binary",
		"aether-ops.service": "[Unit]\n",
		"versions.json":      testVersionsJSON(testOnrampRef),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	spec := &bundle.AetherOpsSpec{Version: "v1.0.7", Source: filepath.Join(dir, "aether-ops"), Repo: bundle.DefaultAetherOpsRepo}
	_, versions, err := BuildAetherOps(context.Background(), &Downloader{}, spec, t.TempDir())
	if err != nil {
		t.Fatalf("BuildAetherOps: %v", err)
	}
	if versions == nil || versions.OnRamp.Ref != testOnrampRef {
		t.Errorf("versions = %+v", versions)
	}
}

// rewriteTransport sends every request to target, keeping the path, so
// code that hardcodes github.com URLs can be served by httptest.
type rewriteTransport struct{ target *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = rt.target.Scheme, rt.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func TestBuildAetherOpsDownloadReadsVersions(t *testing.T) {
	archive := createTarGzBytes(t, map[string]string{
		"aether-ops":    "binary",
		"versions.json": testVersionsJSON(testOnrampRef),
	})
	checksums := fmt.Sprintf("%s  aether-ops_1.0.7_linux_amd64.tar.gz\n", sha256hex(archive))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/aether-gui/aether-ops/releases/download/v1.0.7/checksums.txt":
			fmt.Fprint(w, checksums)
		case "/aether-gui/aether-ops/releases/download/v1.0.7/aether-ops_1.0.7_linux_amd64.tar.gz":
			_, _ = w.Write(archive)
		case "/aether-gui/aether-ops/v1.0.7/deploy/systemd/aether-ops.service":
			fmt.Fprint(w, "[Unit]\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	dl := &Downloader{Client: &http.Client{Transport: rewriteTransport{target}}}
	spec := &bundle.AetherOpsSpec{Version: "v1.0.7", Repo: bundle.DefaultAetherOpsRepo}

	entry, versions, err := BuildAetherOps(context.Background(), dl, spec, t.TempDir())
	if err != nil {
		t.Fatalf("BuildAetherOps: %v", err)
	}
	if entry.Source == nil || entry.Source.Mode != "release" {
		t.Errorf("source = %+v", entry.Source)
	}
	if versions == nil || versions.OnRamp.Ref != testOnrampRef {
		t.Errorf("versions = %+v", versions)
	}

	v2, err := ResolveAetherOpsVersions(context.Background(), dl, spec)
	if err != nil || v2 == nil || v2.OnRamp.Ref != testOnrampRef {
		t.Errorf("ResolveAetherOpsVersions = %+v, %v", v2, err)
	}
}

func TestRenderAetherOpsVersionsFromSource(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	// A minimal stand-in for an aether-ops checkout carrying the
	// versions-json generator.
	workspace := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/aether-ops\n\ngo 1.21\n",
		"tools/go/versions-json/main.go": `package main

import (
	"flag"
	"fmt"
)

func main() {
	version := flag.String("version", "", "")
	commit := flag.String("commit", "", "")
	flag.Parse()
	fmt.Printf(` + "`" + `{"schema_version":1,"aether_ops":{"version":%q,"commit":%q},"onramp":{"repo":"` + testOnrampRepo + `","ref":"` + testOnrampRef + `"}}` + "`" + `, *version, *commit)
}
`,
	}
	for name, content := range files {
		p := filepath.Join(workspace, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	runGit(t, workspace, "init", "--initial-branch=main")
	runGit(t, workspace, "config", "user.email", "test@example.com")
	runGit(t, workspace, "config", "user.name", "Test")
	runGit(t, workspace, "config", "commit.gpgsign", "false")
	runGit(t, workspace, "add", ".")
	runGit(t, workspace, "commit", "-m", "init")

	spec := &bundle.AetherOpsSpec{Version: "v1.0.7", Ref: "main"}
	v, err := renderAetherOpsVersions(context.Background(), spec, workspace)
	if err != nil {
		t.Fatalf("renderAetherOpsVersions: %v", err)
	}
	if v == nil || v.OnRamp.Ref != testOnrampRef || v.AetherOps.Version != "1.0.7" || len(v.AetherOps.Commit) != 40 {
		t.Errorf("versions = %+v", v)
	}

	// A checkout that predates the generator has no pins.
	if v, err := renderAetherOpsVersions(context.Background(), spec, t.TempDir()); err != nil || v != nil {
		t.Errorf("old checkout: %+v, %v", v, err)
	}
}
