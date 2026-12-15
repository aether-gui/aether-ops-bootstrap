package builder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"gopkg.in/yaml.v3"
)

// ManifestImage is one image reference found in a fetched manifest.
type ManifestImage struct {
	Ref      string   // fully qualified reference as shipped
	Raw      string   // reference as written in the upstream manifest
	Location []string // "<Kind>/<name> <key path>" locations, sorted
	// Tag holds the ImageTagSpec applied to an untagged upstream
	// reference, nil when upstream states the tag itself.
	Tag *bundle.ImageTagSpec
}

// FetchedManifest is a manifest staged in the bundle plus the images it
// uses and the pin records describing them.
type FetchedManifest struct {
	Entry  bundle.ManifestEntry
	Images []ManifestImage
}

// FetchManifest downloads spec's manifest at its resolved version into
// stageDir/manifests/<name>.yaml, pins untagged image references with
// spec.ImageTags by rewriting the staged file, and returns the entry and
// the images the shipped manifest uses.
//
// An untagged image without an ImageTags entry fails, as does an
// ImageTags entry whose image the manifest no longer references untagged
// (the override is stale).
func FetchManifest(ctx context.Context, dl *Downloader, spec bundle.ManifestSpec, stageDir string) (*FetchedManifest, error) {
	if spec.Version == "" {
		return nil, fmt.Errorf("manifests[%s]: version is not resolved", spec.Name)
	}
	url := spec.RenderURL(spec.Version)
	rel := filepath.Join("manifests", spec.Name+".yaml")
	dest := filepath.Join(stageDir, rel)
	if _, err := dl.Download(ctx, url, dest); err != nil {
		return nil, fmt.Errorf("manifests[%s]: fetching %s: %w", spec.Name, url, err)
	}
	upstream, err := os.ReadFile(dest)
	if err != nil {
		return nil, err
	}

	shipped, images, err := PinManifestImages(upstream, spec.ImageTags)
	if err != nil {
		return nil, fmt.Errorf("manifests[%s] (%s): %w", spec.Name, url, err)
	}
	if err := os.WriteFile(dest, shipped, 0644); err != nil {
		return nil, err
	}

	refs := make([]string, 0, len(images))
	for _, img := range images {
		refs = append(refs, img.Ref)
	}
	return &FetchedManifest{
		Entry: bundle.ManifestEntry{
			Name:           spec.Name,
			URL:            url,
			Version:        spec.Version,
			Path:           rel,
			SHA256:         bytesSHA256(shipped),
			UpstreamSHA256: bytesSHA256(upstream),
			Size:           int64(len(shipped)),
			Images:         refs,
		},
		Images: images,
	}, nil
}

func bytesSHA256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// PinManifestImages returns the manifest with every untagged image
// reference named in tags rewritten to carry the tag, plus the images
// the result uses. The rewrite is textual, on the `image:` lines, so the
// rest of the file (including block-scalar documents such as a
// ConfigMap's helperPod.yaml) is kept byte for byte.
func PinManifestImages(manifest []byte, tags []bundle.ImageTagSpec) ([]byte, []ManifestImage, error) {
	found, err := ManifestImageRefs(manifest)
	if err != nil {
		return nil, nil, err
	}

	byQualified := map[string]bundle.ImageTagSpec{}
	for _, t := range tags {
		byQualified[qualifyImageRef(t.Image)] = t
	}

	out := manifest
	used := map[string]bool{}
	var missing []string
	for _, img := range found {
		if imageHasTag(img.Raw) {
			continue
		}
		t, ok := byQualified[qualifyImageRef(img.Raw)]
		if !ok {
			missing = append(missing, fmt.Sprintf("%s (%s)", img.Raw, strings.Join(img.Location, "; ")))
			continue
		}
		used[qualifyImageRef(t.Image)] = true
		out = rewriteImageLines(out, img.Raw, img.Raw+":"+t.Tag)
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("untagged image references cannot be bundled offline; pin each with image_tags (tag plus override_reason):\n- %s",
			strings.Join(missing, "\n- "))
	}
	var stale []string
	for _, t := range tags {
		if !used[qualifyImageRef(t.Image)] {
			stale = append(stale, t.Image)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		return nil, nil, fmt.Errorf("image_tags for %s: the manifest no longer references these images untagged; remove the entries",
			strings.Join(stale, ", "))
	}

	// Re-read the rewritten manifest so the reported images are the
	// ones actually shipped.
	shipped, err := ManifestImageRefs(out)
	if err != nil {
		return nil, nil, err
	}
	var images []ManifestImage
	for _, img := range shipped {
		if !imageHasTag(img.Raw) {
			return nil, nil, fmt.Errorf("image %q is still untagged after rewriting", img.Raw)
		}
		ref, problem := onrampImageRef(img.Raw)
		if problem != "" {
			return nil, nil, fmt.Errorf("%s image %q in %s", problem, img.Raw, strings.Join(img.Location, "; "))
		}
		img.Ref = ref
		for _, t := range tags {
			if qualifyImageRef(t.Image+":"+t.Tag) == ref {
				t := t
				img.Tag = &t
			}
		}
		images = append(images, img)
	}
	return out, images, nil
}

// imageHasTag reports whether ref names a tag or digest.
func imageHasTag(ref string) bool {
	last := ref[strings.LastIndex(ref, "/")+1:]
	return strings.Contains(last, ":") || strings.Contains(ref, "@")
}

// rewriteImageLines replaces `image: from` with `image: to` on every line
// whose image value is exactly from (optionally quoted).
func rewriteImageLines(manifest []byte, from, to string) []byte {
	re := regexp.MustCompile(`(?m)^(\s*(?:-\s+)?image:\s*)(["']?)` + regexp.QuoteMeta(from) + `(["']?)(\s*(?:#.*)?)$`)
	return re.ReplaceAll(manifest, []byte("${1}${2}"+to+"${3}${4}"))
}

// ManifestImageRefs returns the image references in a multi-document
// Kubernetes manifest, keyed by the reference as written. It reads every
// `image` / `*_image` key, and also the YAML documents embedded as string
// values in ConfigMap data (local-path-provisioner ships its helper pod
// spec that way, as data["helperPod.yaml"]).
func ManifestImageRefs(manifest []byte) ([]ManifestImage, error) {
	locs := map[string]map[string]bool{}
	record := func(prefix string) func([]string, *yaml.Node) {
		return func(keyPath []string, n *yaml.Node) {
			raw := strings.TrimSpace(n.Value)
			if raw == "" {
				return
			}
			recordSource(raw, prefix+" "+strings.Join(keyPath, "."), locs)
		}
	}

	err := forEachYAMLDocument(manifest, func(root *yaml.Node) error {
		kind := scalarAt(root, "kind")
		name := scalarAt(mappingValue(root, "metadata"), "name")
		prefix := kind + "/" + name
		walkImageKeys(root, nil, record(prefix))

		if kind != "ConfigMap" {
			return nil
		}
		data := mappingValue(root, "data")
		if data == nil || data.Kind != yaml.MappingNode {
			return nil
		}
		for i := 0; i+1 < len(data.Content); i += 2 {
			key, val := data.Content[i].Value, data.Content[i+1]
			isYAML := strings.HasSuffix(key, ".yaml") || strings.HasSuffix(key, ".yml")
			if val.Kind != yaml.ScalarNode || !isYAML {
				continue
			}
			// An embedded value may itself be a multi-document stream;
			// every document is scanned so no image is missed.
			embedded := prefix + " data." + key
			if err := forEachYAMLDocument([]byte(val.Value), func(inner *yaml.Node) error {
				walkImageKeys(inner, nil, record(embedded))
				return nil
			}); err != nil {
				return fmt.Errorf("%s: %w", embedded, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	out := make([]ManifestImage, 0, len(locs))
	for _, raw := range sortedKeys(boolKeys(locs)) {
		out = append(out, ManifestImage{Raw: raw, Location: sortedKeys(locs[raw])})
	}
	return out, nil
}

func boolKeys[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// forEachYAMLDocument decodes a YAML stream document by document and
// calls fn with the root node of each non-empty document.
func forEachYAMLDocument(data []byte, fn func(root *yaml.Node) error) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parsing manifest: %w", err)
		}
		if len(doc.Content) == 0 {
			continue
		}
		if err := fn(doc.Content[0]); err != nil {
			return err
		}
	}
}

// scalarAt returns the scalar value of key in mapping n, or "".
func scalarAt(n *yaml.Node, key string) string {
	v := mappingValue(n, key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return ""
	}
	return v.Value
}

// ManifestPins returns the pin records for a fetched manifest: its content
// hash, and every image it uses. Images whose tag comes from the upstream
// manifest are inherited; images pinned through image_tags are overrides
// of the untagged upstream reference.
func ManifestPins(fm *FetchedManifest) []bundle.PinRecord {
	e := fm.Entry
	recs := []bundle.PinRecord{{
		Name:   fmt.Sprintf("manifests[%s].sha256", e.Name),
		Value:  e.SHA256,
		Origin: bundle.PinInherited,
		From:   fmt.Sprintf("%s (upstream sha256 %s)", e.URL, e.UpstreamSHA256),
	}}
	return recs
}
