package bundle

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

var validUnixUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

// validOnrampComponent matches a single directory name under OnRamp's deps/.
var validOnrampComponent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// DefaultRKE2Source is the base URL for RKE2 release artifacts.
const DefaultRKE2Source = "https://github.com/rancher/rke2/releases/download"

// Default GitHub repositories for aether-ops.
const DefaultAetherOpsRepo = "aether-gui/aether-ops"

// Valid image modes for RKE2 artifact packaging.
const (
	ImageModeAllInOne    = "all-in-one"
	ImageModeCoreVariant = "core+variant"
)

// Known Ubuntu suite codenames. The release pocket plus the
// updates/security pockets so a bundle can resolve transitive deps
// against current point-release versions instead of frozen GA.
var knownSuites = map[string]bool{
	"jammy":           true, // 22.04
	"jammy-updates":   true,
	"jammy-security":  true,
	"noble":           true, // 24.04
	"noble-updates":   true,
	"noble-security":  true,
	"plucky":          true, // 25.04
	"plucky-updates":  true,
	"plucky-security": true,
}

// Known architectures.
var knownArchitectures = map[string]bool{
	"amd64": true,
}

// Spec is the top-level structure of bundle.yaml — the human-edited input
// that drives the bundle builder.
type Spec struct {
	SchemaVersion int              `yaml:"schema_version"`
	BundleVersion string           `yaml:"bundle_version"`
	Ubuntu        UbuntuSpec       `yaml:"ubuntu"`
	AptSources    []AptSourceSpec  `yaml:"apt_sources,omitempty"`
	Debs          []DebSpec        `yaml:"debs"`
	RKE2          *RKE2Spec        `yaml:"rke2,omitempty"`
	Helm          *HelmSpec        `yaml:"helm,omitempty"`
	AetherOps     *AetherOpsSpec   `yaml:"aether_ops,omitempty"`
	Onramp        *OnrampSpec      `yaml:"onramp,omitempty"`
	HelmCharts    []HelmChartsSpec `yaml:"helm_charts,omitempty"`
	Manifests     []ManifestSpec   `yaml:"manifests,omitempty"`
	Images        *ImagesSpec      `yaml:"images,omitempty"`
	TemplatesDir  string           `yaml:"templates_dir"`
}

// DefaultUbuntuMirror is the default Ubuntu archive URL.
const DefaultUbuntuMirror = "https://archive.ubuntu.com/ubuntu"

// UbuntuSpec declares which Ubuntu suites and architectures to target.
// The builder resolves dependencies per (suite, arch) pair.
type UbuntuSpec struct {
	Suites        []string `yaml:"suites"`
	Architectures []string `yaml:"architectures"`
	Mirror        string   `yaml:"mirror,omitempty"` // Ubuntu archive URL, defaults to archive.ubuntu.com
}

// DebSpec declares a top-level .deb package to include. The builder
// resolves transitive dependencies automatically.
type DebSpec struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version,omitempty"` // optional constraint: ">=2.14", "=1.2.3-1"
}

// AptSourceSpec declares an additional APT repository beyond the default
// Ubuntu archive. Packages discovered from downstream automation can be
// resolved from these repositories at bundle-build time.
type AptSourceSpec struct {
	Name          string   `yaml:"name"`
	URL           string   `yaml:"url"`
	Components    []string `yaml:"components"`
	Suites        []string `yaml:"suites,omitempty"`
	Architectures []string `yaml:"architectures,omitempty"`
	KeyURL        string   `yaml:"key_url,omitempty"`
}

// RKE2Spec declares the RKE2 version and artifact configuration.
//
// Version is inherited from OnRamp's vars/main.yml (k8s.rke2.version)
// when omitted. Setting a different value is an override and requires
// OverrideReason.
type RKE2Spec struct {
	Version        string   `yaml:"version,omitempty"`
	OverrideReason string   `yaml:"override_reason,omitempty"`
	Variants       []string `yaml:"variants"`
	ImageMode      string   `yaml:"image_mode,omitempty"` // "all-in-one" (default) or "core+variant"
	Source         string   `yaml:"source,omitempty"`     // base URL, defaults to GitHub releases
}

// HelmSpec declares the Helm version to include in the bundle.
//
// Version is inherited from OnRamp's vars/main.yml (k8s.helm.version)
// when omitted; an empty mapping (`helm: {}`) bundles the inherited
// version. Setting a different value is an override and requires
// OverrideReason.
type HelmSpec struct {
	Version        string `yaml:"version,omitempty"`
	OverrideReason string `yaml:"override_reason,omitempty"`
}

// OnrampSpec declares the aether-onramp repository to bundle for airgap deployments.
// The builder clones the repo at build time, resolves Ref to a commit SHA, and
// stores the working tree inside the bundle. The launcher extracts it to
// /var/lib/aether-ops/aether-onramp on install.
//
// Repo and Ref are inherited from the bundled aether-ops release's
// versions.json when omitted. Setting either to a value that differs
// from the inherited one is an override and requires OverrideReason.
// A bundle without an aether_ops section has nothing to inherit from
// and must set both.
type OnrampSpec struct {
	Repo              string      `yaml:"repo,omitempty"`               // git URL; inherited from aether-ops when omitted
	Ref               string      `yaml:"ref,omitempty"`                // branch, tag, or SHA; inherited from aether-ops when omitted
	OverrideReason    string      `yaml:"override_reason,omitempty"`    // required when repo/ref override the inherited pin
	RecurseSubmodules bool        `yaml:"recurse_submodules,omitempty"` // clone with --recurse-submodules
	Patches           []FilePatch `yaml:"patches,omitempty"`            // user file overrides applied after the built-in adaptations
	DebsExclude       []string    `yaml:"debs_exclude,omitempty"`       // discovered apt packages to skip bundling (pre-installed on target)
}

// FilePatch declares a single file in a cloned tree to override at
// build time, before the tree is hashed into the manifest. Exactly one
// of Source or Content must be set. Target is slash-separated and
// rooted at the cloned tree (i.e. the onramp repo root); it must not
// contain ".." segments or absolute paths.
//
// FilePatch is also the wire schema for the standalone patch-bundle
// tool's --patches FILE input, so the same struct backs both code paths.
type FilePatch struct {
	Target   string  `yaml:"target"`
	Source   string  `yaml:"source,omitempty"`
	Content  string  `yaml:"content,omitempty"`
	FileMode *uint32 `yaml:"file_mode,omitempty"`
}

// HelmChartsSpec declares a helm chart repository to bundle. Multiple entries
// are supported so bundles can ship several chart sets (e.g. sdcore + ran).
//
// When RefFrom is set, the chart's ref is inherited from the named value
// in the bundled OnRamp tree. Setting Ref as well is an override when it
// differs from the inherited ref, and requires OverrideReason. An empty
// OnRamp value means OnRamp does not pin the chart; Ref and
// OverrideReason are then both required.
type HelmChartsSpec struct {
	Name           string          `yaml:"name"`                      // short identifier used as the extraction dir name
	Repo           string          `yaml:"repo"`                      // git URL (required)
	Ref            string          `yaml:"ref,omitempty"`             // branch, tag, or SHA; defaults to remote HEAD
	RefFrom        *OnrampValueRef `yaml:"ref_from,omitempty"`        // OnRamp value the ref is inherited from
	OverrideReason string          `yaml:"override_reason,omitempty"` // required when Ref overrides RefFrom
}

// ManifestSpec declares a Kubernetes manifest fetched from a URL at build
// time and shipped in the bundle, for manifests OnRamp applies from the
// internet when online.
//
// URL contains the placeholder "{version}", replaced with the resolved
// version. The version is inherited from the OnRamp value VersionFrom
// names; setting Version as well is an override when it differs and
// requires OverrideReason.
//
// Every image reference in the fetched manifest must carry a tag or
// digest so it can be bundled. ImageTags pins untagged references; each
// entry is an override of the upstream manifest and needs a reason.
type ManifestSpec struct {
	Name           string          `yaml:"name"`                      // identifier; bundled as manifests/<name>.yaml
	URL            string          `yaml:"url"`                       // https URL containing {version}
	Version        string          `yaml:"version,omitempty"`         // overrides the inherited version
	VersionFrom    *OnrampValueRef `yaml:"version_from,omitempty"`    // OnRamp value the version is inherited from
	OverrideReason string          `yaml:"override_reason,omitempty"` // required when Version overrides VersionFrom
	ImageTags      []ImageTagSpec  `yaml:"image_tags,omitempty"`      // tags for untagged image references
}

// ImageTagSpec pins an untagged image reference in a fetched manifest.
// Image is the reference as written in the manifest (e.g. "busybox");
// the staged manifest is rewritten to Image:Tag.
type ImageTagSpec struct {
	Image          string `yaml:"image"`
	Tag            string `yaml:"tag"`
	OverrideReason string `yaml:"override_reason"`
}

// ManifestVersionPlaceholder is the token ManifestSpec.URL replaces with
// the resolved version.
const ManifestVersionPlaceholder = "{version}"

// RenderURL returns URL with the version substituted.
func (m ManifestSpec) RenderURL(version string) string {
	return strings.ReplaceAll(m.URL, ManifestVersionPlaceholder, version)
}

// OnrampValueRef names a scalar value inside the bundled OnRamp tree and
// how to turn it into a git ref. File is relative to the OnRamp repo
// root; Key is a dotted mapping path (e.g. "core.helm.chart_version").
// Format is a template in which "{value}" is replaced with the OnRamp
// value (e.g. "v{value}" for repos that tag releases with a "v" prefix);
// it defaults to "{value}".
type OnrampValueRef struct {
	OnrampFile string `yaml:"onramp_file"`
	Key        string `yaml:"key"`
	Format     string `yaml:"format,omitempty"`
}

// FormatValuePlaceholder is the token OnrampValueRef.Format replaces with
// the OnRamp value.
const FormatValuePlaceholder = "{value}"

// Apply renders value through Format.
func (r OnrampValueRef) Apply(value string) string {
	format := r.Format
	if format == "" {
		format = FormatValuePlaceholder
	}
	return strings.ReplaceAll(format, FormatValuePlaceholder, value)
}

// KeyPath splits Key into its mapping segments.
func (r OnrampValueRef) KeyPath() []string {
	return strings.Split(r.Key, ".")
}

// String describes the reference for logs and manifest records.
func (r OnrampValueRef) String() string {
	return fmt.Sprintf("onramp %s %s", r.OnrampFile, r.Key)
}

// ImagesSpec controls which container images the builder pulls and stages
// alongside RKE2's own airgap images. Auto-extraction scans cloned helm chart
// directories for image references; disable it to pin an explicit list.
type ImagesSpec struct {
	// AutoExtract enables scanning of cloned helm charts' values.yaml files to
	// discover image references. When true, the builder unions the extracted
	// set with Extra. When false, only List is used.
	AutoExtract bool `yaml:"auto_extract,omitempty"`

	// BuildRef is the default git ref used when building images from source.
	// Individual entries in Sources can override this. When empty and Sources
	// is set, defaults to "main".
	BuildRef string `yaml:"build_ref,omitempty"`

	// Sources maps image names to source repositories. When a resolved image
	// ref's name (the segment between the last "/" and the ":" tag) matches
	// a key here, the builder clones the repo and runs docker build instead
	// of pulling from a registry. When empty, all images are pulled.
	Sources map[string]ImageSourceSpec `yaml:"sources,omitempty"`

	// OnrampComponents selects the OnRamp components (directories under
	// deps/ in the OnRamp repo, e.g. "ocudu", "gnbsim") whose container
	// images are added to the auto-extracted set. The builder reads image
	// references from each component's role defaults/vars and from the
	// component's section of vars/main*.yml. Requires AutoExtract.
	OnrampComponents []string `yaml:"onramp_components,omitempty"`

	// Extra is appended to the auto-extracted set when AutoExtract is true.
	// Used for standalone images that are not referenced by any bundled chart.
	Extra []string `yaml:"extra,omitempty"`

	// List is the explicit image set used when AutoExtract is false. When
	// AutoExtract is false and images are needed, List must be non-empty.
	List []string `yaml:"list,omitempty"`

	// Exclude removes image references from the resolved set. Useful for
	// dropping images that auto-extraction discovers but cannot be pulled —
	// for example, quay.io images still using legacy Docker v1 manifests.
	// Entries are matched as exact strings against the post-resolution set.
	Exclude []string `yaml:"exclude,omitempty"`
}

// ImageSourceSpec declares a source repository for building a container
// image locally instead of pulling from a registry.
type ImageSourceSpec struct {
	Repo    string `yaml:"repo"`              // git clone URL (required; https:// or ssh:// or git@)
	Ref     string `yaml:"ref,omitempty"`     // branch or tag; overrides ImagesSpec.BuildRef
	Context string `yaml:"context,omitempty"` // build context subdirectory relative to repo root (default ".")
	Target  string `yaml:"target,omitempty"`  // --target for multi-stage Dockerfile builds
}

// AetherOpsSpec declares how to acquire the aether-ops binary.
// Three acquisition modes:
//   - Download: version set, no ref/source → download from GitHub releases
//   - Source build: ref set → clone repo at ref, build from source
//   - Local: source set → use a local pre-built binary or release archive
type AetherOpsSpec struct {
	Version     string `yaml:"version"`                // required: version string (used for ldflags and release URL)
	Source      string `yaml:"source,omitempty"`       // local path to pre-built binary or release tar.gz
	Ref         string `yaml:"ref,omitempty"`          // git ref (tag/branch/SHA) → build from source
	FrontendRef string `yaml:"frontend_ref,omitempty"` // override frontend submodule ref (source build only)
	Repo        string `yaml:"repo,omitempty"`         // GitHub owner/name, default: aether-gui/aether-ops
	// OnrampUser is the OS user that Ansible SSHes into to run onramp
	// playbooks. Default: "aether". It is distinct from the daemon's
	// service account ("aether-ops"), which has no login shell.
	OnrampUser string `yaml:"onramp_user,omitempty"`
	// OnrampPassword is the optional, strongly-discouraged spec-level
	// password for the onramp user. Prefer --onramp-password on the
	// installer CLI or the AETHER_ONRAMP_PASSWORD env var. If no source
	// is provided the installer generates and logs a random password.
	// Do NOT commit this field to checked-in specs.
	OnrampPassword string `yaml:"onramp_password,omitempty"`
}

// ParseSpec reads and parses a bundle.yaml file.
func ParseSpec(path string) (*Spec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading spec %s: %w", path, err)
	}

	var s Spec
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing spec %s: %w", path, err)
	}

	applySpecDefaults(&s)
	return &s, nil
}

// applySpecDefaults fills in default values for optional fields.
func applySpecDefaults(s *Spec) {
	if s.Ubuntu.Mirror == "" {
		s.Ubuntu.Mirror = DefaultUbuntuMirror
	}
	s.Ubuntu.Mirror = strings.TrimRight(s.Ubuntu.Mirror, "/")
	if s.RKE2 != nil {
		if s.RKE2.ImageMode == "" {
			s.RKE2.ImageMode = ImageModeAllInOne
		}
		if s.RKE2.Source == "" {
			s.RKE2.Source = DefaultRKE2Source
		}
	}
	if s.AetherOps != nil {
		if s.AetherOps.Repo == "" {
			s.AetherOps.Repo = DefaultAetherOpsRepo
		}
		if s.AetherOps.OnrampUser == "" {
			s.AetherOps.OnrampUser = "aether"
		}
		// OnrampPassword is intentionally NOT defaulted here: if the
		// spec does not set it, the installer resolves it at runtime
		// from --onramp-password, AETHER_ONRAMP_PASSWORD, or a freshly
		// generated random string.
	}
}

// ValidateSpec checks a parsed spec for structural correctness.
func ValidateSpec(s *Spec) error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported spec schema_version %d (expected %d)", s.SchemaVersion, SchemaVersion)
	}

	if s.BundleVersion == "" {
		return fmt.Errorf("bundle_version is required")
	}

	if len(s.Ubuntu.Suites) == 0 {
		return fmt.Errorf("ubuntu.suites must contain at least one suite")
	}
	for _, suite := range s.Ubuntu.Suites {
		if !knownSuites[suite] {
			return fmt.Errorf("unrecognized ubuntu suite %q (known: %s)", suite, joinKeys(knownSuites))
		}
	}

	if len(s.Ubuntu.Architectures) == 0 {
		return fmt.Errorf("ubuntu.architectures must contain at least one architecture")
	}
	for _, arch := range s.Ubuntu.Architectures {
		if !knownArchitectures[arch] {
			return fmt.Errorf("unrecognized architecture %q (known: %s)", arch, joinKeys(knownArchitectures))
		}
	}

	for i, d := range s.Debs {
		if d.Name == "" {
			return fmt.Errorf("debs[%d].name is required", i)
		}
	}
	for i, src := range s.AptSources {
		if src.Name == "" {
			return fmt.Errorf("apt_sources[%d].name is required", i)
		}
		if src.URL == "" {
			return fmt.Errorf("apt_sources[%d].url is required", i)
		}
		if len(src.Components) == 0 {
			return fmt.Errorf("apt_sources[%d].components must contain at least one entry", i)
		}
		for _, suite := range src.Suites {
			if !knownSuites[suite] {
				return fmt.Errorf("apt_sources[%d].suites contains unrecognized suite %q", i, suite)
			}
		}
		for _, arch := range src.Architectures {
			if !knownArchitectures[arch] {
				return fmt.Errorf("apt_sources[%d].architectures contains unrecognized arch %q", i, arch)
			}
		}
	}

	if s.RKE2 != nil {
		if s.RKE2.Version == "" && s.Onramp == nil {
			return fmt.Errorf("rke2.version is required when the bundle has no onramp section to inherit it from")
		}
		if s.RKE2.OverrideReason != "" && s.RKE2.Version == "" {
			return fmt.Errorf("rke2.override_reason is set but rke2.version is not; an override needs the overriding version")
		}
		switch s.RKE2.ImageMode {
		case ImageModeAllInOne, ImageModeCoreVariant:
			// valid
		default:
			return fmt.Errorf("rke2.image_mode must be %q or %q, got %q",
				ImageModeAllInOne, ImageModeCoreVariant, s.RKE2.ImageMode)
		}
		if s.RKE2.ImageMode == ImageModeCoreVariant && len(s.RKE2.Variants) == 0 {
			return fmt.Errorf("rke2.variants must be non-empty when image_mode is %q", ImageModeCoreVariant)
		}
	}

	if s.Helm != nil {
		if s.Helm.Version == "" && s.Onramp == nil {
			return fmt.Errorf("helm.version is required when the bundle has no onramp section to inherit it from")
		}
		if s.Helm.OverrideReason != "" && s.Helm.Version == "" {
			return fmt.Errorf("helm.override_reason is set but helm.version is not; an override needs the overriding version")
		}
	}

	if s.TemplatesDir == "" {
		return fmt.Errorf("templates_dir is required")
	}

	if s.AetherOps != nil {
		if s.AetherOps.Version == "" {
			return fmt.Errorf("aether_ops.version is required when aether_ops section is present")
		}
		if s.AetherOps.Ref != "" && s.AetherOps.Source != "" {
			return fmt.Errorf("aether_ops.ref and aether_ops.source are mutually exclusive")
		}
		if s.AetherOps.FrontendRef != "" && s.AetherOps.Ref == "" {
			return fmt.Errorf("aether_ops.frontend_ref requires aether_ops.ref (only meaningful for source builds)")
		}
		if !validUnixUser.MatchString(s.AetherOps.OnrampUser) {
			return fmt.Errorf("aether_ops.onramp_user %q is not a valid Unix username", s.AetherOps.OnrampUser)
		}
	}

	if s.Onramp != nil {
		if s.AetherOps == nil && (s.Onramp.Repo == "" || s.Onramp.Ref == "") {
			return fmt.Errorf("onramp.repo and onramp.ref are required when the bundle has no aether_ops section to inherit them from")
		}
		if s.Onramp.OverrideReason != "" && s.Onramp.Repo == "" && s.Onramp.Ref == "" {
			return fmt.Errorf("onramp.override_reason is set but neither onramp.repo nor onramp.ref is; an override needs the overriding value")
		}
		if err := ValidateFilePatches(s.Onramp.Patches, "onramp.patches"); err != nil {
			return err
		}
	}

	chartNames := map[string]bool{}
	for i, hc := range s.HelmCharts {
		if hc.Name == "" {
			return fmt.Errorf("helm_charts[%d].name is required", i)
		}
		if hc.Repo == "" {
			return fmt.Errorf("helm_charts[%d].repo is required", i)
		}
		if chartNames[hc.Name] {
			return fmt.Errorf("helm_charts[%d].name %q is duplicated", i, hc.Name)
		}
		chartNames[hc.Name] = true
		if hc.RefFrom != nil {
			if err := validateOnrampValueRef(*hc.RefFrom, fmt.Sprintf("helm_charts[%d].ref_from", i)); err != nil {
				return err
			}
			if s.Onramp == nil {
				return fmt.Errorf("helm_charts[%d].ref_from requires an onramp section", i)
			}
		} else if hc.OverrideReason != "" {
			return fmt.Errorf("helm_charts[%d].override_reason is only meaningful with ref_from (there is no inherited ref to override)", i)
		}
		if hc.OverrideReason != "" && hc.Ref == "" {
			return fmt.Errorf("helm_charts[%d].override_reason is set but helm_charts[%d].ref is not; an override needs the overriding ref", i, i)
		}
	}

	manifestNames := map[string]bool{}
	for i, m := range s.Manifests {
		field := fmt.Sprintf("manifests[%d]", i)
		if !validOnrampComponent.MatchString(m.Name) {
			return fmt.Errorf("%s.name %q must be a simple file name", field, m.Name)
		}
		if manifestNames[m.Name] {
			return fmt.Errorf("%s.name %q is duplicated", field, m.Name)
		}
		manifestNames[m.Name] = true
		if !strings.HasPrefix(m.URL, "https://") {
			return fmt.Errorf("%s.url %q must be an https:// URL", field, m.URL)
		}
		if !strings.Contains(m.URL, ManifestVersionPlaceholder) {
			return fmt.Errorf("%s.url %q must contain %s", field, m.URL, ManifestVersionPlaceholder)
		}
		if m.VersionFrom != nil {
			if err := validateOnrampValueRef(*m.VersionFrom, field+".version_from"); err != nil {
				return err
			}
			if s.Onramp == nil {
				return fmt.Errorf("%s.version_from requires an onramp section", field)
			}
		} else {
			if m.Version == "" {
				return fmt.Errorf("%s needs version or version_from", field)
			}
			if m.OverrideReason != "" {
				return fmt.Errorf("%s.override_reason is only meaningful with version_from (there is no inherited version to override)", field)
			}
		}
		if m.OverrideReason != "" && m.Version == "" {
			return fmt.Errorf("%s.override_reason is set but %s.version is not; an override needs the overriding version", field, field)
		}
		seenTags := map[string]bool{}
		for j, t := range m.ImageTags {
			tf := fmt.Sprintf("%s.image_tags[%d]", field, j)
			if t.Image == "" || t.Tag == "" {
				return fmt.Errorf("%s needs image and tag", tf)
			}
			if strings.ContainsAny(t.Tag, ":@/ ") {
				return fmt.Errorf("%s.tag %q must be a bare tag", tf, t.Tag)
			}
			if t.OverrideReason == "" {
				return fmt.Errorf("%s.override_reason is required: a tag the upstream manifest does not state is an override", tf)
			}
			if seenTags[t.Image] {
				return fmt.Errorf("%s.image %q is duplicated", tf, t.Image)
			}
			seenTags[t.Image] = true
		}
	}

	if s.Images != nil {
		if !s.Images.AutoExtract && len(s.Images.Extra) > 0 {
			return fmt.Errorf("images.extra is only meaningful when images.auto_extract is true; use images.list instead")
		}
		if len(s.Images.OnrampComponents) > 0 {
			if !s.Images.AutoExtract {
				return fmt.Errorf("images.onramp_components requires images.auto_extract: true")
			}
			if s.Onramp == nil {
				return fmt.Errorf("images.onramp_components requires an onramp section")
			}
			seen := map[string]bool{}
			for i, c := range s.Images.OnrampComponents {
				if !validOnrampComponent.MatchString(c) {
					return fmt.Errorf("images.onramp_components[%d] %q must be a directory name under the OnRamp deps/ tree", i, c)
				}
				if seen[c] {
					return fmt.Errorf("images.onramp_components contains duplicate %q", c)
				}
				seen[c] = true
			}
		}
		for i, ref := range append(append([]string{}, s.Images.List...), s.Images.Extra...) {
			if strings.TrimSpace(ref) == "" {
				return fmt.Errorf("images entry %d is empty", i)
			}
		}
		sourceKeys := make([]string, 0, len(s.Images.Sources))
		for k := range s.Images.Sources {
			sourceKeys = append(sourceKeys, k)
		}
		sort.Strings(sourceKeys)
		for _, name := range sourceKeys {
			src := s.Images.Sources[name]
			if src.Repo == "" {
				return fmt.Errorf("images.sources[%q].repo is required", name)
			}
			if strings.ContainsAny(name, "/:") {
				return fmt.Errorf("images.sources key %q must be an image name without registry or tag", name)
			}
			if !isAllowedGitURL(src.Repo) {
				return fmt.Errorf("images.sources[%q].repo %q must be an https://, ssh://, or git@ URL", name, src.Repo)
			}
			if strings.HasPrefix(src.Ref, "-") {
				return fmt.Errorf("images.sources[%q].ref must not start with '-'", name)
			}
			if strings.HasPrefix(src.Target, "-") {
				return fmt.Errorf("images.sources[%q].target must not start with '-'", name)
			}
			if src.Context != "" && !filepath.IsLocal(src.Context) {
				return fmt.Errorf("images.sources[%q].context %q must be a relative path within the repo", name, src.Context)
			}
		}
	}

	return nil
}

// validateOnrampValueRef checks that ref names a value inside the OnRamp
// tree: a relative file path that stays within the repo, a dotted key,
// and a format containing the value placeholder.
func validateOnrampValueRef(ref OnrampValueRef, field string) error {
	if ref.OnrampFile == "" {
		return fmt.Errorf("%s.onramp_file is required", field)
	}
	if strings.Contains(ref.OnrampFile, "\\") || !filepath.IsLocal(filepath.FromSlash(ref.OnrampFile)) {
		return fmt.Errorf("%s.onramp_file %q must be a relative path inside the OnRamp repo", field, ref.OnrampFile)
	}
	if ref.Key == "" {
		return fmt.Errorf("%s.key is required", field)
	}
	for _, seg := range ref.KeyPath() {
		if seg == "" {
			return fmt.Errorf("%s.key %q has an empty segment", field, ref.Key)
		}
	}
	if ref.Format != "" && !strings.Contains(ref.Format, FormatValuePlaceholder) {
		return fmt.Errorf("%s.format %q must contain %s", field, ref.Format, FormatValuePlaceholder)
	}
	return nil
}

// ValidateFilePatches checks structural rules common to spec-level
// onramp.patches and the standalone patch-bundle tool's --patches input.
// fieldName is the dotted YAML path used in error messages (e.g.
// "onramp.patches" or "patches" for the standalone tool).
func ValidateFilePatches(patches []FilePatch, fieldName string) error {
	if len(patches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(patches))
	for i, p := range patches {
		if p.Target == "" {
			return fmt.Errorf("%s[%d].target is required", fieldName, i)
		}
		// Reject absolute paths and ".." traversal so a patch can never
		// escape the cloned tree it is rooted at.
		if strings.HasPrefix(p.Target, "/") {
			return fmt.Errorf("%s[%d].target %q must be relative (no leading slash)", fieldName, i, p.Target)
		}
		// Use forward slashes consistently; reject backslashes which
		// would smuggle in path separators on Windows-style paths.
		if strings.Contains(p.Target, "\\") {
			return fmt.Errorf("%s[%d].target %q must use forward slashes", fieldName, i, p.Target)
		}
		if slices.Contains(strings.Split(p.Target, "/"), "..") {
			return fmt.Errorf("%s[%d].target %q must not contain '..' segments", fieldName, i, p.Target)
		}
		hasSource := p.Source != ""
		hasContent := p.Content != ""
		if hasSource == hasContent {
			return fmt.Errorf("%s[%d] requires exactly one of source or content (got source=%v, content=%v)", fieldName, i, hasSource, hasContent)
		}
		if seen[p.Target] {
			return fmt.Errorf("%s contains duplicate target %q", fieldName, p.Target)
		}
		seen[p.Target] = true
	}
	return nil
}

// isAllowedGitURL returns true for git clone URLs that are safe to pass to
// exec. Rejects option-like strings, the ext:: transport, local paths, and
// other exotic forms that could execute arbitrary commands.
func isAllowedGitURL(u string) bool {
	if strings.HasPrefix(u, "-") {
		return false
	}
	if strings.HasPrefix(u, "ext::") {
		return false
	}
	switch {
	case strings.HasPrefix(u, "https://"),
		strings.HasPrefix(u, "ssh://"),
		strings.HasPrefix(u, "git@"):
		return true
	}
	return false
}

func joinKeys(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return strings.Join(keys, ", ")
}
