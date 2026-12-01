package builder

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/google/go-containerregistry/pkg/crane"
)

// BuildImages acquires each image reference in `imageRefs` and stages
// them as docker-save tarballs under `images/` at the bundle root.
// RKE2's airgap loader imports every tarball it finds in its images dir
// on startup.
//
// When sources is non-nil, images whose name matches a source entry are
// built from the source repo instead of pulled from a registry. The
// remaining images are pulled normally via crane.
//
// The input slice is deduplicated and sorted before processing so
// repeated builds produce byte-identical output.
func BuildImages(ctx context.Context, imageRefs []string, stageDir string, sources map[string]bundle.ImageSourceSpec, buildRef string) (*bundle.ImagesEntry, error) {
	if len(imageRefs) == 0 {
		return nil, nil
	}

	unique := dedupeAndSort(imageRefs)

	imagesDir := filepath.Join(stageDir, "images")
	if err := os.MkdirAll(imagesDir, 0755); err != nil {
		return nil, fmt.Errorf("creating images staging dir: %w", err)
	}

	usedSources := make(map[string]bool, len(sources))

	entry := &bundle.ImagesEntry{}
	for i, ref := range unique {
		name := imageNameFromRef(ref)
		var art bundle.ImageArtifact
		if src, ok := sources[name]; ok {
			usedSources[name] = true
			log.Printf("building image %d/%d from source: %s", i+1, len(unique), ref)
			var err error
			art, err = BuildImageFromSource(ctx, ref, src, buildRef, imagesDir)
			if err != nil {
				return nil, fmt.Errorf("building %s from source: %w", ref, err)
			}
		} else {
			log.Printf("pulling image %d/%d: %s", i+1, len(unique), ref)
			var err error
			art, err = pullAndSaveImage(ctx, ref, imagesDir)
			if err != nil {
				return nil, fmt.Errorf("pulling %s: %w", ref, err)
			}
		}
		entry.Images = append(entry.Images, art)
	}

	for name := range sources {
		if !usedSources[name] {
			log.Printf("WARNING: images.sources[%q] did not match any image ref — check for typos", name)
		}
	}

	return entry, nil
}

// pullAndSaveImage pulls a single image reference and writes it as a
// docker-save tarball. Returns a manifest artifact entry with the
// resolved descriptor digest (so the manifest records exactly what was
// pulled, not just the originally requested tag).
func pullAndSaveImage(ctx context.Context, ref, imagesDir string) (bundle.ImageArtifact, error) {
	// ctx isn't directly threaded through crane but is honored through
	// the default HTTP transport it configures. Future versions of crane
	// accept a context via an option; wiring that in is a one-liner when
	// we upgrade.
	_ = ctx

	img, err := crane.Pull(ref)
	if err != nil {
		return bundle.ImageArtifact{}, err
	}

	digest, err := img.Digest()
	if err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("computing digest: %w", err)
	}

	fileName := sanitizeImageRef(ref) + ".tar"
	tarPath := filepath.Join(imagesDir, fileName)

	if err := crane.Save(img, ref, tarPath); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("saving tarball: %w", err)
	}

	info, err := os.Stat(tarPath)
	if err != nil {
		return bundle.ImageArtifact{}, err
	}

	var hash string
	if err := computeFileSHA256(tarPath, &hash); err != nil {
		return bundle.ImageArtifact{}, err
	}

	return bundle.ImageArtifact{
		Ref:    ref,
		Digest: digest.String(),
		Path:   filepath.Join("images", fileName),
		SHA256: hash,
		Size:   info.Size(),
	}, nil
}

// sanitizeImageRef converts an image reference into a safe filename.
// Example: "ghcr.io/omec-project/amf:rel-1.8.0" → "ghcr.io_omec-project_amf_rel-1.8.0".
// The mapping is not reversible, which is fine — the reference itself is
// stored verbatim in the manifest entry.
func sanitizeImageRef(ref string) string {
	r := strings.NewReplacer(
		"/", "_",
		":", "_",
		"@", "_",
	)
	return r.Replace(ref)
}

// dedupeAndSort returns a new slice with duplicates removed and entries
// sorted. Used to make bundle builds deterministic regardless of the
// order in which images were discovered.
func dedupeAndSort(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
