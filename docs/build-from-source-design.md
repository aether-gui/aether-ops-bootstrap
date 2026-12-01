# Build NF Images from Source

## Problem

The bootstrap bundle currently pulls pre-built NF container images from
`ghcr.io/omec-project/`. Upstream maintainers of SD-Core NFs are slow to
cut tagged releases, so the pinned images often lag behind `main` by weeks
or months. There is no way to build a bundle with the latest NF code
without manually building and pushing images to a registry.

## Goal

Extend `bundle.yaml` and `build-bundle` so the builder can clone NF source
repos, build Docker images locally, and stage the resulting tarballs in the
bundle — all in one step, driven from a single spec file.

## Design

### Spec changes (`bundle.yaml`)

Add two new fields to the `images` section:

```yaml
images:
  auto_extract: true
  build_ref: main              # default git ref for source builds
  sources:                     # NF image → source repo mapping
    5gc-amf:
      repo: https://github.com/omec-project/amf
      # ref: main              — inherited from build_ref unless overridden
      # context: .             — build context subdir, default is repo root
    5gc-smf:
      repo: https://github.com/omec-project/smf
    5gc-nrf:
      repo: https://github.com/omec-project/nrf
    5gc-ausf:
      repo: https://github.com/omec-project/ausf
    5gc-nssf:
      repo: https://github.com/omec-project/nssf
    5gc-pcf:
      repo: https://github.com/omec-project/pcf
    5gc-udm:
      repo: https://github.com/omec-project/udm
    5gc-udr:
      repo: https://github.com/omec-project/udr
    5gc-webui:
      repo: https://github.com/omec-project/webconsole
    metricfunc:
      repo: https://github.com/omec-project/metricfunc
    sctplb:
      repo: https://github.com/omec-project/sctplb
    upfadapter:
      repo: https://github.com/omec-project/upfadapter
    upf-bess:
      repo: https://github.com/omec-project/upf
      context: .
    upf-pfcp:
      repo: https://github.com/omec-project/upf
      # target: pfcp           — Dockerfile target for multi-stage builds
  extra:
    # ... existing extra images unchanged
  exclude:
    # ... existing excludes unchanged
```

When `sources` is present and the builder encounters a resolved image ref
whose image name (the part after the last `/` and before `:`) matches a
source entry key, it builds from source instead of pulling from a registry.

When `sources` is absent or empty, the builder pulls everything from
registries as it does today. Zero behavior change for existing specs.

### Spec struct additions (`internal/bundle/spec.go`)

```go
type ImagesSpec struct {
    AutoExtract bool                       `yaml:"auto_extract,omitempty"`
    BuildRef    string                     `yaml:"build_ref,omitempty"`
    Sources     map[string]ImageSourceSpec `yaml:"sources,omitempty"`
    Extra       []string                   `yaml:"extra,omitempty"`
    List        []string                   `yaml:"list,omitempty"`
    Exclude     []string                   `yaml:"exclude,omitempty"`
}

type ImageSourceSpec struct {
    Repo       string `yaml:"repo"`
    Ref        string `yaml:"ref,omitempty"`
    Context    string `yaml:"context,omitempty"`    // build context subdir, default "."
    Target     string `yaml:"target,omitempty"`     // --target for multi-stage builds
}
```

### Manifest struct additions (`internal/bundle/manifest.go`)

```go
type ImageArtifact struct {
    Ref    string             `json:"ref"`
    Digest string             `json:"digest"`
    Path   string             `json:"path"`
    SHA256 string             `json:"sha256"`
    Size   int64              `json:"size"`
    Source *ImageBuildSource  `json:"source,omitempty"` // nil when pulled from registry
}

type ImageBuildSource struct {
    Repo        string `json:"repo"`
    Ref         string `json:"ref"`
    ResolvedSHA string `json:"resolved_sha"`
    BuiltAt     string `json:"built_at"` // RFC 3339
}
```

Follows the same provenance pattern as `AetherOpsSource`.

### Builder changes

#### New file: `internal/builder/image_build.go`

```go
// BuildImageFromSource clones a source repo, runs docker build, and
// saves the result as a docker-save tarball. The image is tagged with
// the given ref (e.g. "ghcr.io/omec-project/5gc-amf:rel-3.3.2") so
// it is indistinguishable from a registry-pulled image at install time.
func BuildImageFromSource(ctx context.Context, imageRef string, src ImageSourceSpec, buildRef string, imagesDir string) (bundle.ImageArtifact, error)
```

Steps:
1. `git clone --depth 1 --branch <ref> <repo>` into a temp dir
2. Resolve the clone's HEAD SHA
3. `docker build -t <imageRef> [--target <target>] -- <context>`
4. `docker save <imageRef> -o <tarball>`
5. Compute SHA256 of tarball
6. Return `ImageArtifact` with `Source` populated

#### Modified: `internal/builder/image_pull.go`

`BuildImages` gains an optional `sources` parameter:

```go
func BuildImages(ctx context.Context, imageRefs []string, stageDir string, sources map[string]ImageSourceSpec, buildRef string) (*bundle.ImagesEntry, error)
```

For each ref, before calling `crane.Pull`:
1. Extract the image name from the ref (e.g. `5gc-amf` from `ghcr.io/omec-project/5gc-amf:rel-3.3.2`)
2. Check if `sources[imageName]` exists
3. If yes: call `BuildImageFromSource` instead of `pullAndSaveImage`
4. If no: call `pullAndSaveImage` as before

#### Modified: `cmd/build-bundle/main.go`

Pass `spec.Images.Sources` and `spec.Images.BuildRef` through to
`BuildImages`.

### Image name matching

The match key is the **image name** — the segment between the last `/` and
the `:` tag separator. Examples:

| Resolved ref                                  | Image name   | Source key    |
|-----------------------------------------------|-------------|---------------|
| `ghcr.io/omec-project/5gc-amf:rel-3.3.2`     | `5gc-amf`   | `5gc-amf`     |
| `ghcr.io/omec-project/upf-bess:rel-2.6.3`    | `upf-bess`  | `upf-bess`    |
| `quay.io/mongodb/mongodb-community-server:...`| (no match)  | pulled        |

This means the source keys are short, readable, and stable across chart
version bumps (the tag changes but the name doesn't).

### No registry needed

The pipeline is local:
```
git clone → docker build → docker save → tarball in bundle
```

Both containerd (via RKE2 airgap loader) and Docker (via `docker load`)
consume docker-save tarballs. The image ref baked into the tarball matches
what the helm chart expects, so no chart or values changes are needed.

### Validation additions (`ValidateSpec`)

- If `sources` is present, each entry must have a non-empty `repo`
- `build_ref` without `sources` is a warning (unused)
- `sources` keys should not contain `/` or `:` (they are image names only)
- `context` path must be local (no `..` traversal, no absolute paths)
- `repo` must be an `https://`, `ssh://`, or `git@` URL (no local paths, no `ext::`)
- `ref` and `target` must not start with `-` (option injection prevention)

### Backward compatibility

- Existing `bundle.yaml` files without `sources` or `build_ref` work
  exactly as before — the builder pulls all images from registries
- The manifest schema version does not need to bump; `source` on
  `ImageArtifact` is an optional field (omitempty)
- Callers that read `ImageArtifact` and don't check `Source` are unaffected

## Implementation plan

1. Add `ImageSourceSpec` and `ImageBuildSource` structs
2. Extend `ImagesSpec` with `BuildRef` and `Sources` fields
3. Extend `ImageArtifact` with optional `Source` field
4. Add `image_build.go` with `BuildImageFromSource`
5. Modify `BuildImages` to dispatch per-image
6. Modify `cmd/build-bundle/main.go` to pass sources through
7. Add validation rules to `ValidateSpec`
8. Add tests for all new code paths
9. Run Go code reviewer and testing architect for quality gate

## NF inventory for `sources`

| Source key     | Repo                                            | Notes              |
|---------------|-------------------------------------------------|--------------------|
| `5gc-amf`     | `https://github.com/omec-project/amf`           |                    |
| `5gc-smf`     | `https://github.com/omec-project/smf`           |                    |
| `5gc-nrf`     | `https://github.com/omec-project/nrf`           |                    |
| `5gc-ausf`    | `https://github.com/omec-project/ausf`          |                    |
| `5gc-nssf`    | `https://github.com/omec-project/nssf`          |                    |
| `5gc-pcf`     | `https://github.com/omec-project/pcf`           |                    |
| `5gc-udm`     | `https://github.com/omec-project/udm`           |                    |
| `5gc-udr`     | `https://github.com/omec-project/udr`           |                    |
| `5gc-webui`   | `https://github.com/omec-project/webconsole`    |                    |
| `metricfunc`  | `https://github.com/omec-project/metricfunc`    |                    |
| `sctplb`      | `https://github.com/omec-project/sctplb`        |                    |
| `upfadapter`  | `https://github.com/omec-project/upfadapter`    |                    |
| `upf-bess`    | `https://github.com/omec-project/upf`           | multi-image repo   |
| `upf-pfcp`    | `https://github.com/omec-project/upf`           | multi-image repo   |
