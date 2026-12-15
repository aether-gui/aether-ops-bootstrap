package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

// SchemaVersion is the current manifest schema version.
// The launcher refuses to process manifests with unrecognized schema versions.
//
// Bumped to 2 when the deb install pipeline switched from `dpkg -i` over a
// curated set to `apt-get install` against a self-contained file:// apt
// repository shipped under apt-repo/. v1 launchers cannot consume v2
// bundles (the new component layout breaks dpkg paths) and v2 launchers
// cannot consume v1 bundles (no AptRepoEntry, no apt-repo/), so the
// schema check at Read() is the explicit failure point. Pair-shipping
// (one git tag → one launcher + one bundle) makes that acceptable.
//
// Bumped to 3 when the local-path-provisioner manifest moved from the
// templates/operators/local-path-storage.yaml template to a fetched
// manifests/<name>.yaml entry in Components.Manifests. A v2 launcher
// reading a v3 bundle finds no template, and a v3 launcher reading a v2
// bundle finds no manifests entry; either pairing would skip the
// StorageClass install and leave MongoDB without storage. The schema
// check turns that silent skip into a load-time failure.
const SchemaVersion = 3

// Manifest is the top-level bundle manifest structure.
// It is the contract between the launcher and the bundle: the launcher reads it
// to discover what components are present and where they live in the archive.
type Manifest struct {
	SchemaVersion int           `json:"schema_version"`
	BundleVersion string        `json:"bundle_version"`
	BundleSHA256  string        `json:"bundle_sha256"`
	BuildInfo     BuildInfo     `json:"build_info"`
	Components    ComponentList `json:"components"`
	// Pins records where each version pin in the bundle came from. It
	// is informational: the launcher installs from Components and does
	// not read Pins. Empty on bundles built before the field existed.
	Pins []PinRecord `json:"pins,omitempty"`
}

// Pin origins recorded in PinRecord.Origin.
const (
	// PinInherited marks a value taken from a lower layer (the
	// aether-ops release or the OnRamp tree it pins).
	PinInherited = "inherited"
	// PinOverride marks a value the bundle spec sets in place of, or in
	// the absence of, a lower layer's pin. Reason is always set.
	PinOverride = "override"
	// PinSpec marks a value the bundle spec adds itself, with no lower
	// layer that could pin it.
	PinSpec = "spec"
)

// PinRecord documents the provenance of one version pin.
//
// Name identifies the pinned item in spec terms, e.g. "onramp.ref",
// "rke2.version", "helm_charts[sdcore-helm-charts].ref" or
// "images[docker.io/aetherproject/ocudu:rel-1.1.0]". From names the
// lower-layer source consulted, e.g. "aether-ops v1.0.7 versions.json
// onramp.ref" or "onramp vars/main.yml k8s.rke2.version". For
// overrides, Inherited holds the value the lower layer stated (empty
// when it stated none) and Reason the justification declared in the
// spec.
type PinRecord struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Origin    string `json:"origin"`
	From      string `json:"from,omitempty"`
	Inherited string `json:"inherited,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// BuildInfo records how and when the bundle was built.
// These fields are informational and excluded from the bundle hash.
type BuildInfo struct {
	GoVersion string `json:"go_version"`
	GitSHA    string `json:"git_sha"`
	Builder   string `json:"builder"`
	Timestamp string `json:"timestamp"`
}

// ComponentList groups all component entries in the manifest.
type ComponentList struct {
	Debs       []DebEntry        `json:"debs,omitempty"`
	AptRepo    *AptRepoEntry     `json:"apt_repo,omitempty"`
	RKE2       *RKE2Entry        `json:"rke2,omitempty"`
	Helm       *HelmEntry        `json:"helm,omitempty"`
	Wheelhouse *WheelhouseEntry  `json:"wheelhouse,omitempty"`
	AetherOps  *AetherOpsEntry   `json:"aether_ops,omitempty"`
	Onramp     *OnrampEntry      `json:"onramp,omitempty"`
	HelmCharts []HelmChartsEntry `json:"helm_charts,omitempty"`
	Manifests  []ManifestEntry   `json:"manifests,omitempty"`
	Images     *ImagesEntry      `json:"images,omitempty"`
	Templates  *TemplatesEntry   `json:"templates,omitempty"`
}

// DebEntry describes a vendored .deb package in the bundle. Filename
// is the path relative to the bundle root, e.g.
// "apt-repo/pool/noble/amd64/git_2.43.0-1ubuntu7_amd64.deb".
type DebEntry struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Arch     string `json:"arch"`
	Suite    string `json:"suite"`
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
}

// AptRepoEntry describes the local file:// apt repository the bundle
// ships under apt-repo/. The on-host installer drops a sources.list
// entry pointing at <extractDir>/apt-repo and runs `apt-get install`
// for TopLevel — apt walks the closure (Depends, Conflicts, Breaks)
// against the bundled metadata and resolves cleanly, mirroring the
// behaviour of an online `apt install` on a networked host.
type AptRepoEntry struct {
	// Path is the bundle-relative directory containing the apt repo
	// (always "apt-repo" today). The sources.list entry the launcher
	// writes is `deb [trusted=yes] file://<extractDir>/<Path> <Codenames[0]> main`.
	Path string `json:"path"`
	// Codenames is the set of suite codenames the repo's dists/ tree
	// declares. v1 supports a single codename per bundle; the field
	// is a slice so multi-codename support is a layout-only future
	// change.
	Codenames []string `json:"codenames"`
	// TopLevel is the list of package names the launcher passes to
	// `apt-get install`. Apt walks the closure from there; the
	// resolver populated the bundle with everything needed to
	// satisfy that closure.
	TopLevel []string `json:"top_level"`
}

// RKE2Entry describes the RKE2 artifacts in the bundle.
type RKE2Entry struct {
	Version   string         `json:"version"`
	Variants  []string       `json:"variants"`
	ImageMode string         `json:"image_mode"`
	Artifacts []RKE2Artifact `json:"artifacts"`
}

// RKE2Artifact is a single RKE2 file in the bundle. The Type field tells
// the launcher what to do with it:
//   - "binary"   → extract to /usr/local (or /opt/rke2)
//   - "images"   → copy to /var/lib/rancher/rke2/agent/images/
//   - "checksum" → used for verification, kept for audit trail
type RKE2Artifact struct {
	Type   string `json:"type"`
	Arch   string `json:"arch"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// AetherOpsEntry describes the aether-ops binary and config in the bundle.
//
// Source records how the bundled binary was acquired (release download,
// source build, or local file). Empty on bundles built before the field
// was introduced; consumers must treat nil as "unknown" rather than a
// specific acquisition mode.
type AetherOpsEntry struct {
	Version        string           `json:"version"`
	Source         *AetherOpsSource `json:"source,omitempty"`
	Files          []BundleFile     `json:"files"`
	OnrampUser     string           `json:"onramp_user,omitempty"`
	OnrampPassword string           `json:"onramp_password,omitempty"`
}

// AetherOpsSource captures the provenance of the bundled aether-ops
// binary. Mode is the discriminator and is one of:
//
//   - "release" — downloaded from a GitHub release. Repo + Ref identify
//     the tag.
//   - "source"  — built from source. Repo + Ref + ResolvedSHA identify
//     the commit; FrontendRef records the embedded frontend pin.
//   - "local"   — copied from a local tarball. LocalPath records the
//     spec-relative source path.
type AetherOpsSource struct {
	Mode        string `json:"mode"`
	Repo        string `json:"repo,omitempty"`
	Ref         string `json:"ref,omitempty"`
	ResolvedSHA string `json:"resolved_sha,omitempty"`
	FrontendRef string `json:"frontend_ref,omitempty"`
	LocalPath   string `json:"local_path,omitempty"`
}

// HelmEntry describes the Helm binary in the bundle.
type HelmEntry struct {
	Version string       `json:"version"`
	Files   []BundleFile `json:"files"`
}

// WheelhouseEntry describes bundled Python wheels plus the normalized
// requirement set they were built from.
type WheelhouseEntry struct {
	Requirements []string     `json:"requirements,omitempty"`
	Files        []BundleFile `json:"files,omitempty"`
}

// OnrampEntry describes the aether-onramp repository bundled as an offline
// payload. The repo is stored as a flat file tree under Path inside the
// bundle. ResolvedSHA is the commit the builder checked out so installs
// are reproducible even when the source Ref is a mutable branch.
//
// TreeSHA256 captures the actual on-disk state shipped, including any
// build-time or tool-applied patches, so consumers can detect content
// drift even when ResolvedSHA is unchanged. Empty on bundles built
// before this field was introduced; consumers must treat empty as
// "unknown" rather than "no patches".
type OnrampEntry struct {
	Repo        string        `json:"repo"`
	Ref         string        `json:"ref,omitempty"`
	ResolvedSHA string        `json:"resolved_sha"`
	TreeSHA256  string        `json:"tree_sha256,omitempty"`
	Path        string        `json:"path"` // directory inside the bundle (e.g. "onramp/aether-onramp")
	Files       []BundleFile  `json:"files,omitempty"`
	Patches     []PatchRecord `json:"patches,omitempty"`
}

// PatchRecord describes a single modification applied to a bundled file
// tree. The record is appended chronologically; readers should not assume
// any particular ordering beyond append-order.
//
// Kind is one of:
//
//   - "builtin"    — adaptation applied by build-bundle as part of the
//     offline bring-up contract (e.g. flipping airgap flags).
//   - "user"       — patch declared in the build spec under
//     onramp.patches[].
//   - "post-build" — patch applied to an existing bundle by
//     patch-bundle.
type PatchRecord struct {
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	Applier   string `json:"applier"`
	Source    string `json:"source,omitempty"`
	Timestamp string `json:"timestamp"`
	SHA256    string `json:"sha256,omitempty"`
}

// HelmChartsEntry describes a single bundled helm-charts repository.
//
// See OnrampEntry.TreeSHA256 for semantics; the same field on a chart
// entry covers post-clone dependency resolution and any user patches.
type HelmChartsEntry struct {
	Name        string       `json:"name"`
	Repo        string       `json:"repo"`
	Ref         string       `json:"ref,omitempty"`
	ResolvedSHA string       `json:"resolved_sha"`
	TreeSHA256  string       `json:"tree_sha256,omitempty"`
	Path        string       `json:"path"` // directory inside the bundle (e.g. "helm-charts/sdcore-helm-charts")
	Files       []BundleFile `json:"files,omitempty"`
}

// ManifestEntry describes a Kubernetes manifest fetched at build time and
// shipped in the bundle. Path is bundle-relative (e.g.
// "manifests/local-path-storage.yaml"); SHA256 covers the shipped file,
// after any image tag rewrites. UpstreamSHA256 is the hash of the file as
// fetched from URL. Images lists the fully qualified image references the
// shipped manifest uses.
type ManifestEntry struct {
	Name           string   `json:"name"`
	URL            string   `json:"url"`
	Version        string   `json:"version"`
	Path           string   `json:"path"`
	SHA256         string   `json:"sha256"`
	UpstreamSHA256 string   `json:"upstream_sha256"`
	Size           int64    `json:"size"`
	Images         []string `json:"images,omitempty"`
}

// ManifestByName returns the bundled manifest with the given name, or nil.
func (c ComponentList) ManifestByName(name string) *ManifestEntry {
	for i := range c.Manifests {
		if c.Manifests[i].Name == name {
			return &c.Manifests[i]
		}
	}
	return nil
}

// ImagesEntry describes the container images staged in the bundle for
// RKE2's airgap image loader.
type ImagesEntry struct {
	Images []ImageArtifact `json:"images"`
}

// ImageArtifact is one container image saved as an OCI tarball.
type ImageArtifact struct {
	Ref    string            `json:"ref"`    // fully qualified image reference
	Digest string            `json:"digest"` // sha256:... descriptor digest (registry digest for pulled images, tarball digest for source-built)
	Path   string            `json:"path"`   // bundle-relative tarball path (e.g. "images/ghcr.io_omec-project_amf_rel-1.8.0.tar")
	SHA256 string            `json:"sha256"` // hash of the saved tarball
	Size   int64             `json:"size"`
	Source *ImageBuildSource `json:"source,omitempty"` // non-nil when built from source rather than pulled
}

// ImageBuildSource records the provenance of an image that was built from
// source rather than pulled from a container registry.
type ImageBuildSource struct {
	Repo        string `json:"repo"`         // git clone URL
	Ref         string `json:"ref"`          // requested branch/tag/SHA
	ResolvedSHA string `json:"resolved_sha"` // actual commit that was checked out
	BuiltAt     string `json:"built_at"`     // RFC 3339 build timestamp
}

// TemplatesEntry describes bundled configuration templates.
type TemplatesEntry struct {
	Files []BundleFile `json:"files"`
}

// BundleFile is a single file entry with its path, hash, and size.
type BundleFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ComputeTreeSHA256 returns a stable hash that summarizes a set of
// BundleFile entries — `sha256("<path> <sha>\n" * sortedByPath)`.
// Two trees with identical (path, sha256) pairs hash to the same
// digest regardless of input order. Returns the empty string when
// files is empty so callers can use the result directly as a
// JSON-omitempty field.
func ComputeTreeSHA256(files []BundleFile) string {
	if len(files) == 0 {
		return ""
	}
	sorted := make([]BundleFile, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	h := sha256.New()
	for _, f := range sorted {
		fmt.Fprintf(h, "%s %s\n", f.Path, f.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ErrManifestSchema is returned when a manifest has an unrecognized schema version.
type ErrManifestSchema struct {
	Got  int
	Want int
}

func (e *ErrManifestSchema) Error() string {
	return fmt.Sprintf("unsupported manifest schema version %d (expected %d)", e.Got, e.Want)
}

// Read loads a manifest from a JSON file at the given path.
// Returns an error if the schema version is unrecognized.
func Read(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading manifest %s: %w", path, err)
	}

	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parsing manifest %s: %w", path, err)
	}
	return m, nil
}

// Parse decodes a manifest from raw JSON bytes and validates the schema
// version. Used by Read and by consumers that obtain manifest bytes from
// non-filesystem sources (e.g. a streaming tar reader).
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.SchemaVersion != SchemaVersion {
		return nil, &ErrManifestSchema{Got: m.SchemaVersion, Want: SchemaVersion}
	}
	return &m, nil
}

// Write serializes a manifest to a JSON file at the given path.
func Write(path string, m *Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling manifest: %w", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("writing manifest %s: %w", path, err)
	}

	return nil
}
