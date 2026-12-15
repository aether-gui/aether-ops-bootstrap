package main

import (
	"strings"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/builder"
	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

func TestResolveImageRefsUnionsOnrampImages(t *testing.T) {
	spec := &bundle.ImagesSpec{
		AutoExtract: true,
		Extra:       []string{"docker.io/library/busybox:1.37"},
		Exclude:     []string{"docker.io/aetherproject/ueransim:rel-1.1.0"},
	}
	onramp := &builder.OnrampImageScan{Images: []string{
		"docker.io/aetherproject/ueransim:rel-1.1.0",
		"ghcr.io/omec-project/pod-init:rel-1.3.2",
	}}
	refs, err := resolveImageRefs(spec, nil, t.TempDir(), onramp)
	if err != nil {
		t.Fatalf("resolveImageRefs: %v", err)
	}
	got := strings.Join(refs, ",")
	if got != "ghcr.io/omec-project/pod-init:rel-1.3.2,docker.io/library/busybox:1.37" {
		t.Errorf("refs = %s", got)
	}

	// An explicit list ignores OnRamp images entirely.
	refs, err = resolveImageRefs(&bundle.ImagesSpec{List: []string{"a.io/b:1"}}, nil, t.TempDir(), onramp)
	if err != nil || strings.Join(refs, ",") != "a.io/b:1" {
		t.Errorf("list mode refs = %v, %v", refs, err)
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

func TestOnrampImagePins(t *testing.T) {
	scan := &builder.OnrampImageScan{
		Images:  []string{"ghcr.io/omec-project/pod-init:rel-1.3.2"},
		Sources: map[string][]string{"ghcr.io/omec-project/pod-init:rel-1.3.2": {"a.yml x_image", "b.yml y.image"}},
	}
	pins := onrampImagePins(scan)
	if len(pins) != 1 {
		t.Fatalf("pins = %+v", pins)
	}
	p := pins[0]
	if p.Name != "images[ghcr.io/omec-project/pod-init]" || p.Origin != bundle.PinInherited || p.From != "onramp a.yml x_image; b.yml y.image" {
		t.Errorf("pin = %+v", p)
	}
}

func hex64(c string) string { return strings.Repeat(c, 64) }
