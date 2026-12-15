package builder

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aether-gui/aether-ops-bootstrap/internal/builder/patch"
	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

// localSDCoreChartDir is the on-target path of the sd-core umbrella
// chart after the launcher extracts the bundled helm-charts repo.
// The onramp 5gc core role derives its source root as the dirname of
// chart_ref and its install dir as the basename, so pointing at the
// umbrella sub-directory makes `synchronize` copy every sibling
// component chart too (file:// deps resolve inside /tmp/sdcore-helm-charts).
const localSDCoreChartDir = "/var/lib/aether-ops/helm-charts/sdcore-helm-charts/sdcore-helm-charts"

// onrampPatches returns the mutations applied to every vendored
// aether-onramp checkout after clone, adapting upstream's online-first
// defaults to this bootstrap's offline deployment model.
//
// The canonical vars/main.yml is patched strictly (any missing key is
// a hard error) so upstream renames surface as build failures. The
// vars/main-*.yml blueprint variants are patched leniently with
// Upsert because they may legitimately omit the local_charts key
// (the role-side default is false). The strict patch on the
// canonical file is what guards against silent upstream drift; the
// blueprint patches just make sure aether-ops's HandleComposeConfig
// merge can't restore an OCI-pointing chart_ref over the patched
// main.yml.
func onrampPatches(destDir string, v OnrampPatchVersions) ([]patch.Action, error) {
	actions := []patch.Action{
		// Upstream defaults `airgapped.enabled: false` to keep stock
		// online installs unchanged. Bundles built here always target
		// offline hosts, so the flag must be on before playbooks run —
		// otherwise `apt: update_cache=yes` tasks hit unreachable
		// archives. See opennetworkinglab/aether-onramp#180.
		patch.SetYAMLField{
			RelPath: filepath.Join("vars", "main.yml"),
			KeyPath: []string{"airgapped", "enabled"},
			Value:   true,
		},
	}
	if v.HelmVersion != "" {
		// onramp's k8s/helm role checks the installed binary's version
		// against k8s.helm.version and (if different) tries to download
		// get-helm.sh from raw.githubusercontent.com to reinstall.
		// In airgap that fetch fails; pin the expected version to
		// whatever the bundle actually ships so the role short-circuits
		// the reinstall path entirely.
		actions = append(actions, patch.SetYAMLField{
			RelPath: filepath.Join("vars", "main.yml"),
			KeyPath: []string{"k8s", "helm", "version"},
			Value:   v.HelmVersion,
		})
	}
	if v.RKE2Version != "" {
		// onramp's k8s/rke2 role reinstalls RKE2 from get.rke2.io when
		// the installed version does not contain k8s.rke2.version. In
		// airgap that fetch fails; pin the expected version to the
		// RKE2 the bundle ships so the role skips the reinstall.
		actions = append(actions, patch.SetYAMLField{
			RelPath: filepath.Join("vars", "main.yml"),
			KeyPath: []string{"k8s", "rke2", "version"},
			Value:   v.RKE2Version,
		})
	}
	actions = append(actions,
		// Upstream defaults sd-core's chart_ref to an OCI registry
		// (`oci://ghcr.io/omec-project/sd-core`) with local_charts off.
		// In airgap ghcr.io is unreachable; flip to local_charts and
		// point at the umbrella chart dir shipped in the bundle.
		patch.SetYAMLField{
			RelPath: filepath.Join("vars", "main.yml"),
			KeyPath: []string{"core", "helm", "local_charts"},
			Value:   true,
		},
		patch.SetYAMLField{
			RelPath: filepath.Join("vars", "main.yml"),
			KeyPath: []string{"core", "helm", "chart_ref"},
			Value:   localSDCoreChartDir,
		},
	)

	// Patch every blueprint variant (vars/main-<flavor>.yml) too.
	// aether-ops's HandleComposeConfig deep-merges the selected
	// blueprint's `core` section over vars/main.yml, which would
	// otherwise restore the upstream OCI chart_ref the canonical
	// patch above just flipped.
	blueprints, err := filepath.Glob(filepath.Join(destDir, "vars", "main-*.yml"))
	if err != nil {
		return nil, fmt.Errorf("globbing vars/main-*.yml: %w", err)
	}
	sort.Strings(blueprints)
	for _, bp := range blueprints {
		rel, err := filepath.Rel(destDir, bp)
		if err != nil {
			return nil, fmt.Errorf("relpath for %s: %w", bp, err)
		}
		// k8s.helm.version and k8s.rke2.version are *not* patched on
		// blueprints — k8s/* is
		// not part of aether-ops's compose merge, so a blueprint
		// without that block (the common case) would force the
		// patcher to auto-create intermediates, which the patch
		// engine deliberately refuses.
		actions = append(actions,
			patch.SetYAMLField{
				RelPath: rel,
				KeyPath: []string{"airgapped", "enabled"},
				Value:   true,
				Upsert:  true,
			},
			patch.SetYAMLField{
				RelPath: rel,
				KeyPath: []string{"core", "helm", "local_charts"},
				Value:   true,
				Upsert:  true,
			},
			patch.SetYAMLField{
				RelPath: rel,
				KeyPath: []string{"core", "helm", "chart_ref"},
				Value:   localSDCoreChartDir,
				Upsert:  true,
			},
		)
	}
	return actions, nil
}

// OnrampPatchVersions carries the component versions the bundle ships
// that the built-in OnRamp patches write into vars/main.yml. An empty
// field leaves the corresponding OnRamp value untouched (the bundle does
// not ship that component).
type OnrampPatchVersions struct {
	// HelmVersion is the bundled helm binary's version (e.g. "v3.21.0").
	HelmVersion string
	// RKE2Version is the bundled RKE2 version (e.g. "v1.36.4+rke2r1").
	RKE2Version string
}

// OnrampCheckout is a cloned, not yet patched, aether-onramp tree in the
// bundle staging area. Pins the bundle inherits from OnRamp are read
// from it before Finalize applies the patches.
type OnrampCheckout struct {
	spec        *bundle.OnrampSpec
	RelPath     string // bundle-relative path, "onramp/aether-onramp"
	Dir         string // absolute path of the clone
	ResolvedSHA string
}

// CloneOnramp clones the aether-onramp repository into the bundle staging
// area at "onramp/aether-onramp" and checks out spec.Ref.
func CloneOnramp(ctx context.Context, spec *bundle.OnrampSpec, stageDir string) (*OnrampCheckout, error) {
	relPath := filepath.Join("onramp", "aether-onramp")
	destDir := filepath.Join(stageDir, relPath)

	resolvedSHA, err := cloneRepo(ctx, spec.Repo, spec.Ref, destDir, spec.RecurseSubmodules)
	if err != nil {
		return nil, fmt.Errorf("cloning onramp: %w", err)
	}
	return &OnrampCheckout{spec: spec, RelPath: relPath, Dir: destDir, ResolvedSHA: resolvedSHA}, nil
}

// Finalize applies the built-in offline adaptations and the spec's user
// patches to the checkout, then hashes the tree into a manifest entry.
//
// specDir is the directory of the bundle spec file; it is used to
// resolve any relative `source:` paths in spec.Patches. Pass "" when
// no user patches are configured.
func (c *OnrampCheckout) Finalize(specDir string, versions OnrampPatchVersions) (*bundle.OnrampEntry, error) {
	spec, destDir, relPath := c.spec, c.Dir, c.RelPath
	var patchRecords []bundle.PatchRecord

	// Apply onramp-specific patches to the cloned tree before
	// hashing so the manifest reflects the on-disk state shipped.
	patches, err := onrampPatches(destDir, versions)
	if err != nil {
		return nil, fmt.Errorf("computing onramp patches: %w", err)
	}
	for _, action := range patches {
		if err := action.Apply(destDir); err != nil {
			return nil, fmt.Errorf("patching onramp: %s: %w", action.Name(), err)
		}
		log.Printf("  onramp patch: %s", action.Name())
		patchRecords = append(patchRecords, recordPatch(destDir, action, "builtin", "build-bundle:onrampPatches", action.Name()))
	}

	// User patches run after the built-in adaptations so they can
	// override anything the build does (and so a user `replace_file`
	// on `vars/main.yml` would clobber the airgapped flag if intended).
	userActions, err := BuildFilePatchActions(spec.Patches, specDir)
	if err != nil {
		return nil, fmt.Errorf("resolving onramp.patches: %w", err)
	}
	for i, action := range userActions {
		if err := action.Apply(destDir); err != nil {
			return nil, fmt.Errorf("applying onramp.patches: %s: %w", action.Name(), err)
		}
		log.Printf("  onramp patch: %s", action.Name())
		patchRecords = append(patchRecords, recordPatch(destDir, action, "user", "build-bundle", filePatchSource(spec.Patches[i])))
	}

	files, err := HashTree(destDir, relPath)
	if err != nil {
		return nil, fmt.Errorf("hashing onramp tree: %w", err)
	}

	return &bundle.OnrampEntry{
		Repo:        spec.Repo,
		Ref:         spec.Ref,
		ResolvedSHA: c.ResolvedSHA,
		TreeSHA256:  bundle.ComputeTreeSHA256(files),
		Path:        relPath,
		Files:       files,
		Patches:     patchRecords,
	}, nil
}

// BuildOnramp clones the aether-onramp repository into the bundle staging
// area and finalizes it in one step; see CloneOnramp and Finalize. The
// cloned tree is placed at "onramp/aether-onramp" relative to stageDir;
// the manifest records that path plus the resolved commit SHA for
// reproducibility.
func BuildOnramp(ctx context.Context, spec *bundle.OnrampSpec, stageDir, specDir string, versions OnrampPatchVersions) (*bundle.OnrampEntry, error) {
	c, err := CloneOnramp(ctx, spec, stageDir)
	if err != nil {
		return nil, err
	}
	return c.Finalize(specDir, versions)
}

// recordPatch returns a manifest record for an action that has just
// been applied against destDir. Target hashing is best-effort —
// errors are swallowed because failure to hash should not break a
// build; the empty SHA256 is a valid omitempty signal.
func recordPatch(destDir string, action patch.Action, kind, applier, source string) bundle.PatchRecord {
	rec := bundle.PatchRecord{
		Kind:      kind,
		Target:    action.Target(),
		Applier:   applier,
		Source:    source,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	if rec.Target != "" {
		var hash string
		if err := computeFileSHA256(filepath.Join(destDir, rec.Target), &hash); err == nil {
			rec.SHA256 = hash
		}
	}
	return rec
}

// filePatchSource returns a human-readable description of where a
// user FilePatch came from: the source path when provided, or a
// sentinel string for inline content.
func filePatchSource(p bundle.FilePatch) string {
	if p.Source != "" {
		return p.Source
	}
	return "<inline content>"
}

// BuildFilePatchActions resolves the source files and inline content
// in a FilePatch slice into a sequence of patch.Action values ready to
// apply against a cloned tree. baseDir is used to resolve any
// relative source paths; pass "" when patches is empty or only uses
// inline content.
func BuildFilePatchActions(patches []bundle.FilePatch, baseDir string) ([]patch.Action, error) {
	if len(patches) == 0 {
		return nil, nil
	}
	out := make([]patch.Action, 0, len(patches))
	for i, p := range patches {
		body, err := resolveFilePatchBody(p, baseDir)
		if err != nil {
			return nil, fmt.Errorf("patches[%d] (%s): %w", i, p.Target, err)
		}
		action := patch.ReplaceFile{
			RelPath: filepath.FromSlash(p.Target),
			Body:    body,
		}
		if p.FileMode != nil {
			mode := os.FileMode(*p.FileMode)
			action.Mode = &mode
		}
		out = append(out, action)
	}
	return out, nil
}

func resolveFilePatchBody(p bundle.FilePatch, baseDir string) ([]byte, error) {
	if p.Source != "" {
		full := p.Source
		if !filepath.IsAbs(full) {
			if baseDir == "" {
				return nil, fmt.Errorf("source %q is relative but no base directory was provided", p.Source)
			}
			full = filepath.Join(baseDir, p.Source)
		}
		body, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("reading source: %w", err)
		}
		return body, nil
	}
	return []byte(p.Content), nil
}

// BuildHelmCharts clones each configured helm chart repo into the staging
// area and returns manifest entries describing them. Each repo is placed
// under "helm-charts/<name>". Submodules are not recursed by default —
// chart repos rarely need them, and enabling them risks bloating the bundle.
//
// helmBinary, if non-empty, is used to resolve chart dependencies with
// `helm dep up` after clone so the resulting charts/*.tgz ship in the
// bundle; airgapped installs cannot reach the upstream chart repos to
// do this themselves. Callers that don't need dep resolution (most
// tests) may pass "".
func BuildHelmCharts(ctx context.Context, specs []bundle.HelmChartsSpec, stageDir, helmBinary string) ([]bundle.HelmChartsEntry, error) {
	var out []bundle.HelmChartsEntry
	for _, hc := range specs {
		relPath := filepath.Join("helm-charts", hc.Name)
		destDir := filepath.Join(stageDir, relPath)

		resolvedSHA, err := cloneRepo(ctx, hc.Repo, hc.Ref, destDir, false)
		if err != nil {
			return nil, fmt.Errorf("cloning helm chart %q: %w", hc.Name, err)
		}

		if err := resolveChartDependencies(ctx, helmBinary, destDir); err != nil {
			return nil, fmt.Errorf("resolving helm deps for %q: %w", hc.Name, err)
		}

		files, err := HashTree(destDir, relPath)
		if err != nil {
			return nil, fmt.Errorf("hashing helm chart %q tree: %w", hc.Name, err)
		}

		out = append(out, bundle.HelmChartsEntry{
			Name:        hc.Name,
			Repo:        hc.Repo,
			Ref:         hc.Ref,
			ResolvedSHA: resolvedSHA,
			TreeSHA256:  bundle.ComputeTreeSHA256(files),
			Path:        relPath,
			Files:       files,
		})
	}
	return out, nil
}

// cloneRepo clones a git repository into destDir, optionally with
// submodules. When ref is empty the remote HEAD is used. Returns the
// resolved commit SHA so the manifest can pin reproducibility even when
// the source ref is a moving branch.
//
// The clone is full-history (not shallow) because shallow clones of
// arbitrary refs can fail and submodule traversal on shallow clones is
// fragile. The resulting working tree is left intact — the caller may
// remove `.git` after hashing if a smaller bundle is preferred.
func cloneRepo(ctx context.Context, url, ref, destDir string, recurse bool) (string, error) {
	if err := os.RemoveAll(destDir); err != nil {
		return "", fmt.Errorf("cleaning clone destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(destDir), 0755); err != nil {
		return "", fmt.Errorf("creating parent dir: %w", err)
	}

	args := []string{"clone"}
	if recurse {
		args = append(args, "--recurse-submodules")
	}
	args = append(args, url, destDir)
	log.Printf("cloning %s", url)
	if err := execCmd(ctx, "", "git", args...); err != nil {
		return "", err
	}

	// Check out the requested ref.
	if ref != "" {
		if err := execCmd(ctx, destDir, "git", "checkout", ref); err != nil {
			return "", fmt.Errorf("checkout %s: %w", ref, err)
		}
		if recurse {
			if err := execCmd(ctx, destDir, "git", "submodule", "update", "--init", "--recursive"); err != nil {
				return "", fmt.Errorf("updating submodules after checkout: %w", err)
			}
		}
	}

	out, err := execCmdOutput(ctx, destDir, "git", "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("resolving HEAD: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// HashTree walks a directory and returns a BundleFile entry for every
// regular file found. The .git directory is skipped because it is large,
// ephemeral, and has no value in the installed bundle. Entries are
// returned sorted by Path so manifests built from the same tree are
// byte-stable across runs.
//
// bundleRelRoot is the directory path the entries should be recorded as,
// relative to the bundle root (e.g. "onramp/aether-onramp"). File paths
// in the returned entries are bundle-relative.
func HashTree(rootDir, bundleRelRoot string) ([]bundle.BundleFile, error) {
	var files []bundle.BundleFile
	err := filepath.WalkDir(rootDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		// Only hash regular files (skip symlinks and special files).
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		var hash string
		if err := computeFileSHA256(path, &hash); err != nil {
			return err
		}
		files = append(files, bundle.BundleFile{
			Path:   filepath.Join(bundleRelRoot, rel),
			SHA256: hash,
			Size:   info.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}
