package builder

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

// BuildImageFromSource clones a source repo, runs docker build, and saves
// the result as a docker-save tarball. The image is tagged with imageRef
// (e.g. "ghcr.io/omec-project/5gc-amf:rel-3.3.2") so it is
// indistinguishable from a registry-pulled image at install time.
func BuildImageFromSource(ctx context.Context, imageRef string, src bundle.ImageSourceSpec, defaultRef string, imagesDir string) (bundle.ImageArtifact, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("git not found on PATH (required for source builds): %w", err)
	}

	ref := src.Ref
	if ref == "" {
		ref = defaultRef
	}
	if ref == "" {
		ref = "main"
	}

	cloneDir, err := os.MkdirTemp("", "nf-build-*")
	if err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(cloneDir)

	log.Printf("  cloning %s at %s", src.Repo, ref)
	cloneCmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--branch", ref, "--", src.Repo, cloneDir)
	// file is safe (local read-only); ext:: is the dangerous transport and is excluded
	cloneCmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=https:ssh:git:file")
	if out, err := cloneCmd.CombinedOutput(); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("git clone %s: %w\n%s", src.Repo, err, truncateOutput(out))
	}

	resolvedSHA, err := resolveGitSHA(ctx, cloneDir)
	if err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("resolving HEAD: %w", err)
	}

	if _, err := exec.LookPath("docker"); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("docker not found on PATH (required for source builds): %w", err)
	}

	buildCtx := cloneDir
	if src.Context != "" && src.Context != "." {
		buildCtx = filepath.Join(cloneDir, src.Context)
	}

	log.Printf("  building %s (commit %s)", imageRef, resolvedSHA[:min(12, len(resolvedSHA))])
	buildArgs := []string{"build", "-t", imageRef}
	if src.Target != "" {
		buildArgs = append(buildArgs, "--target", src.Target)
	}
	buildArgs = append(buildArgs, "--", buildCtx)

	buildCmd := exec.CommandContext(ctx, "docker", buildArgs...)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("docker build %s: %w\n%s", imageRef, err, truncateOutput(out))
	}

	defer func() {
		rmCmd := exec.CommandContext(ctx, "docker", "rmi", imageRef)
		_ = rmCmd.Run()
	}()

	fileName := sanitizeImageRef(imageRef) + ".tar"
	tarPath := filepath.Join(imagesDir, fileName)

	log.Printf("  saving %s", imageRef)
	saveCmd := exec.CommandContext(ctx, "docker", "save", "-o", tarPath, "--", imageRef)
	if out, err := saveCmd.CombinedOutput(); err != nil {
		return bundle.ImageArtifact{}, fmt.Errorf("docker save %s: %w\n%s", imageRef, err, truncateOutput(out))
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
		Ref:    imageRef,
		Digest: "sha256:" + hash,
		Path:   filepath.Join("images", fileName),
		SHA256: hash,
		Size:   info.Size(),
		Source: &bundle.ImageBuildSource{
			Repo:        src.Repo,
			Ref:         ref,
			ResolvedSHA: resolvedSHA,
			BuiltAt:     time.Now().UTC().Format(time.RFC3339),
		},
	}, nil
}

// resolveGitSHA returns the full commit SHA of HEAD in the given repo.
func resolveGitSHA(ctx context.Context, repoDir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// imageNameFromRef extracts the image name from a fully qualified reference.
// "ghcr.io/omec-project/5gc-amf:rel-3.3.2" → "5gc-amf"
// "docker.io/library/busybox:1.37" → "busybox"
// "ghcr.io/org/img@sha256:abc123" → "img"
func imageNameFromRef(ref string) string {
	name := ref
	// Strip digest first — it always contains ":" which would confuse tag stripping
	if i := strings.LastIndex(name, "@"); i > 0 {
		name = name[:i]
	}
	// Strip tag (but not a port like host:5000)
	if i := strings.LastIndex(name, ":"); i > 0 {
		if !strings.Contains(name[i:], "/") {
			name = name[:i]
		}
	}
	// Take the last path segment
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return name
}

const maxOutputBytes = 10 * 1024

// truncateOutput limits command output to the last maxOutputBytes to avoid
// enormous error messages from docker build logs.
func truncateOutput(out []byte) []byte {
	if len(out) <= maxOutputBytes {
		return out
	}
	return append([]byte("... (truncated) ...\n"), out[len(out)-maxOutputBytes:]...)
}
