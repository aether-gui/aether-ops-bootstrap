---
id: bundle-yaml-reference
title: bundle.yaml reference
sidebar_position: 2
---

# `bundle.yaml` reference

`bundle.yaml` is the single source of truth for what goes into a bundle.
Human-edited. The builder refuses to proceed without it.

## Pin inheritance

The stack has three layers, each usable on its own:
aether-ops (runs alone, online) → the bootstrap bundle (aether-ops plus
an offline payload) → the ISO. Each layer pins only what it adds itself
and **inherits** everything else from the layer below. The bundle spec
therefore leaves out versions that aether-ops or OnRamp already state,
and the builder fills them in at build time:

| Pin | Inherited from |
|---|---|
| `onramp.repo`, `onramp.ref` | `versions.json` in the aether-ops release archive (`onramp.repo`, `onramp.ref`) |
| `rke2.version` | OnRamp `vars/main.yml` `k8s.rke2.version` at the resolved ref |
| `helm.version` | OnRamp `vars/main.yml` `k8s.helm.version` |
| `helm_charts[].ref` with `ref_from` | the OnRamp value `ref_from` names |
| images of `images.onramp_components` | OnRamp role defaults/vars and `vars/main*.yml` |
| `manifests[].version` with `version_from` | the OnRamp value `version_from` names |
| images of fetched `manifests` | the fetched manifest at that version |

**Overrides.** Setting an inherited field to a value that differs from
the inherited one is an override. The item must then also carry
`override_reason:`; without it the build fails and names both values:

```
onramp.ref: the spec pins "fe0c5d4…" but aether-ops v1.0.7 versions.json
onramp.ref states "9a015eb…". Remove onramp.ref to inherit "9a015eb…", or
keep it and declare why in onramp.override_reason
```

The same rule applies when the lower layer states no value at all — an
aether-ops release that predates `versions.json`, or an empty OnRamp
value such as the MongoDB operator chart version: the spec must set the
value and an `override_reason`. Setting a field to the value it would
inherit anyway is accepted (the builder logs that the pin is redundant).

**Provenance.** Every pin, its origin (`inherited`, `override`, or
`spec` for things only the bundle adds) and, for overrides, the
inherited value and the reason, are recorded in the manifest's `pins`
list (see [manifest.json](./manifest.md)) and shown by
`aether-ops-bootstrap inspect`.

To see the resolved pins without building, run:

```bash
./dist/build-bundle --spec specs/bundle.yaml --resolve-only
```

`--resolve-only` reads the aether-ops pins, clones OnRamp, resolves every
pin and the image set, prints them, and exits without fetching RKE2,
Helm, `.deb`s, wheels, charts or images. It does fetch the (small)
`manifests` to list their URL, hash and images. The image set it prints
is what the build bundles — OnRamp and manifest images plus
`images.extra` (or `images.list`), minus `images.exclude` — except for images extracted from
`helm_charts`, which need the charts cloned and are resolved and
recorded at build time. For a source-built
aether-ops (`aether_ops.ref`) it clones the repo and renders
`versions.json` with `go run ./tools/go/versions-json` instead of
building it.

## Minimal example

```yaml
schema_version: 3
bundle_version: "2026.04.1"

ubuntu:
  suites: [noble]
  architectures: [amd64]

debs:
  - name: ansible
  - name: git
  - name: make

rke2:
  variants: [canal]
  image_mode: all-in-one

helm: {}

aether_ops:
  version: "v1.0.7"
  source: ./artifacts/aether-ops_1.0.7_linux_amd64.tar.gz

onramp: {}

templates_dir: ./templates
```

Here the OnRamp ref comes from the aether-ops archive's `versions.json`,
and the RKE2 and Helm versions from OnRamp's `vars/main.yml` at that ref.

## Field reference

### Top-level

| Field | Required | Description |
|---|---|---|
| `schema_version` | yes | Spec schema version. Must match the builder's schema version (currently `3`). |
| `bundle_version` | yes | Calver string (e.g. `2026.04.1`). Written into the manifest. |
| `ubuntu` | yes | Ubuntu suite/arch targets for `.deb` resolution. |
| `debs` | no | Top-level `.deb` packages to vendor. Transitive deps resolved automatically. |
| `rke2` | no | RKE2 image variants to fetch; version inherited from OnRamp. Required for full single-node bundles. |
| `helm` | no | Bundles Helm; version inherited from OnRamp. Required when the target role needs Helm. |
| `aether_ops` | no | aether-ops source (local file, URL, or git ref). Required for management bundles. |
| `onramp` | no | aether-onramp to bundle; repo/ref inherited from aether-ops. Cloned at build time. |
| `helm_charts` | no | Helm chart repositories to bundle. |
| `images` | no | Container image pre-pull behavior. |
| `templates_dir` | yes | Path to templates. |

### `ubuntu`

```yaml
ubuntu:
  suites: [noble]              # Ubuntu codenames: jammy, noble, etc.
  architectures: [amd64]       # x86-64 only
  # mirror: https://archive.ubuntu.com/ubuntu   # override for internal mirror
```

Resolution happens per `(suite × arch)` pair. Multiple suites multiply the
bundle size.

### `debs`

```yaml
debs:
  - name: ansible
  - name: git
  - name: make
  - name: curl
  - name: jq
  - name: ssh
  - name: sshpass
  - name: iptables
  - name: iptables-persistent
  - name: python3-kubernetes
```

Each entry is `name:` (and optionally `version:` if you need to constrain
it). The builder resolves the **transitive closure** of dependencies from
Ubuntu's `Packages.gz` indexes (main + universe), downloads each, and
verifies SHA256 against the index.

You do not list dependencies yourself — only top-level packages.

### `rke2`

```yaml
rke2:
  variants: [canal]
  image_mode: all-in-one
  # version: "v1.36.4+rke2r1"     # inherited from OnRamp when omitted
  # override_reason: "..."        # required when version differs from OnRamp
  # source: https://github.com/rancher/rke2/releases/download
```

| Field | Description |
|---|---|
| `version` | RKE2 release tag, including the `+rke2rN` suffix. Inherited from OnRamp `vars/main.yml` `k8s.rke2.version` when omitted; required when the bundle has no `onramp`. |
| `override_reason` | Why `version` differs from OnRamp's. Required for an override. |
| `variants` | CNI variants to bundle. `canal` is the default used in 0.1.x. |
| `image_mode` | `all-in-one` (single image tarball, includes canal) or `core+variant` (core + per-variant tarballs). Default `all-in-one`. |
| `source` | Optional override of the GitHub releases base URL (for internal mirrors). |

### `helm`

```yaml
helm: {}                        # version inherited from OnRamp
# helm:
#   version: "v3.21.0"
#   override_reason: "..."      # required when version differs from OnRamp
```

Fetched from `https://get.helm.sh`. SHA256 verified against the published
checksum file. `version` is inherited from OnRamp `vars/main.yml`
`k8s.helm.version` when omitted (it is required when the bundle has no
`onramp`). An empty mapping is needed to bundle Helm at all; omitting the
`helm` key ships no Helm binary.

The builder writes the bundled RKE2 and Helm versions into the shipped
OnRamp `vars/main.yml` (`k8s.rke2.version`, `k8s.helm.version`). OnRamp's
k8s roles reinstall RKE2 from `get.rke2.io` and Helm from
`raw.githubusercontent.com` when the installed version differs from
those values, which fails offline.

### `aether_ops`

Three mutually exclusive modes:

**Mode 1 — local pre-built binary** (what the in-tree spec uses):

```yaml
aether_ops:
  version: "v1.0.7"
  source: ./artifacts/aether-ops_1.0.7_linux_amd64.tar.gz
```

`source:` may be a release archive or a bare binary. The pins are read
from `versions.json` inside the archive, or from a `versions.json` file
next to a bare binary.

**Mode 2 — GitHub release**:

```yaml
aether_ops:
  version: "v1.0.7"
  # no source: — builder fetches from aether-gui/aether-ops GitHub releases
```

Note: the download is unauthenticated, so it only works while the
release repository is public.

**Mode 3 — build from source**:

```yaml
aether_ops:
  version: "v1.0.7-dev"
  ref: "main"
  repo: aether-gui/aether-ops
  # frontend_ref: ""   # optional frontend submodule override
```

The pins are rendered from the checkout with
`go run ./tools/go/versions-json`.

In all three modes, a release without `versions.json` (aether-ops
v1.0.6 and older) publishes no OnRamp pin, so the spec must set
`onramp.ref` together with `onramp.override_reason`.

Optional onramp user settings (applied by the launcher, not the builder):

```yaml
aether_ops:
  version: "v0.1.43"
  onramp_user: aether        # default: aether
  # onramp_password: ...     # do NOT commit; see precedence below
```

`onramp_user` is the OS account Ansible SSHes into to run aether-onramp
playbooks. It is **distinct** from the daemon's service account
`aether-ops` (which has no login shell and no password). Default:
`aether`.

The daemon account is also granted passwordless sudo via
`/etc/sudoers.d/aether-ops` (mode `0440`, validated with `visudo -c`)
so the daemon's component probes can shell out via `sudo -n` to
`kubectl`, `helm`, `docker`, and similar tools. The grant is currently
`NOPASSWD: ALL`; a follow-up will tighten it to the specific binaries
probes invoke. The dropin is not operator-configurable — its user name
mirrors the `aether-ops` daemon-account constant the rest of the stack
already assumes.

`onramp_password` is the password the installer sets on that account.
It is resolved at install time in this order of precedence:

1. `--onramp-password <value>` on the `install` CLI — highest.
2. `AETHER_ONRAMP_PASSWORD` environment variable.
3. `aether_ops.onramp_password` in the bundle spec — this field. Honoured
   when set, but should only be used in gitignored / scratch specs.
4. A random 24-character password generated by the installer and logged
   to stderr with an `IMPORTANT: record this password` banner — lowest.

Do **not** commit an `onramp_password` to a tracked spec. It ends up in
`manifest.json` inside the bundle, where anyone who can read the tarball
can read the password.

### `onramp`

```yaml
onramp:
  # repo/ref inherited from aether-ops versions.json when omitted:
  # repo: https://github.com/example/aether-onramp.git
  # ref: 0123456789abcdef0123456789abcdef01234567
  # override_reason: "..."   # required when repo or ref differs
  recurse_submodules: true

  # Optional: override files in the cloned tree before hashing.
  patches:
    - target: ocudu/roles/uEsimulator/templates/ue_zmq.conf
      source: ./patches/onramp/ocudu/uEsimulator/ue_zmq.conf
    - target: ocudu/roles/gNB/templates/gnb_zmq.yaml
      content: |
        # tiny inline override
        zmq_port: 5555
```

The aether-onramp Ansible toolchain is cloned at build time, its resolved
commit SHA is pinned in the manifest, and the launcher extracts it to
`/var/lib/aether-ops/aether-onramp` on install. The launcher also writes
that SHA to `AETHER_ONRAMP_VERSION` in `/etc/aether-ops/env`, so an
override here changes the OnRamp aether-ops deploys with.

| Field | Description |
|---|---|
| `repo` | Git URL. Inherited from aether-ops when omitted. |
| `ref` | Branch, tag, or SHA. Inherited from aether-ops when omitted. A SHA prefix of at least 7 characters matching the inherited SHA is not an override. |
| `override_reason` | Why `repo`/`ref` differ from aether-ops's pin, or why they are set when aether-ops publishes none. |

A bundle without an `aether_ops` section has nothing to inherit from and
must set both `repo` and `ref` (no reason needed).

`patches:` (optional) overrides files inside the cloned tree before the
manifest is hashed, so the bundle ships the operator's edits as canonical
content. Each entry sets exactly one of:

- `source:` — path on the build host, resolved relative to the spec file.
- `content:` — inline literal, useful for one-line value swaps.

`target:` is rooted at the cloned onramp tree (i.e. relative to
`/var/lib/aether-ops/aether-onramp/` on the target host), uses forward
slashes, and must not contain `..` segments. The target file must already
exist in the upstream tree — patches do not implicitly add files in v1.
`file_mode:` (optional) overrides the existing mode; otherwise the
upstream file's mode is preserved.

Patches run after the built-in offline-mode adaptations (e.g. flipping
`airgapped.enabled` to `true`) so user overrides always win. The same
schema is also accepted by the [`patch-bundle`](./patch-bundle.md) tool
for ad-hoc edits to an already-built bundle.

### `helm_charts`

```yaml
helm_charts:
  - name: sdcore-helm-charts
    repo: https://github.com/omec-project/sdcore-helm-charts.git
    ref_from:
      onramp_file: vars/main.yml
      key: core.helm.chart_version
      format: "v{value}"
  - name: mongodb-kubernetes
    repo: https://github.com/mongodb/mongodb-kubernetes.git
    ref_from:
      onramp_file: deps/5gc/roles/core/defaults/main.yml
      key: core.mongodb.operator.helm.chart_version
    ref: "1.15.0"
    override_reason: "OnRamp leaves the MongoDB operator chart unpinned"
```

Each entry is cloned to `/var/lib/aether-ops/helm-charts/<name>` on the
target host.

| Field | Description |
|---|---|
| `name` | Directory name under `helm-charts/`. |
| `repo` | Git URL. |
| `ref` | Branch, tag, or SHA. Without `ref_from` it is the bundle's own pin (remote HEAD when empty). With `ref_from` it is an override. |
| `ref_from.onramp_file` | File in the bundled OnRamp tree, relative to its root. |
| `ref_from.key` | Dotted mapping path to a scalar in that file. |
| `ref_from.format` | Turns the value into a git ref; `{value}` is replaced. Default `{value}`. |
| `override_reason` | Why `ref` differs from the `ref_from` value, or why it is set when OnRamp's value is empty. |

An empty OnRamp value (`""` or null, with the key present) means OnRamp
leaves the chart unpinned; `ref` and `override_reason` are then both
required. An absent key or file fails the build even when `ref` and
`override_reason` are set, naming the file and key path, so an upstream
rename or a misspelled `key` surfaces immediately instead of passing as
"unpinned". The same applies to the `vars/main.yml` keys that `rke2` and
`helm` inherit from.

### `manifests`

```yaml
manifests:
  - name: local-path-storage
    url: "https://raw.githubusercontent.com/rancher/local-path-provisioner/{version}/deploy/local-path-storage.yaml"
    version_from:
      onramp_file: deps/5gc/roles/core/defaults/main.yml
      key: core.mongodb.operator.lpp.version
    # version: v0.0.30          # override; needs override_reason
    image_tags:
      - image: busybox
        tag: "1.37"
        override_reason: "upstream helper pod image is untagged (latest), which cannot be resolved offline"
```

Kubernetes manifests OnRamp applies from the internet when online are
fetched at build time, at the version OnRamp pins, and shipped as
`manifests/<name>.yaml` in the bundle.

| Field | Description |
|---|---|
| `name` | Identifier and file name in the bundle. |
| `url` | `https://` URL containing `{version}`. |
| `version_from` | OnRamp value the version is inherited from (same fields as `helm_charts[].ref_from`; `format` applies to the version). |
| `version` | Explicit version. Without `version_from` it is the bundle's own pin; with it, an override that needs `override_reason`. |
| `override_reason` | Why `version` differs from the inherited one. |
| `image_tags` | Tags for untagged image references in the manifest. Each needs `override_reason`. |

Every image reference in the fetched manifest — `image:` fields and the
YAML documents embedded in ConfigMap data (local-path-provisioner's
`helperPod.yaml`) — must carry a tag or digest, since an untagged image
means "latest" and cannot be resolved offline. An untagged reference
without an `image_tags` entry fails the build; so does an `image_tags`
entry whose image the manifest no longer references untagged. Matching
`image:` lines are rewritten in the shipped copy; the rest of the file
stays byte for byte as upstream.

With `images.auto_extract: true` the manifest's images join the bundle
image set. Their pins are `inherited` from the manifest, or `override`
for tags supplied by `image_tags`. The manifest entry in `manifest.json`
records the URL, version, the SHA256 of the shipped file and of the
upstream file, and the images.

The launcher's operators component installs local-path-provisioner from
the `local-path-storage` manifest and stages it at
`/var/lib/aether-ops/local-path-storage.yaml`, where OnRamp's 5gc core
role reads it in airgap mode.

### `images`

```yaml
images:
  auto_extract: true
  onramp_components: [common, ocudu, gnbsim, ueransim]
  # list: []         # when auto_extract is false — must be complete
  # extra: []        # standalone images unioned with auto-extracted set
  exclude:
    - quay.io/stackanetes/kubernetes-entrypoint:v0.3.1
```

Container images are pre-pulled and staged for RKE2's airgap image loader
and, on hosts running Docker, loaded into Docker.

- `auto_extract: true` — the builder scans the cloned Helm charts for image
  references and unions them with the OnRamp component images and `extra`.
- `onramp_components` — OnRamp components (directory names under `deps/`)
  whose container images are bundled. For each component `C` the builder
  reads every key named `image` or ending in `_image` from
  `deps/C/roles/*/defaults/` and `deps/C/roles/*/vars/`, and from the `C`
  section of `vars/main.yml` and every `vars/main-*.yml` blueprint (so a
  blueprint that selects a different tag is bundled too). Docker Hub
  shorthands are qualified (`aetherproject/ocudu:rel-1.1.0` →
  `docker.io/aetherproject/ocudu:rel-1.1.0`). A templated or untagged
  reference fails the build, as does a component with no `deps/C`
  directory. `common` covers the preflight CPU-probe image.
- `auto_extract: false` — only `list` is used, which **must** be the
  complete set of images needed (no scanning).
- `exclude` — images to skip. Legacy Docker v1 manifests (which
  go-containerregistry cannot pull) are a common entry here.

### `templates_dir`

```yaml
templates_dir: ./templates
```

Path to the directory containing systemd units, `sshd_config.d/` drop-ins,
`sudoers.d/` drop-ins, and RKE2 config templates. This field is required.

## The spec in `main`

The canonical spec at [`specs/bundle.yaml`](https://github.com/aether-gui/aether-ops-bootstrap/blob/main/specs/bundle.yaml) is the reference. Read it to see
current conventions and inline comments explaining each choice.
