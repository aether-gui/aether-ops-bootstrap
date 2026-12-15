package builder

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

// lppManifest is a reduced local-path-provisioner manifest with the same
// shape as upstream v0.0.24: a tagged Deployment image and an untagged
// helper pod image embedded in a ConfigMap as a YAML string.
const lppManifest = `apiVersion: v1
kind: Namespace
metadata:
  name: local-path-storage
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: local-path-provisioner
  namespace: local-path-storage
spec:
  template:
    spec:
      containers:
        - name: local-path-provisioner
          image: rancher/local-path-provisioner:v0.0.24
          imagePullPolicy: IfNotPresent
---
kind: ConfigMap
apiVersion: v1
metadata:
  name: local-path-config
  namespace: local-path-storage
data:
  setup: |-
    #!/bin/sh
    mkdir -p "$VOL_DIR"
  helperPod.yaml: |-
    apiVersion: v1
    kind: Pod
    metadata:
      name: helper-pod
    spec:
      containers:
      - name: helper-pod
        image: busybox
        imagePullPolicy: IfNotPresent
`

var busyboxTag = bundle.ImageTagSpec{Image: "busybox", Tag: "1.37", OverrideReason: "upstream helper pod image is untagged"}

func TestManifestImageRefs(t *testing.T) {
	imgs, err := ManifestImageRefs([]byte(lppManifest))
	if err != nil {
		t.Fatalf("ManifestImageRefs: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("images = %+v", imgs)
	}
	if imgs[0].Raw != "busybox" || imgs[0].Location[0] != "ConfigMap/local-path-config data.helperPod.yaml spec.containers.image" {
		t.Errorf("helper image = %+v", imgs[0])
	}
	if imgs[1].Raw != "rancher/local-path-provisioner:v0.0.24" || imgs[1].Location[0] != "Deployment/local-path-provisioner spec.template.spec.containers.image" {
		t.Errorf("deployment image = %+v", imgs[1])
	}
}

func TestPinManifestImages(t *testing.T) {
	out, imgs, err := PinManifestImages([]byte(lppManifest), []bundle.ImageTagSpec{busyboxTag})
	if err != nil {
		t.Fatalf("PinManifestImages: %v", err)
	}
	want := strings.Replace(lppManifest, "        image: busybox\n", "        image: busybox:1.37\n", 1)
	if string(out) != want {
		t.Errorf("rewritten manifest differs beyond the image line:\n%s", out)
	}
	if len(imgs) != 2 {
		t.Fatalf("images = %+v", imgs)
	}
	if imgs[0].Ref != "docker.io/library/busybox:1.37" || imgs[0].Tag == nil || imgs[0].Tag.OverrideReason == "" {
		t.Errorf("busybox = %+v", imgs[0])
	}
	if imgs[1].Ref != "docker.io/rancher/local-path-provisioner:v0.0.24" || imgs[1].Tag != nil {
		t.Errorf("provisioner = %+v", imgs[1])
	}
}

func TestPinManifestImagesQuotedValue(t *testing.T) {
	in := "kind: Pod\nmetadata:\n  name: p\nspec:\n  containers:\n    - image: \"busybox\"  # helper\n"
	out, _, err := PinManifestImages([]byte(in), []bundle.ImageTagSpec{busyboxTag})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `- image: "busybox:1.37"  # helper`) {
		t.Errorf("quoted rewrite = %s", out)
	}
}

func TestPinManifestImagesUntaggedWithoutTagFails(t *testing.T) {
	_, _, err := PinManifestImages([]byte(lppManifest), nil)
	if err == nil || !strings.Contains(err.Error(), "busybox") || !strings.Contains(err.Error(), "image_tags") {
		t.Fatalf("expected untagged image error, got %v", err)
	}
}

func TestPinManifestImagesStaleTagFails(t *testing.T) {
	tagged := strings.Replace(lppManifest, "image: busybox\n", "image: busybox:1.36\n", 1)
	_, _, err := PinManifestImages([]byte(tagged), []bundle.ImageTagSpec{busyboxTag})
	if err == nil || !strings.Contains(err.Error(), "no longer references") {
		t.Fatalf("expected stale image_tags error, got %v", err)
	}
}

func TestFetchManifest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0.0.24/deploy/local-path-storage.yaml" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(lppManifest))
	}))
	defer srv.Close()

	spec := bundle.ManifestSpec{
		Name:      "local-path-storage",
		URL:       srv.URL + "/{version}/deploy/local-path-storage.yaml",
		Version:   "v0.0.24",
		ImageTags: []bundle.ImageTagSpec{busyboxTag},
	}
	stage := t.TempDir()
	fm, err := FetchManifest(context.Background(), &Downloader{Client: srv.Client()}, spec, stage)
	if err != nil {
		t.Fatalf("FetchManifest: %v", err)
	}
	e := fm.Entry
	if e.Path != filepath.Join("manifests", "local-path-storage.yaml") || e.Version != "v0.0.24" || !strings.HasSuffix(e.URL, "/v0.0.24/deploy/local-path-storage.yaml") {
		t.Errorf("entry = %+v", e)
	}
	shipped, err := os.ReadFile(filepath.Join(stage, e.Path))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shipped), "image: busybox:1.37") {
		t.Errorf("staged manifest not rewritten:\n%s", shipped)
	}
	if e.SHA256 != bytesSHA256(shipped) || e.UpstreamSHA256 != bytesSHA256([]byte(lppManifest)) || e.SHA256 == e.UpstreamSHA256 {
		t.Errorf("hashes = %s / %s", e.SHA256, e.UpstreamSHA256)
	}
	if strings.Join(e.Images, ",") != "docker.io/library/busybox:1.37,docker.io/rancher/local-path-provisioner:v0.0.24" {
		t.Errorf("images = %v", e.Images)
	}
	pins := ManifestPins(fm)
	if len(pins) != 1 || pins[0].Value != e.SHA256 || !strings.Contains(pins[0].From, e.URL) {
		t.Errorf("pins = %+v", pins)
	}

	spec.Version = "v9.9.9"
	if _, err := FetchManifest(context.Background(), &Downloader{Client: srv.Client()}, spec, t.TempDir()); err == nil {
		t.Error("expected fetch error for a missing version")
	}
}

// TestManifestImageRefsEmbeddedMultiDocument verifies that every document
// of a multi-document YAML value in ConfigMap data is scanned, not only
// the first.
func TestManifestImageRefsEmbeddedMultiDocument(t *testing.T) {
	in := `kind: ConfigMap
apiVersion: v1
metadata:
  name: pods
data:
  pods.yaml: |-
    kind: Pod
    spec:
      containers:
      - image: ghcr.io/example/first:1
    ---
    kind: Pod
    spec:
      containers:
      - image: ghcr.io/example/second:2
`
	imgs, err := ManifestImageRefs([]byte(in))
	if err != nil {
		t.Fatalf("ManifestImageRefs: %v", err)
	}
	var raws []string
	for _, img := range imgs {
		raws = append(raws, img.Raw)
	}
	if strings.Join(raws, ",") != "ghcr.io/example/first:1,ghcr.io/example/second:2" {
		t.Errorf("images = %v", raws)
	}
}

// TestManifestImageRefsEmbeddedParseError verifies that an embedded
// YAML value that does not parse fails loudly instead of hiding images.
func TestManifestImageRefsEmbeddedParseError(t *testing.T) {
	in := "kind: ConfigMap\nmetadata:\n  name: c\ndata:\n  bad.yaml: \"a: [\"\n"
	if _, err := ManifestImageRefs([]byte(in)); err == nil || !strings.Contains(err.Error(), "ConfigMap/c data.bad.yaml") {
		t.Fatalf("expected parse error naming the embedded key, got %v", err)
	}
}
