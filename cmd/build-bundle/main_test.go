package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/builder"
	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

func TestResolveImageRefsUnionsOnrampImages(t *testing.T) {
	spec := &bundle.ImagesSpec{
		AutoExtract: true,
		Extra:       []string{"docker.io/library/busybox:1.37", "ghcr.io/omec-project/pod-init:rel-1.3.2"},
		Exclude:     []string{"docker.io/aetherproject/ueransim:rel-1.1.0"},
	}
	onramp := &builder.OnrampImageScan{
		Images: []string{
			"docker.io/aetherproject/ueransim:rel-1.1.0",
			"ghcr.io/omec-project/pod-init:rel-1.3.2",
		},
		Sources: map[string][]string{
			"docker.io/aetherproject/ueransim:rel-1.1.0": {"u.yml image"},
			"ghcr.io/omec-project/pod-init:rel-1.3.2":    {"a.yml x_image", "b.yml y.image"},
		},
	}
	refs, prov, err := resolveImageRefs(spec, nil, t.TempDir(), onramp, nil)
	if err != nil {
		t.Fatalf("resolveImageRefs: %v", err)
	}
	pins := imagePins(refs, prov)

	// The excluded OnRamp image must not appear; the image both OnRamp
	// and images.extra name keeps OnRamp provenance; the extra-only
	// image is recorded as a spec pin.
	want := []bundle.PinRecord{
		{Name: "images[docker.io/library/busybox]", Value: "docker.io/library/busybox:1.37", Origin: bundle.PinSpec, From: "images.extra"},
		{Name: "images[ghcr.io/omec-project/pod-init]", Value: "ghcr.io/omec-project/pod-init:rel-1.3.2", Origin: bundle.PinInherited, From: "onramp a.yml x_image; b.yml y.image"},
	}
	if len(pins) != len(want) {
		t.Fatalf("pins = %+v", pins)
	}
	for i := range want {
		if pins[i] != want[i] {
			t.Errorf("pins[%d] = %+v, want %+v", i, pins[i], want[i])
		}
	}
	for _, r := range refs {
		if r == "docker.io/aetherproject/ueransim:rel-1.1.0" {
			t.Error("excluded image still in resolved refs")
		}
	}
}

func TestResolveImageRefsListMode(t *testing.T) {
	spec := &bundle.ImagesSpec{List: []string{"a.io/b:1", "a.io/c:2"}, Exclude: []string{"a.io/c:2"}}
	onramp := &builder.OnrampImageScan{Images: []string{"ghcr.io/x/y:1"}}
	refs, prov, err := resolveImageRefs(spec, nil, t.TempDir(), onramp, nil)
	if err != nil {
		t.Fatal(err)
	}
	pins := imagePins(refs, prov)
	if len(pins) != 1 || pins[0].Value != "a.io/b:1" || pins[0].Origin != bundle.PinSpec || pins[0].From != "images.list" {
		t.Errorf("pins = %+v", pins)
	}
}

func TestResolveImageRefsChartProvenance(t *testing.T) {
	stage := t.TempDir()
	chartDir := filepath.Join(stage, "helm-charts", "c")
	if err := os.MkdirAll(chartDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("image: ghcr.io/omec-project/amf:rel-1.8.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	charts := []bundle.HelmChartsEntry{{Name: "c", Ref: "v6.1.8", Path: filepath.Join("helm-charts", "c")}}
	refs, prov, err := resolveImageRefs(&bundle.ImagesSpec{AutoExtract: true}, charts, stage, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pins := imagePins(refs, prov)
	if len(pins) != 1 || pins[0].Origin != bundle.PinInherited || pins[0].From != "helm chart c at v6.1.8" {
		t.Errorf("pins = %+v", pins)
	}
}

func TestImageRepo(t *testing.T) {
	cases := map[string]string{
		"ghcr.io/omec-project/pod-init:rel-1.3.2":        "ghcr.io/omec-project/pod-init",
		"registry.local:5000/x:1":                        "registry.local:5000/x",
		"registry.local:5000/x":                          "registry.local:5000/x",
		"docker.io/library/busybox@sha256:" + hex64("a"): "docker.io/library/busybox",
	}
	for in, want := range cases {
		if got := imageRepo(in); got != want {
			t.Errorf("imageRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

func hex64(c string) string { return strings.Repeat(c, 64) }

func TestResolveImageRefsManifestImages(t *testing.T) {
	fm := &builder.FetchedManifest{
		Entry: bundle.ManifestEntry{Name: "local-path-storage", Version: "v0.0.24"},
		Images: []builder.ManifestImage{
			{Ref: "docker.io/library/busybox:1.37", Raw: "busybox:1.37", Location: []string{"ConfigMap/c data.helperPod.yaml spec.containers.image"},
				Tag: &bundle.ImageTagSpec{Image: "busybox", Tag: "1.37", OverrideReason: "untagged upstream"}},
			{Ref: "docker.io/rancher/local-path-provisioner:v0.0.24", Raw: "rancher/local-path-provisioner:v0.0.24", Location: []string{"Deployment/d spec.template.spec.containers.image"}},
		},
	}
	refs, prov, err := resolveImageRefs(&bundle.ImagesSpec{AutoExtract: true}, nil, t.TempDir(), nil, []*builder.FetchedManifest{fm})
	if err != nil {
		t.Fatal(err)
	}
	pins := imagePins(refs, prov)
	if len(pins) != 2 {
		t.Fatalf("pins = %+v", pins)
	}
	bb, lpp := pins[0], pins[1]
	if bb.Origin != bundle.PinOverride || bb.Inherited != "busybox (untagged)" || bb.Reason != "untagged upstream" || !strings.HasPrefix(bb.From, "manifest local-path-storage v0.0.24: ConfigMap/c") {
		t.Errorf("busybox pin = %+v", bb)
	}
	if lpp.Origin != bundle.PinInherited || lpp.Reason != "" {
		t.Errorf("provisioner pin = %+v", lpp)
	}

	// An excluded manifest image is not bundled and gets no pin.
	refs, prov, err = resolveImageRefs(&bundle.ImagesSpec{AutoExtract: true, Exclude: []string{"docker.io/library/busybox:1.37"}}, nil, t.TempDir(), nil, []*builder.FetchedManifest{fm})
	if err != nil {
		t.Fatal(err)
	}
	if pins := imagePins(refs, prov); len(pins) != 1 {
		t.Errorf("pins after exclude = %+v", pins)
	}
}
