package bundle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	// Parse the canonical bundle.yaml from specs/.
	s, err := ParseSpec("../../specs/bundle.yaml")
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}

	if s.SchemaVersion != SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", s.SchemaVersion, SchemaVersion)
	}
	if s.BundleVersion == "" {
		t.Error("BundleVersion should not be empty")
	}

	// Ubuntu targets.
	if len(s.Ubuntu.Suites) == 0 {
		t.Fatal("len(Suites) = 0, want at least 1")
	}
	if len(s.Ubuntu.Architectures) == 0 {
		t.Fatal("len(Architectures) = 0, want at least 1")
	}

	// Debs.
	if len(s.Debs) < 3 {
		t.Fatalf("len(Debs) = %d, want at least 3", len(s.Debs))
	}
	debNames := map[string]bool{}
	for _, d := range s.Debs {
		debNames[d.Name] = true
	}
	for _, want := range []string{"ansible", "git", "make"} {
		if !debNames[want] {
			t.Errorf("missing deb %q", want)
		}
	}
	// Check first deb is ansible.
	if s.Debs[0].Name != "ansible" {
		t.Errorf("Debs[0].Name = %q, want ansible", s.Debs[0].Name)
	}

	// RKE2.
	if s.RKE2 == nil {
		t.Fatal("RKE2 is nil")
	}
	// Inherited from OnRamp at build time; the canonical spec must not
	// re-pin it.
	if s.RKE2.Version != "" {
		t.Errorf("RKE2.Version = %q, want empty (inherited from OnRamp)", s.RKE2.Version)
	}
	if s.Helm == nil || s.Helm.Version != "" {
		t.Errorf("Helm = %+v, want present with inherited (empty) version", s.Helm)
	}
	if s.Onramp == nil || s.Onramp.Ref != "" || s.Onramp.Repo != "" {
		t.Errorf("Onramp = %+v, want repo/ref inherited from aether-ops", s.Onramp)
	}
	for _, hc := range s.HelmCharts {
		if hc.RefFrom == nil {
			t.Errorf("helm_charts[%s] has no ref_from", hc.Name)
		}
		if hc.Ref != "" && hc.OverrideReason == "" {
			t.Errorf("helm_charts[%s] pins %q without override_reason", hc.Name, hc.Ref)
		}
	}
	if s.Images == nil || len(s.Images.OnrampComponents) == 0 {
		t.Error("images.onramp_components should select OnRamp components")
	}
	if len(s.Manifests) != 1 || s.Manifests[0].Name != "local-path-storage" || s.Manifests[0].VersionFrom == nil || s.Manifests[0].Version != "" {
		t.Errorf("Manifests = %+v, want local-path-storage with an inherited version", s.Manifests)
	}
	for _, ref := range s.Images.Extra {
		if strings.Contains(ref, "local-path-provisioner") || strings.Contains(ref, "busybox") {
			t.Errorf("images.extra still hand-lists %s; it comes from the local-path-storage manifest", ref)
		}
	}
	if err := ValidateSpec(s); err != nil {
		t.Errorf("canonical spec fails validation: %v", err)
	}
	if s.RKE2.ImageMode != ImageModeCoreVariant {
		t.Errorf("RKE2.ImageMode = %q, want %q", s.RKE2.ImageMode, ImageModeCoreVariant)
	}
	if s.RKE2.Source != DefaultRKE2Source {
		t.Errorf("RKE2.Source = %q, want default %q", s.RKE2.Source, DefaultRKE2Source)
	}
	wantVariants := []string{"canal", "multus"}
	if len(s.RKE2.Variants) != len(wantVariants) {
		t.Errorf("RKE2.Variants = %v, want %v", s.RKE2.Variants, wantVariants)
	} else {
		for i, v := range wantVariants {
			if s.RKE2.Variants[i] != v {
				t.Errorf("RKE2.Variants[%d] = %q, want %q", i, s.RKE2.Variants[i], v)
			}
		}
	}

	// AetherOps.
	if s.AetherOps == nil {
		t.Fatal("AetherOps is nil")
	}
	if s.AetherOps.Version == "" {
		t.Error("AetherOps.Version should not be empty")
	}
	if s.AetherOps.Source == "" && s.AetherOps.Ref == "" {
		t.Error("AetherOps should have either Source or Ref set")
	}
	if s.AetherOps.Repo != DefaultAetherOpsRepo {
		t.Errorf("AetherOps.Repo = %q, want default %q", s.AetherOps.Repo, DefaultAetherOpsRepo)
	}
	if s.AetherOps.OnrampUser != "aether" {
		t.Errorf("AetherOps.OnrampUser = %q, want default %q", s.AetherOps.OnrampUser, "aether")
	}
	// OnrampPassword has no spec-level default — it is resolved at
	// install time from --onramp-password, AETHER_ONRAMP_PASSWORD, the
	// spec, or a generated random value.
	if s.AetherOps.OnrampPassword != "" {
		t.Errorf("AetherOps.OnrampPassword = %q, want empty (no spec default)", s.AetherOps.OnrampPassword)
	}
	// Templates.
	if s.TemplatesDir != "./templates" {
		t.Errorf("TemplatesDir = %q, want %q", s.TemplatesDir, "./templates")
	}
}

func TestParseSpecDefaults(t *testing.T) {
	yaml := `
schema_version: 2
bundle_version: "1.0.0"
ubuntu:
  suites: [jammy]
  architectures: [amd64]
rke2:
  version: "v1.33.1+rke2r1"
  variants: [canal]
`
	dir := t.TempDir()
	path := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0644); err != nil {
		t.Fatal(err)
	}

	s, err := ParseSpec(path)
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}

	// Defaults should be applied.
	if s.RKE2.ImageMode != ImageModeAllInOne {
		t.Errorf("ImageMode default = %q, want %q", s.RKE2.ImageMode, ImageModeAllInOne)
	}
	if s.RKE2.Source != DefaultRKE2Source {
		t.Errorf("Source default = %q, want %q", s.RKE2.Source, DefaultRKE2Source)
	}
}

func TestParseSpecMissingFile(t *testing.T) {
	_, err := ParseSpec("/nonexistent/bundle.yaml")
	if err == nil {
		t.Fatal("ParseSpec should fail on missing file")
	}
}

func TestParseSpecInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(path, []byte("{{not yaml"), 0644)

	_, err := ParseSpec(path)
	if err == nil {
		t.Fatal("ParseSpec should fail on invalid YAML")
	}
}

func TestValidateSpecValid(t *testing.T) {
	s, err := ParseSpec("../../specs/bundle.yaml")
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("ValidateSpec: %v", err)
	}
}

func TestValidateSpecBadSchemaVersion(t *testing.T) {
	s := &Spec{SchemaVersion: 99, BundleVersion: "1.0.0"}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject bad schema version")
	}
}

func TestValidateSpecMissingBundleVersion(t *testing.T) {
	s := &Spec{SchemaVersion: 2}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject missing bundle_version")
	}
}

func TestValidateSpecBadSuite(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"bionic"}, Architectures: []string{"amd64"}},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject unrecognized suite")
	}
}

func TestValidateSpecBadArch(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"s390x"}},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject unrecognized architecture")
	}
}

func TestValidateSpecBadImageMode(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		RKE2:          &RKE2Spec{Version: "v1.33.1+rke2r1", ImageMode: "invalid"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject invalid image_mode")
	}
}

func TestValidateSpecCoreVariantRequiresVariants(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		RKE2:          &RKE2Spec{Version: "v1.33.1+rke2r1", ImageMode: ImageModeCoreVariant, Variants: nil},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject core+variant with empty variants")
	}
}

func TestValidateSpecRKE2MissingVersion(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		RKE2:          &RKE2Spec{ImageMode: ImageModeAllInOne},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject RKE2 without version")
	}
}

func TestValidateSpecEmptyDebName(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		Debs:          []DebSpec{{Name: ""}},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject deb with empty name")
	}
}

func TestValidateSpecNoDebs(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		Debs:          nil,
	}
	// No debs is valid — some bundles might only have RKE2.
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("empty debs should be valid: %v", err)
	}
}

func TestValidateSpecMissingTemplatesDir(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "",
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject empty templates_dir")
	}
}

func TestValidateSpecHelmValid(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		Helm:          &HelmSpec{Version: "v3.17.3"},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("valid helm spec should pass: %v", err)
	}
}

func TestValidateSpecHelmMissingVersion(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		Helm:          &HelmSpec{Version: ""},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject helm without version")
	}
}

func TestValidateSpecAetherOpsVersionOnly(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		AetherOps:     &AetherOpsSpec{Version: "v1.0.0", OnrampUser: "aether"},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("version-only (download mode) should be valid: %v", err)
	}
}

func TestValidateSpecAetherOpsRefWithVersion(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		AetherOps:     &AetherOpsSpec{Version: "v0.0.0-dev", Ref: "main", OnrampUser: "aether"},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("ref+version (source mode) should be valid: %v", err)
	}
}

func TestValidateSpecAetherOpsMissingVersion(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		AetherOps:     &AetherOpsSpec{Ref: "main"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject aether_ops without version")
	}
}

func TestValidateSpecAetherOpsRefAndSourceMutuallyExclusive(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		AetherOps:     &AetherOpsSpec{Version: "v1.0.0", Ref: "main", Source: "./binary"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject ref + source together")
	}
}

func TestValidateSpecAetherOpsFrontendRefWithoutRef(t *testing.T) {
	s := &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
		AetherOps:     &AetherOpsSpec{Version: "v1.0.0", FrontendRef: "v2.0.0"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject frontend_ref without ref")
	}
}

func baseValidSpec() *Spec {
	return &Spec{
		SchemaVersion: 2,
		BundleVersion: "1.0.0",
		Ubuntu:        UbuntuSpec{Suites: []string{"jammy"}, Architectures: []string{"amd64"}},
		TemplatesDir:  "./templates",
	}
}

func TestValidateSpecOnrampRequiresRepo(t *testing.T) {
	s := baseValidSpec()
	s.Onramp = &OnrampSpec{Ref: "master"}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject onramp without repo")
	}
}

func TestValidateSpecOnrampValid(t *testing.T) {
	s := baseValidSpec()
	s.Onramp = &OnrampSpec{
		Repo:              "https://github.com/opennetworkinglab/aether-onramp.git",
		Ref:               "master",
		RecurseSubmodules: true,
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("valid onramp spec should pass: %v", err)
	}
}

func TestValidateSpecHelmChartsRequiresRepoAndName(t *testing.T) {
	s := baseValidSpec()
	s.HelmCharts = []HelmChartsSpec{{Name: "", Repo: "https://example/charts.git"}}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject helm_charts entry with empty name")
	}

	s.HelmCharts = []HelmChartsSpec{{Name: "charts", Repo: ""}}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject helm_charts entry with empty repo")
	}
}

func TestValidateSpecHelmChartsRejectsDuplicates(t *testing.T) {
	s := baseValidSpec()
	s.HelmCharts = []HelmChartsSpec{
		{Name: "sdcore", Repo: "https://example/sdcore.git"},
		{Name: "sdcore", Repo: "https://example/sdcore2.git"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject duplicate helm_charts names")
	}
}

func TestValidateSpecImagesAutoExtract(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: true,
		Extra:       []string{"ghcr.io/omec-project/5gc-gnbsim:rel-1.8.0"},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("auto-extract + extras should be valid: %v", err)
	}
}

func TestValidateSpecImagesExplicitList(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: false,
		List:        []string{"ghcr.io/example/app:v1"},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("explicit list should be valid: %v", err)
	}
}

func TestValidateSpecImagesExtraRequiresAutoExtract(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: false,
		Extra:       []string{"ghcr.io/example/app:v1"},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject images.extra without auto_extract")
	}
}

func TestValidateSpecImagesRejectsEmptyEntry(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: false,
		List:        []string{"ghcr.io/example/app:v1", "   "},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("should reject empty/whitespace image entry")
	}
}

func TestValidateSpecImagesSources(t *testing.T) {
	tests := []struct {
		name    string
		sources map[string]ImageSourceSpec
		wantErr string // substring; empty for ok
	}{
		{
			name: "valid single source",
			sources: map[string]ImageSourceSpec{
				"5gc-amf": {Repo: "https://github.com/omec-project/amf.git"},
			},
		},
		{
			name: "valid source with all fields",
			sources: map[string]ImageSourceSpec{
				"upf": {
					Repo:    "https://github.com/omec-project/upf.git",
					Ref:     "v1.0.0",
					Context: "build/docker",
					Target:  "runtime",
				},
			},
		},
		{
			name: "valid multiple sources",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "https://github.com/omec-project/amf.git"},
				"smf": {Repo: "https://github.com/omec-project/smf.git"},
				"upf": {Repo: "https://github.com/omec-project/upf.git"},
			},
		},
		{
			name: "valid ssh URL",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "ssh://git@github.com/omec-project/amf.git"},
			},
		},
		{
			name: "valid git@ URL",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "git@github.com:omec-project/amf.git"},
			},
		},
		{
			name:    "nil sources is valid",
			sources: nil,
		},
		{
			name:    "empty sources map is valid",
			sources: map[string]ImageSourceSpec{},
		},
		{
			name: "missing repo",
			sources: map[string]ImageSourceSpec{
				"amf": {Ref: "main"},
			},
			wantErr: "repo is required",
		},
		{
			name: "key contains slash",
			sources: map[string]ImageSourceSpec{
				"ghcr.io/omec-project/amf": {Repo: "https://github.com/omec-project/amf.git"},
			},
			wantErr: "without registry or tag",
		},
		{
			name: "key contains colon",
			sources: map[string]ImageSourceSpec{
				"amf:v1": {Repo: "https://github.com/omec-project/amf.git"},
			},
			wantErr: "without registry or tag",
		},
		{
			name: "repo is local path",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "/tmp/local-repo"},
			},
			wantErr: "must be an https://, ssh://, or git@ URL",
		},
		{
			name: "repo uses ext:: transport",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "ext::ssh -o ProxyCommand=cmd %S github.com/amf"},
			},
			wantErr: "must be an https://, ssh://, or git@ URL",
		},
		{
			name: "repo starts with dash",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "--upload-pack=evil"},
			},
			wantErr: "must be an https://, ssh://, or git@ URL",
		},
		{
			name: "ref starts with dash",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "https://github.com/omec-project/amf.git", Ref: "--evil"},
			},
			wantErr: "ref must not start with '-'",
		},
		{
			name: "target starts with dash",
			sources: map[string]ImageSourceSpec{
				"amf": {Repo: "https://github.com/omec-project/amf.git", Target: "--evil"},
			},
			wantErr: "target must not start with '-'",
		},
		{
			name: "context with path traversal",
			sources: map[string]ImageSourceSpec{
				"amf": {
					Repo:    "https://github.com/omec-project/amf.git",
					Context: "../escape",
				},
			},
			wantErr: "must be a relative path within the repo",
		},
		{
			name: "context with embedded traversal",
			sources: map[string]ImageSourceSpec{
				"amf": {
					Repo:    "https://github.com/omec-project/amf.git",
					Context: "build/../../../etc",
				},
			},
			wantErr: "must be a relative path within the repo",
		},
		{
			name: "context subdirectory is valid",
			sources: map[string]ImageSourceSpec{
				"amf": {
					Repo:    "https://github.com/omec-project/amf.git",
					Context: "build/docker/amf",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := baseValidSpec()
			s.Images = &ImagesSpec{
				AutoExtract: false,
				List:        []string{"ghcr.io/example/app:v1"},
				Sources:     tt.sources,
			}
			err := ValidateSpec(s)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateSpecImagesSourcesWithAutoExtract(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: true,
		Sources: map[string]ImageSourceSpec{
			"amf": {Repo: "https://github.com/omec-project/amf.git"},
		},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("sources with auto_extract should be valid: %v", err)
	}
}

func TestValidateSpecImagesSourcesBuildRefValid(t *testing.T) {
	s := baseValidSpec()
	s.Images = &ImagesSpec{
		AutoExtract: false,
		List:        []string{"ghcr.io/example/app:v1"},
		BuildRef:    "rel-3.3.2",
		Sources: map[string]ImageSourceSpec{
			"app": {Repo: "https://github.com/example/app.git"},
		},
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("sources with build_ref should be valid: %v", err)
	}
}

func TestIsAllowedGitURL(t *testing.T) {
	allowed := []string{
		"https://github.com/omec-project/amf.git",
		"ssh://git@github.com/omec-project/amf.git",
		"git@github.com:omec-project/amf.git",
	}
	for _, u := range allowed {
		if !isAllowedGitURL(u) {
			t.Errorf("isAllowedGitURL(%q) = false, want true", u)
		}
	}

	rejected := []string{
		"/tmp/local-repo",
		"file:///tmp/local-repo",
		"ext::ssh -o ProxyCommand=cmd %S host/repo",
		"--upload-pack=evil",
		"-c remote.origin.url=bad",
		"http://insecure.com/repo.git",
		"",
	}
	for _, u := range rejected {
		if isAllowedGitURL(u) {
			t.Errorf("isAllowedGitURL(%q) = true, want false", u)
		}
	}
}

func TestValidateFilePatches(t *testing.T) {
	cases := []struct {
		name    string
		patches []FilePatch
		wantErr string // substring; empty for ok
	}{
		{
			name:    "empty slice ok",
			patches: nil,
		},
		{
			name: "valid source",
			patches: []FilePatch{
				{Target: "ocudu/x.conf", Source: "./patches/x.conf"},
			},
		},
		{
			name: "valid content",
			patches: []FilePatch{
				{Target: "ocudu/x.conf", Content: "hello\n"},
			},
		},
		{
			name: "missing target",
			patches: []FilePatch{
				{Content: "x"},
			},
			wantErr: "target is required",
		},
		{
			name: "absolute target",
			patches: []FilePatch{
				{Target: "/etc/passwd", Content: "x"},
			},
			wantErr: "must be relative",
		},
		{
			name: "traversal target",
			patches: []FilePatch{
				{Target: "ocudu/../../escape", Content: "x"},
			},
			wantErr: "'..' segments",
		},
		{
			name: "backslash target",
			patches: []FilePatch{
				{Target: `ocudu\x.conf`, Content: "x"},
			},
			wantErr: "forward slashes",
		},
		{
			name: "neither source nor content",
			patches: []FilePatch{
				{Target: "ocudu/x.conf"},
			},
			wantErr: "source or content",
		},
		{
			name: "both source and content",
			patches: []FilePatch{
				{Target: "ocudu/x.conf", Source: "./x", Content: "x"},
			},
			wantErr: "source or content",
		},
		{
			name: "duplicate targets",
			patches: []FilePatch{
				{Target: "ocudu/x.conf", Content: "a"},
				{Target: "ocudu/x.conf", Content: "b"},
			},
			wantErr: "duplicate target",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateFilePatches(tc.patches, "patches")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestValidateSpecPropagatesPatchErrors(t *testing.T) {
	s := baseValidSpec()
	s.Onramp = &OnrampSpec{
		Repo: "https://example.com/onramp.git",
		Patches: []FilePatch{
			{Target: "/absolute/bad", Content: "x"},
		},
	}
	if err := ValidateSpec(s); err == nil {
		t.Fatal("ValidateSpec must surface invalid onramp.patches")
	}
}

func TestValidateSpecCanonicalDevSpec(t *testing.T) {
	s, err := ParseSpec("../../specs/bundle-dev.yaml")
	if err != nil {
		t.Fatalf("ParseSpec: %v", err)
	}
	if err := ValidateSpec(s); err != nil {
		t.Fatalf("bundle-dev.yaml fails validation: %v", err)
	}
}

func inheritingSpec() *Spec {
	s := baseValidSpec()
	s.AetherOps = &AetherOpsSpec{Version: "v1.0.7", OnrampUser: "aether"}
	s.Onramp = &OnrampSpec{}
	return s
}

func TestValidateSpecInheritance(t *testing.T) {
	ref := func(file, key, format string) *OnrampValueRef {
		return &OnrampValueRef{OnrampFile: file, Key: key, Format: format}
	}
	tests := []struct {
		name    string
		mod     func(*Spec)
		wantErr string // empty: valid
	}{
		{"onramp, rke2 and helm all inherited", func(s *Spec) {
			s.RKE2 = &RKE2Spec{ImageMode: ImageModeAllInOne}
			s.Helm = &HelmSpec{}
		}, ""},
		{"rke2 version needed without onramp", func(s *Spec) {
			s.Onramp = nil
			s.RKE2 = &RKE2Spec{ImageMode: ImageModeAllInOne}
		}, "rke2.version is required"},
		{"helm version needed without onramp", func(s *Spec) {
			s.Onramp = nil
			s.Helm = &HelmSpec{}
		}, "helm.version is required"},
		{"rke2 reason without version", func(s *Spec) {
			s.RKE2 = &RKE2Spec{ImageMode: ImageModeAllInOne, OverrideReason: "x"}
		}, "rke2.override_reason"},
		{"helm reason without version", func(s *Spec) {
			s.Helm = &HelmSpec{OverrideReason: "x"}
		}, "helm.override_reason"},
		{"onramp reason without value", func(s *Spec) {
			s.Onramp.OverrideReason = "x"
		}, "onramp.override_reason"},
		{"onramp ref required without aether_ops", func(s *Spec) {
			s.AetherOps = nil
			s.Onramp = &OnrampSpec{Repo: "https://example.com/onramp.git"}
		}, "no aether_ops section"},
		{"onramp explicit without aether_ops", func(s *Spec) {
			s.AetherOps = nil
			s.Onramp = &OnrampSpec{Repo: "https://example.com/onramp.git", Ref: "abc1234"}
		}, ""},
		{"chart ref_from valid", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("vars/main.yml", "core.helm.chart_version", "v{value}")}}
		}, ""},
		{"chart ref_from needs onramp", func(s *Spec) {
			s.Onramp = nil
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("vars/main.yml", "a.b", "")}}
		}, "requires an onramp section"},
		{"chart ref_from file must stay inside repo", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("../x.yml", "a", "")}}
		}, "inside the OnRamp repo"},
		{"chart ref_from absolute file", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("/etc/x.yml", "a", "")}}
		}, "inside the OnRamp repo"},
		{"chart ref_from empty key segment", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("vars/main.yml", "a..b", "")}}
		}, "empty segment"},
		{"chart ref_from format without placeholder", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("vars/main.yml", "a", "v1")}}
		}, "{value}"},
		{"chart reason without ref_from", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", Ref: "v1", OverrideReason: "x"}}
		}, "only meaningful with ref_from"},
		{"chart reason without ref", func(s *Spec) {
			s.HelmCharts = []HelmChartsSpec{{Name: "c", Repo: "r", RefFrom: ref("vars/main.yml", "a", ""), OverrideReason: "x"}}
		}, "needs the overriding ref"},
		{"onramp components valid", func(s *Spec) {
			s.Images = &ImagesSpec{AutoExtract: true, OnrampComponents: []string{"common", "ocudu"}}
		}, ""},
		{"onramp components need auto_extract", func(s *Spec) {
			s.Images = &ImagesSpec{List: []string{"a/b:1"}, OnrampComponents: []string{"ocudu"}}
		}, "auto_extract"},
		{"onramp components need onramp", func(s *Spec) {
			s.Onramp = nil
			s.Images = &ImagesSpec{AutoExtract: true, OnrampComponents: []string{"ocudu"}}
		}, "requires an onramp section"},
		{"onramp component must be a dir name", func(s *Spec) {
			s.Images = &ImagesSpec{AutoExtract: true, OnrampComponents: []string{"../ocudu"}}
		}, "directory name"},
		{"onramp component duplicate", func(s *Spec) {
			s.Images = &ImagesSpec{AutoExtract: true, OnrampComponents: []string{"ocudu", "ocudu"}}
		}, "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := inheritingSpec()
			tt.mod(s)
			err := ValidateSpec(s)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateSpecManifests(t *testing.T) {
	good := func() ManifestSpec {
		return ManifestSpec{
			Name:        "local-path-storage",
			URL:         "https://example.com/{version}/x.yaml",
			VersionFrom: &OnrampValueRef{OnrampFile: "deps/5gc/roles/core/defaults/main.yml", Key: "core.mongodb.operator.lpp.version"},
			ImageTags:   []ImageTagSpec{{Image: "busybox", Tag: "1.37", OverrideReason: "untagged upstream"}},
		}
	}
	tests := []struct {
		name    string
		mod     func(*Spec, *ManifestSpec)
		wantErr string
	}{
		{"valid", func(*Spec, *ManifestSpec) {}, ""},
		{"explicit version without onramp source", func(s *Spec, m *ManifestSpec) { m.VersionFrom, m.Version = nil, "v1" }, ""},
		{"no version at all", func(s *Spec, m *ManifestSpec) { m.VersionFrom = nil }, "needs version or version_from"},
		{"bad name", func(s *Spec, m *ManifestSpec) { m.Name = "../x" }, "simple file name"},
		{"http url", func(s *Spec, m *ManifestSpec) { m.URL = "http://example.com/{version}" }, "https://"},
		{"url without placeholder", func(s *Spec, m *ManifestSpec) { m.URL = "https://example.com/x.yaml" }, "{version}"},
		{"version_from needs onramp", func(s *Spec, m *ManifestSpec) { s.Onramp = nil }, "requires an onramp section"},
		{"reason without version", func(s *Spec, m *ManifestSpec) { m.OverrideReason = "x" }, "needs the overriding version"},
		{"reason without version_from", func(s *Spec, m *ManifestSpec) {
			m.VersionFrom, m.Version, m.OverrideReason = nil, "v1", "x"
		}, "only meaningful with version_from"},
		{"image tag without reason", func(s *Spec, m *ManifestSpec) { m.ImageTags[0].OverrideReason = "" }, "override_reason is required"},
		{"image tag not bare", func(s *Spec, m *ManifestSpec) { m.ImageTags[0].Tag = "busybox:1.37" }, "bare tag"},
		{"image tag duplicate", func(s *Spec, m *ManifestSpec) { m.ImageTags = append(m.ImageTags, m.ImageTags[0]) }, "duplicated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := inheritingSpec()
			m := good()
			tt.mod(s, &m)
			s.Manifests = []ManifestSpec{m}
			err := ValidateSpec(s)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}

	s := inheritingSpec()
	s.Manifests = []ManifestSpec{good(), good()}
	if err := ValidateSpec(s); err == nil || !strings.Contains(err.Error(), "duplicated") {
		t.Errorf("duplicate manifest names: %v", err)
	}
	if got := good().RenderURL("v0.0.24"); got != "https://example.com/v0.0.24/x.yaml" {
		t.Errorf("RenderURL = %q", got)
	}
}
