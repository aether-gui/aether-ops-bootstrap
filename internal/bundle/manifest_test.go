package bundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		BundleVersion: "2026.04.1",
		BundleSHA256:  "abc123",
		BuildInfo: BuildInfo{
			GoVersion: "go1.22.2",
			GitSHA:    "deadbeef",
			Builder:   "ci",
			Timestamp: "2026-04-07T00:00:00Z",
		},
		Components: ComponentList{
			Debs: []DebEntry{
				{Name: "git", Version: "1:2.43.0-1", Arch: "amd64", Suite: "noble", Filename: "debs/noble/amd64/git.deb", SHA256: "def456"},
			},
			RKE2: &RKE2Entry{
				Version:   "v1.33.1+rke2r1",
				Variants:  []string{"canal"},
				ImageMode: "all-in-one",
				Artifacts: []RKE2Artifact{
					{Type: "binary", Arch: "amd64", Path: "rke2/rke2.linux-amd64.tar.gz", SHA256: "aaa", Size: 54321000},
					{Type: "images", Arch: "amd64", Path: "rke2/rke2-images.linux-amd64.tar.zst", SHA256: "bbb", Size: 987654000},
					{Type: "checksum", Arch: "amd64", Path: "rke2/sha256sum-amd64.txt", SHA256: "ccc", Size: 1234},
				},
			},
			Helm: &HelmEntry{
				Version: "v3.17.3",
				Files: []BundleFile{
					{Path: "helm/helm", SHA256: "helm123", Size: 50000},
				},
			},
			AetherOps: &AetherOpsEntry{
				Version: "1.4.0",
				Files: []BundleFile{
					{Path: "aether-ops/aether-ops", SHA256: "bbb", Size: 12345000},
				},
			},
		},
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")

	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if got.SchemaVersion != m.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion, m.SchemaVersion)
	}
	if got.BundleVersion != m.BundleVersion {
		t.Errorf("BundleVersion = %q, want %q", got.BundleVersion, m.BundleVersion)
	}
	if got.BundleSHA256 != m.BundleSHA256 {
		t.Errorf("BundleSHA256 = %q, want %q", got.BundleSHA256, m.BundleSHA256)
	}
	if got.BuildInfo.GoVersion != m.BuildInfo.GoVersion {
		t.Errorf("BuildInfo.GoVersion = %q, want %q", got.BuildInfo.GoVersion, m.BuildInfo.GoVersion)
	}
	if len(got.Components.Debs) != 1 {
		t.Fatalf("len(Debs) = %d, want 1", len(got.Components.Debs))
	}
	if got.Components.Debs[0].Name != "git" {
		t.Errorf("Debs[0].Name = %q, want %q", got.Components.Debs[0].Name, "git")
	}
	if got.Components.Debs[0].Suite != "noble" {
		t.Errorf("Debs[0].Suite = %q, want %q", got.Components.Debs[0].Suite, "noble")
	}
	if got.Components.Helm == nil {
		t.Fatal("Helm is nil, want non-nil")
	}
	if got.Components.Helm.Version != "v3.17.3" {
		t.Errorf("Helm.Version = %q, want %q", got.Components.Helm.Version, "v3.17.3")
	}
	if got.Components.RKE2 == nil {
		t.Fatal("RKE2 is nil, want non-nil")
	}
	if got.Components.RKE2.Version != "v1.33.1+rke2r1" {
		t.Errorf("RKE2.Version = %q, want %q", got.Components.RKE2.Version, "v1.33.1+rke2r1")
	}
	if got.Components.RKE2.ImageMode != "all-in-one" {
		t.Errorf("RKE2.ImageMode = %q, want %q", got.Components.RKE2.ImageMode, "all-in-one")
	}
	if len(got.Components.RKE2.Artifacts) != 3 {
		t.Fatalf("len(RKE2.Artifacts) = %d, want 3", len(got.Components.RKE2.Artifacts))
	}
	if got.Components.RKE2.Artifacts[0].Type != "binary" {
		t.Errorf("RKE2.Artifacts[0].Type = %q, want %q", got.Components.RKE2.Artifacts[0].Type, "binary")
	}
	if got.Components.RKE2.Artifacts[1].Type != "images" {
		t.Errorf("RKE2.Artifacts[1].Type = %q, want %q", got.Components.RKE2.Artifacts[1].Type, "images")
	}
	if got.Components.AetherOps == nil {
		t.Fatal("AetherOps is nil, want non-nil")
	}
	if got.Components.AetherOps.Version != "1.4.0" {
		t.Errorf("AetherOps.Version = %q, want %q", got.Components.AetherOps.Version, "1.4.0")
	}
}

func TestReadMissingFile(t *testing.T) {
	_, err := Read("/nonexistent/path/manifest.json")
	if err == nil {
		t.Fatal("Read with missing file should return error")
	}
}

func TestReadInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")

	if err := os.WriteFile(path, []byte("not json"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := Read(path)
	if err == nil {
		t.Fatal("Read with invalid JSON should return error")
	}
}

func TestWriteAndReadEmptyManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.json")

	m := &Manifest{SchemaVersion: SchemaVersion}

	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if got.SchemaVersion != SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion, SchemaVersion)
	}
	if got.Components.RKE2 != nil {
		t.Errorf("RKE2 should be nil for empty manifest")
	}
}

func TestManifestAptRepoRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		BundleVersion: "2026.05.07.1",
		Components: ComponentList{
			AptRepo: &AptRepoEntry{
				Path:      "apt-repo",
				Codenames: []string{"noble"},
				TopLevel:  []string{"ansible", "git", "ssh", "iptables-persistent"},
			},
		},
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if got.Components.AptRepo == nil {
		t.Fatal("AptRepo round-tripped as nil")
	}
	if got.Components.AptRepo.Path != "apt-repo" {
		t.Errorf("AptRepo.Path = %q, want %q", got.Components.AptRepo.Path, "apt-repo")
	}
	if len(got.Components.AptRepo.Codenames) != 1 || got.Components.AptRepo.Codenames[0] != "noble" {
		t.Errorf("AptRepo.Codenames = %v, want [noble]", got.Components.AptRepo.Codenames)
	}
	if len(got.Components.AptRepo.TopLevel) != 4 {
		t.Errorf("AptRepo.TopLevel = %v, want 4 entries", got.Components.AptRepo.TopLevel)
	}
}

func TestManifestOnrampChartsImagesRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		BundleVersion: "1.0.0",
		Components: ComponentList{
			Onramp: &OnrampEntry{
				Repo:        "https://github.com/opennetworkinglab/aether-onramp.git",
				Ref:         "master",
				ResolvedSHA: "abcdef1234567890",
				Path:        "onramp/aether-onramp",
				Files: []BundleFile{
					{Path: "onramp/aether-onramp/Makefile", SHA256: "aa", Size: 1024},
				},
			},
			HelmCharts: []HelmChartsEntry{
				{
					Name:        "sdcore",
					Repo:        "https://github.com/omec-project/sdcore-helm-charts.git",
					Ref:         "master",
					ResolvedSHA: "1111222233334444",
					Path:        "helm-charts/sdcore",
				},
			},
			Images: &ImagesEntry{
				Images: []ImageArtifact{
					{
						Ref:    "ghcr.io/omec-project/amf:rel-1.8.0",
						Digest: "sha256:cafebabe",
						Path:   "images/ghcr.io_omec-project_amf_rel-1.8.0.tar",
						SHA256: "hash",
						Size:   987654,
					},
				},
			},
		},
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if got.Components.Onramp == nil || got.Components.Onramp.ResolvedSHA != "abcdef1234567890" {
		t.Errorf("Onramp.ResolvedSHA not round-tripped: %+v", got.Components.Onramp)
	}
	if len(got.Components.HelmCharts) != 1 || got.Components.HelmCharts[0].Name != "sdcore" {
		t.Errorf("HelmCharts not round-tripped: %+v", got.Components.HelmCharts)
	}
	if got.Components.Images == nil || len(got.Components.Images.Images) != 1 {
		t.Fatalf("Images not round-tripped: %+v", got.Components.Images)
	}
	if got.Components.Images.Images[0].Ref != "ghcr.io/omec-project/amf:rel-1.8.0" {
		t.Errorf("Images[0].Ref = %q", got.Components.Images.Images[0].Ref)
	}
}

func TestComputeTreeSHA256(t *testing.T) {
	files := []BundleFile{
		{Path: "b/y", SHA256: "bb"},
		{Path: "a/x", SHA256: "aa"},
	}
	got := ComputeTreeSHA256(files)
	if got == "" {
		t.Fatal("expected non-empty hash for non-empty input")
	}

	// Reordering inputs must not change the hash.
	reordered := []BundleFile{
		{Path: "a/x", SHA256: "aa"},
		{Path: "b/y", SHA256: "bb"},
	}
	if again := ComputeTreeSHA256(reordered); again != got {
		t.Errorf("hash changed on reorder: %q != %q", got, again)
	}

	// Different content → different hash.
	mutated := []BundleFile{
		{Path: "a/x", SHA256: "aa"},
		{Path: "b/y", SHA256: "cc"},
	}
	if mut := ComputeTreeSHA256(mutated); mut == got {
		t.Errorf("hash unchanged after content mutation: %q", mut)
	}

	// Empty input → empty hash so JSON-omitempty stays clean.
	if empty := ComputeTreeSHA256(nil); empty != "" {
		t.Errorf("empty input should hash to empty string; got %q", empty)
	}
}

func TestManifestAetherOpsSourceRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		src  *AetherOpsSource
	}{
		{
			name: "release",
			src: &AetherOpsSource{
				Mode: "release",
				Repo: "aether-gui/aether-ops",
				Ref:  "v0.2.3",
			},
		},
		{
			name: "source",
			src: &AetherOpsSource{
				Mode:        "source",
				Repo:        "aether-gui/aether-ops",
				Ref:         "main",
				ResolvedSHA: "0123456789abcdef0123456789abcdef01234567",
				FrontendRef: "main",
			},
		},
		{
			name: "local",
			src: &AetherOpsSource{
				Mode:      "local",
				LocalPath: "./artifacts/aether-ops_0.2.3_linux_amd64.tar.gz",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manifest{
				SchemaVersion: SchemaVersion,
				BundleVersion: "test",
				Components: ComponentList{
					AetherOps: &AetherOpsEntry{Version: "v0.2.3", Source: tc.src},
				},
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "manifest.json")
			if err := Write(path, m); err != nil {
				t.Fatalf("Write: %v", err)
			}
			got, err := Read(path)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got.Components.AetherOps == nil || got.Components.AetherOps.Source == nil {
				t.Fatalf("AetherOps.Source round-tripped as nil: %+v", got.Components.AetherOps)
			}
			if got.Components.AetherOps.Source.Mode != tc.src.Mode {
				t.Errorf("Mode = %q, want %q", got.Components.AetherOps.Source.Mode, tc.src.Mode)
			}
			if got.Components.AetherOps.Source.LocalPath != tc.src.LocalPath {
				t.Errorf("LocalPath = %q, want %q", got.Components.AetherOps.Source.LocalPath, tc.src.LocalPath)
			}
			if got.Components.AetherOps.Source.ResolvedSHA != tc.src.ResolvedSHA {
				t.Errorf("ResolvedSHA = %q, want %q", got.Components.AetherOps.Source.ResolvedSHA, tc.src.ResolvedSHA)
			}
		})
	}
}

func TestManifestOmitEmptySource(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		Components: ComponentList{
			AetherOps: &AetherOpsEntry{Version: "v0.2.3"},
		},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if bytes.Contains(raw, []byte(`"source"`)) {
		t.Errorf("expected omitempty to drop source field; got: %s", raw)
	}
}

func TestManifestOnrampPatchesRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		Components: ComponentList{
			Onramp: &OnrampEntry{
				Repo:        "https://example.com/onramp.git",
				ResolvedSHA: "abc",
				Path:        "onramp/aether-onramp",
				Patches: []PatchRecord{
					{
						Kind:      "builtin",
						Target:    "deployment/roles/core/vars/main.yml",
						Applier:   "build-bundle:onrampPatches",
						Source:    "airgapped.enabled=true",
						Timestamp: "2026-05-28T14:22:01Z",
						SHA256:    "sha1",
					},
					{
						Kind:      "user",
						Target:    "vars/site.yml",
						Applier:   "build-bundle",
						Source:    "/home/me/patches/site.yml",
						Timestamp: "2026-05-28T14:22:02Z",
						SHA256:    "sha2",
					},
					{
						Kind:      "post-build",
						Target:    "vars/extra.yml",
						Applier:   "patch-bundle",
						Source:    "/home/me/extra.yml",
						Timestamp: "2026-05-29T09:11:00Z",
						SHA256:    "sha3",
					},
				},
			},
		},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.Components.Onramp == nil || len(got.Components.Onramp.Patches) != 3 {
		t.Fatalf("Patches not round-tripped: %+v", got.Components.Onramp)
	}
	kinds := []string{
		got.Components.Onramp.Patches[0].Kind,
		got.Components.Onramp.Patches[1].Kind,
		got.Components.Onramp.Patches[2].Kind,
	}
	want := []string{"builtin", "user", "post-build"}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("Patches[%d].Kind = %q, want %q", i, kinds[i], want[i])
		}
	}
}

func TestParseBytes(t *testing.T) {
	m := &Manifest{SchemaVersion: SchemaVersion, BundleVersion: "1.0"}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.BundleVersion != "1.0" {
		t.Errorf("BundleVersion = %q, want 1.0", got.BundleVersion)
	}

	bad := []byte(`{"schema_version": 999}`)
	if _, err := Parse(bad); err == nil {
		t.Fatal("Parse should reject mismatched schema_version")
	}
}

func TestReadSchemaVersionMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad-schema.json")

	if err := os.WriteFile(path, []byte(`{"schema_version": 999}`), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := Read(path)
	if err == nil {
		t.Fatal("Read with wrong schema version should return error")
	}

	var schemaErr *ErrManifestSchema
	if !errors.As(err, &schemaErr) {
		t.Fatalf("error should be *ErrManifestSchema, got %T: %v", err, err)
	}
	if schemaErr.Got != 999 {
		t.Errorf("ErrManifestSchema.Got = %d, want 999", schemaErr.Got)
	}
}

func TestManifestPinsRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		BundleVersion: "2026.12.15.1",
		Pins: []PinRecord{
			{Name: "onramp.ref", Value: "9a015eb", Origin: PinInherited, From: "aether-ops v1.0.7 versions.json onramp.ref"},
			{Name: "rke2.version", Value: "v1.35.0+rke2r1", Origin: PinOverride, From: "onramp vars/main.yml k8s.rke2.version",
				Inherited: "v1.36.4+rke2r1", Reason: "site certification"},
		},
	}
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pins) != 2 || got.Pins[1] != m.Pins[1] {
		t.Errorf("pins = %+v", got.Pins)
	}
}

func TestManifestWithoutPinsOmitsField(t *testing.T) {
	data, err := json.Marshal(&Manifest{SchemaVersion: SchemaVersion})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"pins"`)) {
		t.Errorf("empty pins should be omitted: %s", data)
	}
	// Manifests written before pins existed still parse.
	if _, err := Parse([]byte(`{"schema_version":2,"bundle_version":"x","components":{}}`)); err != nil {
		t.Errorf("Parse without pins: %v", err)
	}
}

func TestManifestEntriesRoundTrip(t *testing.T) {
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		Components: ComponentList{Manifests: []ManifestEntry{{
			Name: "local-path-storage", URL: "https://example.com/v0.0.24/x.yaml", Version: "v0.0.24",
			Path: "manifests/local-path-storage.yaml", SHA256: "aa", UpstreamSHA256: "bb", Size: 3,
			Images: []string{"docker.io/library/busybox:1.37"},
		}}},
	}
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := Write(path, m); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	e := got.Components.ManifestByName("local-path-storage")
	if e == nil || e.SHA256 != "aa" || e.Images[0] != "docker.io/library/busybox:1.37" {
		t.Errorf("entry = %+v", e)
	}
	if got.Components.ManifestByName("missing") != nil {
		t.Error("ManifestByName should return nil for an unknown name")
	}
}
