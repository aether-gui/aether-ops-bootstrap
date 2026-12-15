package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
)

const (
	testOnrampRepo = "https://github.com/opennetworkinglab/aether-onramp.git"
	testOnrampRef  = "9a015eb4eb788baa4db34da9f522e4e80f0d24f2"
	oldOnrampRef   = "fe0c5d4a86c7eece16e44b510727a91862df6705"
)

func testVersionsJSON(ref string) string {
	return `{"schema_version":1,"aether_ops":{"version":"1.0.7","commit":"af222a73d5d26f923798cf034991aea18aab9eeb"},` +
		`"onramp":{"repo":"` + testOnrampRepo + `","ref":"` + ref + `"}}`
}

func mustVersions(t *testing.T) *AetherOpsVersions {
	t.Helper()
	v, err := ParseAetherOpsVersions([]byte(testVersionsJSON(testOnrampRef)))
	if err != nil {
		t.Fatalf("ParseAetherOpsVersions: %v", err)
	}
	return v
}

func TestParseAetherOpsVersions(t *testing.T) {
	v := mustVersions(t)
	if v.OnRamp.Repo != testOnrampRepo || v.OnRamp.Ref != testOnrampRef {
		t.Errorf("onramp = %+v", v.OnRamp)
	}
	if v.AetherOps.Version != "1.0.7" {
		t.Errorf("aether_ops.version = %q", v.AetherOps.Version)
	}

	for name, doc := range map[string]string{
		"unknown schema": `{"schema_version":2,"onramp":{"repo":"r","ref":"x"}}`,
		"missing ref":    `{"schema_version":1,"onramp":{"repo":"r"}}`,
		"not json":       `not json`,
	} {
		if _, err := ParseAetherOpsVersions([]byte(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestResolvePin(t *testing.T) {
	base := pinInput{
		Name: "rke2.version", Field: "rke2.version", ReasonField: "rke2.override_reason",
		From: "onramp vars/main.yml k8s.rke2.version",
	}
	tests := []struct {
		name       string
		mod        func(*pinInput)
		wantValue  string
		wantOrigin string
		wantErr    []string // substrings of the error
	}{
		{
			name:       "inherits when spec is silent",
			mod:        func(in *pinInput) { in.Inherited = "v1" },
			wantValue:  "v1",
			wantOrigin: bundle.PinInherited,
		},
		{
			name:       "redundant equal pin counts as inherited",
			mod:        func(in *pinInput) { in.Inherited, in.Explicit = "v1", "v1" },
			wantValue:  "v1",
			wantOrigin: bundle.PinInherited,
		},
		{
			name:    "override without reason fails naming both values",
			mod:     func(in *pinInput) { in.Inherited, in.Explicit = "v1", "v2" },
			wantErr: []string{`"v2"`, `"v1"`, "rke2.override_reason", "onramp vars/main.yml k8s.rke2.version"},
		},
		{
			name: "override with reason",
			mod: func(in *pinInput) {
				in.Inherited, in.Explicit, in.Reason = "v1", "v2", "CVE fix"
			},
			wantValue:  "v2",
			wantOrigin: bundle.PinOverride,
		},
		{
			name:    "nothing inherited and nothing set",
			mod:     func(in *pinInput) { in.NoInheritNote = "the key is absent" },
			wantErr: []string{"states no value", "the key is absent", "rke2.version"},
		},
		{
			name:    "nothing inherited, explicit without reason",
			mod:     func(in *pinInput) { in.Explicit = "v2" },
			wantErr: []string{"override", "rke2.override_reason"},
		},
		{
			name:       "nothing inherited, explicit with reason",
			mod:        func(in *pinInput) { in.Explicit, in.Reason = "v2", "unpinned upstream" },
			wantValue:  "v2",
			wantOrigin: bundle.PinOverride,
		},
		{
			name:       "no lower layer: spec value needs no reason",
			mod:        func(in *pinInput) { in.Explicit, in.ReasonOptional = "v2", true },
			wantValue:  "v2",
			wantOrigin: bundle.PinSpec,
		},
		{
			name:    "no lower layer: value still required",
			mod:     func(in *pinInput) { in.ReasonOptional = true },
			wantErr: []string{"nothing to inherit", "set rke2.version"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base
			tt.mod(&in)
			v, rec, err := resolvePin(in)
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("expected error, got value %q", v)
				}
				for _, sub := range tt.wantErr {
					if !strings.Contains(err.Error(), sub) {
						t.Errorf("error %q missing %q", err, sub)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if v != tt.wantValue || rec.Value != tt.wantValue {
				t.Errorf("value = %q (record %q), want %q", v, rec.Value, tt.wantValue)
			}
			if rec.Origin != tt.wantOrigin {
				t.Errorf("origin = %q, want %q", rec.Origin, tt.wantOrigin)
			}
			if rec.Origin == bundle.PinOverride {
				if rec.Reason != in.Reason || rec.Inherited != in.Inherited {
					t.Errorf("override record = %+v", rec)
				}
			}
		})
	}
}

func TestSameGitRef(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{testOnrampRef, testOnrampRef, true},
		{"9a015eb", testOnrampRef, true},
		{testOnrampRef, "9a015eb4", true},
		{"9a015e", testOnrampRef, false}, // too short to be a SHA prefix
		{oldOnrampRef, testOnrampRef, false},
		{"main", "main", true},
		{"v6.1.8", "v6.1.7", false},
	}
	for _, c := range cases {
		if got := sameGitRef(c.a, c.b); got != c.want {
			t.Errorf("sameGitRef(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	if !sameGitRepo(testOnrampRepo, "https://github.com/opennetworkinglab/aether-onramp/") {
		t.Error("sameGitRepo should ignore .git and trailing slash")
	}
}

func onrampSpec(o *bundle.OnrampSpec) *bundle.Spec {
	return &bundle.Spec{
		AetherOps: &bundle.AetherOpsSpec{Version: "v1.0.7"},
		Onramp:    o,
	}
}

func TestResolveOnrampSourceInherits(t *testing.T) {
	spec := onrampSpec(&bundle.OnrampSpec{})
	recs, err := ResolveOnrampSource(spec, mustVersions(t))
	if err != nil {
		t.Fatalf("ResolveOnrampSource: %v", err)
	}
	if spec.Onramp.Repo != testOnrampRepo || spec.Onramp.Ref != testOnrampRef {
		t.Errorf("onramp = %s @ %s", spec.Onramp.Repo, spec.Onramp.Ref)
	}
	if len(recs) != 2 {
		t.Fatalf("records = %+v", recs)
	}
	for _, r := range recs {
		if r.Origin != bundle.PinInherited || !strings.Contains(r.From, "aether-ops v1.0.7 versions.json") {
			t.Errorf("record = %+v", r)
		}
	}
}

func TestResolveOnrampSourceOverrideNeedsReason(t *testing.T) {
	spec := onrampSpec(&bundle.OnrampSpec{Ref: oldOnrampRef})
	_, err := ResolveOnrampSource(spec, mustVersions(t))
	if err == nil {
		t.Fatal("expected error for an override without reason")
	}
	for _, sub := range []string{oldOnrampRef, testOnrampRef, "onramp.override_reason"} {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("error %q missing %q", err, sub)
		}
	}

	spec = onrampSpec(&bundle.OnrampSpec{Ref: oldOnrampRef, OverrideReason: "validating the previous OnRamp"})
	recs, err := ResolveOnrampSource(spec, mustVersions(t))
	if err != nil {
		t.Fatalf("override with reason: %v", err)
	}
	if spec.Onramp.Ref != oldOnrampRef {
		t.Errorf("ref = %q", spec.Onramp.Ref)
	}
	var refRec bundle.PinRecord
	for _, r := range recs {
		if r.Name == "onramp.ref" {
			refRec = r
		}
	}
	if refRec.Origin != bundle.PinOverride || refRec.Inherited != testOnrampRef || refRec.Reason == "" {
		t.Errorf("ref record = %+v", refRec)
	}
}

func TestResolveOnrampSourceShortSHAMatches(t *testing.T) {
	spec := onrampSpec(&bundle.OnrampSpec{Ref: "9a015eb"})
	if _, err := ResolveOnrampSource(spec, mustVersions(t)); err != nil {
		t.Fatalf("short SHA of the inherited ref must not count as an override: %v", err)
	}
}

func TestResolveOnrampSourceForkNeedsReason(t *testing.T) {
	spec := onrampSpec(&bundle.OnrampSpec{Repo: "https://github.com/example/aether-onramp.git"})
	_, err := ResolveOnrampSource(spec, mustVersions(t))
	if err == nil || !strings.Contains(err.Error(), "onramp.repo") {
		t.Fatalf("expected onramp.repo override error, got %v", err)
	}
}

func TestResolveOnrampSourceOldReleaseWithoutVersions(t *testing.T) {
	// No ref: the error explains the release predates versions.json.
	spec := onrampSpec(&bundle.OnrampSpec{})
	_, err := ResolveOnrampSource(spec, nil)
	if err == nil {
		t.Fatal("expected error when the release has no versions.json and the spec has no ref")
	}
	for _, sub := range []string{"versions.json", "onramp.ref", "onramp.override_reason"} {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("error %q missing %q", err, sub)
		}
	}

	// Ref without reason is still rejected.
	spec = onrampSpec(&bundle.OnrampSpec{Ref: oldOnrampRef})
	if _, err := ResolveOnrampSource(spec, nil); err == nil {
		t.Fatal("expected error for a ref without reason")
	}

	// Ref with reason: accepted, repo defaults to upstream.
	spec = onrampSpec(&bundle.OnrampSpec{Ref: oldOnrampRef, OverrideReason: "aether-ops v1.0.6 predates versions.json"})
	recs, err := ResolveOnrampSource(spec, nil)
	if err != nil {
		t.Fatalf("ref with reason: %v", err)
	}
	if spec.Onramp.Repo != defaultOnrampRepo || spec.Onramp.Ref != oldOnrampRef {
		t.Errorf("onramp = %s @ %s", spec.Onramp.Repo, spec.Onramp.Ref)
	}
	for _, r := range recs {
		if r.Origin != bundle.PinOverride || r.Reason == "" {
			t.Errorf("record = %+v", r)
		}
	}
}

func TestResolveOnrampSourceWithoutAetherOps(t *testing.T) {
	spec := &bundle.Spec{Onramp: &bundle.OnrampSpec{Repo: testOnrampRepo, Ref: oldOnrampRef}}
	recs, err := ResolveOnrampSource(spec, nil)
	if err != nil {
		t.Fatalf("ResolveOnrampSource: %v", err)
	}
	for _, r := range recs {
		if r.Origin != bundle.PinSpec {
			t.Errorf("record = %+v, want origin spec", r)
		}
	}

	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{Repo: testOnrampRepo}}
	if _, err := ResolveOnrampSource(spec, nil); err == nil || !strings.Contains(err.Error(), "onramp.ref") {
		t.Fatalf("expected missing onramp.ref error, got %v", err)
	}
}

// onrampPinFixture is a reduced OnRamp tree carrying the values the
// bundle inherits.
func onrampPinFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"vars/main.yml": `k8s:
  rke2:
    version: v1.36.4+rke2r1
  helm:
    version: v3.20.0
core:
  helm:
    chart_ref: oci://ghcr.io/omec-project/sd-core
    chart_version: 6.1.8
`,
		"deps/5gc/roles/core/defaults/main.yml": `core:
  mongodb:
    operator:
      helm:
        chart_version: ""   # empty = latest
      lpp:
        version: v0.0.24
  kafka:
    operator:
      helm:
        chart_version: "1.3.0"
`,
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadOnrampValue(t *testing.T) {
	dir := onrampPinFixture(t)
	v, found, err := ReadOnrampValue(dir, bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "core.helm.chart_version"})
	if err != nil || !found || v != "6.1.8" {
		t.Errorf("chart_version = %q, %v, %v", v, found, err)
	}
	v, found, err = ReadOnrampValue(dir, bundle.OnrampValueRef{OnrampFile: "deps/5gc/roles/core/defaults/main.yml", Key: "core.mongodb.operator.helm.chart_version"})
	if err != nil || !found || v != "" {
		t.Errorf("empty value = %q, %v, %v", v, found, err)
	}
	_, found, err = ReadOnrampValue(dir, bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "k8s.missing.version"})
	if err != nil || found {
		t.Errorf("missing key: found=%v err=%v", found, err)
	}
	if _, _, err := ReadOnrampValue(dir, bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "k8s.rke2"}); err == nil {
		t.Error("expected error for a mapping value")
	}
	if _, _, err := ReadOnrampValue(dir, bundle.OnrampValueRef{OnrampFile: "vars/nope.yml", Key: "a"}); err == nil {
		t.Error("expected error for a missing file")
	}
}

func chartSpecs() []bundle.HelmChartsSpec {
	return []bundle.HelmChartsSpec{
		{
			Name: "sdcore-helm-charts", Repo: "https://example.com/sdcore.git",
			RefFrom: &bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "core.helm.chart_version", Format: "v{value}"},
		},
		{
			Name: "mongodb-kubernetes", Repo: "https://example.com/mongodb.git",
			RefFrom:        &bundle.OnrampValueRef{OnrampFile: "deps/5gc/roles/core/defaults/main.yml", Key: "core.mongodb.operator.helm.chart_version"},
			Ref:            "1.15.0",
			OverrideReason: "OnRamp leaves the MongoDB operator chart unpinned",
		},
		{
			Name: "strimzi-kafka-operator", Repo: "https://example.com/strimzi.git",
			RefFrom: &bundle.OnrampValueRef{OnrampFile: "deps/5gc/roles/core/defaults/main.yml", Key: "core.kafka.operator.helm.chart_version"},
		},
		{Name: "extra", Repo: "https://example.com/extra.git", Ref: "v1"},
	}
}

func TestResolveOnrampPinsInherits(t *testing.T) {
	dir := onrampPinFixture(t)
	spec := &bundle.Spec{
		RKE2:       &bundle.RKE2Spec{},
		Helm:       &bundle.HelmSpec{},
		Onramp:     &bundle.OnrampSpec{},
		HelmCharts: chartSpecs(),
	}
	recs, err := ResolveOnrampPins(spec, dir)
	if err != nil {
		t.Fatalf("ResolveOnrampPins: %v", err)
	}
	if spec.RKE2.Version != "v1.36.4+rke2r1" {
		t.Errorf("rke2.version = %q", spec.RKE2.Version)
	}
	if spec.Helm.Version != "v3.20.0" {
		t.Errorf("helm.version = %q", spec.Helm.Version)
	}
	wantRefs := map[string]string{
		"sdcore-helm-charts":     "v6.1.8",
		"mongodb-kubernetes":     "1.15.0",
		"strimzi-kafka-operator": "1.3.0",
		"extra":                  "v1",
	}
	for _, hc := range spec.HelmCharts {
		if hc.Ref != wantRefs[hc.Name] {
			t.Errorf("%s ref = %q, want %q", hc.Name, hc.Ref, wantRefs[hc.Name])
		}
	}

	byName := map[string]bundle.PinRecord{}
	for _, r := range recs {
		byName[r.Name] = r
	}
	wantOrigins := map[string]string{
		"rke2.version":                            bundle.PinInherited,
		"helm.version":                            bundle.PinInherited,
		"helm_charts[sdcore-helm-charts].ref":     bundle.PinInherited,
		"helm_charts[mongodb-kubernetes].ref":     bundle.PinOverride,
		"helm_charts[strimzi-kafka-operator].ref": bundle.PinInherited,
		"helm_charts[extra].ref":                  bundle.PinSpec,
	}
	for name, origin := range wantOrigins {
		if byName[name].Origin != origin {
			t.Errorf("%s origin = %q, want %q (record %+v)", name, byName[name].Origin, origin, byName[name])
		}
	}
	if got := byName["rke2.version"].From; got != "onramp vars/main.yml k8s.rke2.version" {
		t.Errorf("rke2 from = %q", got)
	}
	if got := byName["helm_charts[mongodb-kubernetes].ref"].Reason; got == "" {
		t.Error("mongodb override must record its reason")
	}
}

func TestResolveOnrampPinsOverrides(t *testing.T) {
	dir := onrampPinFixture(t)

	spec := &bundle.Spec{RKE2: &bundle.RKE2Spec{Version: "v1.35.0+rke2r1"}, Onramp: &bundle.OnrampSpec{}}
	_, err := ResolveOnrampPins(spec, dir)
	if err == nil || !strings.Contains(err.Error(), "v1.35.0+rke2r1") || !strings.Contains(err.Error(), "v1.36.4+rke2r1") {
		t.Fatalf("expected rke2 override error naming both versions, got %v", err)
	}

	spec.RKE2.OverrideReason = "pinned to the RKE2 the site certified"
	recs, err := ResolveOnrampPins(spec, dir)
	if err != nil {
		t.Fatalf("override with reason: %v", err)
	}
	if spec.RKE2.Version != "v1.35.0+rke2r1" || recs[0].Origin != bundle.PinOverride || recs[0].Inherited != "v1.36.4+rke2r1" {
		t.Errorf("rke2 = %q record %+v", spec.RKE2.Version, recs[0])
	}

	spec = &bundle.Spec{Helm: &bundle.HelmSpec{Version: "v3.19.0"}, Onramp: &bundle.OnrampSpec{}}
	if _, err := ResolveOnrampPins(spec, dir); err == nil || !strings.Contains(err.Error(), "helm.override_reason") {
		t.Fatalf("expected helm override error, got %v", err)
	}

	charts := chartSpecs()
	charts[0].Ref = "v6.1.7"
	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{}, HelmCharts: charts}
	_, err = ResolveOnrampPins(spec, dir)
	if err == nil || !strings.Contains(err.Error(), `"v6.1.7"`) || !strings.Contains(err.Error(), `"v6.1.8"`) {
		t.Fatalf("expected sdcore override error naming both refs, got %v", err)
	}
}

func TestResolveOnrampPinsEmptyOnrampValueNeedsReason(t *testing.T) {
	dir := onrampPinFixture(t)
	charts := chartSpecs()

	// No ref at all.
	charts[1].Ref, charts[1].OverrideReason = "", ""
	spec := &bundle.Spec{Onramp: &bundle.OnrampSpec{}, HelmCharts: charts}
	_, err := ResolveOnrampPins(spec, dir)
	if err == nil || !strings.Contains(err.Error(), "unpinned") || !strings.Contains(err.Error(), "helm_charts[mongodb-kubernetes].override_reason") {
		t.Fatalf("expected unpinned error, got %v", err)
	}

	// Ref without reason.
	charts = chartSpecs()
	charts[1].OverrideReason = ""
	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{}, HelmCharts: charts}
	if _, err := ResolveOnrampPins(spec, dir); err == nil {
		t.Fatal("expected error for a ref without reason when OnRamp states no value")
	}
}

func TestResolveOnrampPinsWithoutOnramp(t *testing.T) {
	spec := &bundle.Spec{
		RKE2:       &bundle.RKE2Spec{Version: "v1.36.4+rke2r1"},
		Helm:       &bundle.HelmSpec{Version: "v3.20.0"},
		HelmCharts: []bundle.HelmChartsSpec{{Name: "c", Repo: "r", Ref: "v1"}},
	}
	recs, err := ResolveOnrampPins(spec, "")
	if err != nil {
		t.Fatalf("ResolveOnrampPins: %v", err)
	}
	for _, r := range recs {
		if r.Origin != bundle.PinSpec {
			t.Errorf("record = %+v, want origin spec", r)
		}
	}
}

func TestOnrampValueRefApply(t *testing.T) {
	if got := (bundle.OnrampValueRef{Format: "v{value}"}).Apply("6.1.8"); got != "v6.1.8" {
		t.Errorf("Apply = %q", got)
	}
	if got := (bundle.OnrampValueRef{}).Apply("1.3.0"); got != "1.3.0" {
		t.Errorf("default Apply = %q", got)
	}
}

// TestResolveOnrampPinsAbsentKeyIsError guards against a renamed or
// misspelled ref_from key being mistaken for an unpinned value, which
// would let an existing override pass without comparison.
func TestResolveOnrampPinsAbsentKeyIsError(t *testing.T) {
	dir := onrampPinFixture(t)

	charts := chartSpecs()
	charts[1].RefFrom.Key = "core.mongodb.operator.helm.chart_versoin"
	spec := &bundle.Spec{Onramp: &bundle.OnrampSpec{}, HelmCharts: charts}
	_, err := ResolveOnrampPins(spec, dir)
	if err == nil {
		t.Fatal("expected error for an absent ref_from key even with ref and override_reason set")
	}
	for _, sub := range []string{"deps/5gc/roles/core/defaults/main.yml", "core.mongodb.operator.helm.chart_versoin"} {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("error %q missing %q", err, sub)
		}
	}

	// rke2/helm inheritance goes through the same path.
	if err := os.WriteFile(filepath.Join(dir, "vars", "main.yml"), []byte("k8s:\n  helm:\n    version: v3.20.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	spec = &bundle.Spec{RKE2: &bundle.RKE2Spec{Version: "v1.36.4+rke2r1", OverrideReason: "x"}, Onramp: &bundle.OnrampSpec{}}
	_, err = ResolveOnrampPins(spec, dir)
	if err == nil || !strings.Contains(err.Error(), "vars/main.yml") || !strings.Contains(err.Error(), "k8s.rke2.version") {
		t.Fatalf("expected absent k8s.rke2.version error, got %v", err)
	}
}

func lppManifestSpec() bundle.ManifestSpec {
	return bundle.ManifestSpec{
		Name: "local-path-storage",
		URL:  "https://example.com/{version}/local-path-storage.yaml",
		VersionFrom: &bundle.OnrampValueRef{
			OnrampFile: "deps/5gc/roles/core/defaults/main.yml",
			Key:        "core.mongodb.operator.lpp.version",
		},
	}
}

func TestResolveOnrampPinsManifestVersion(t *testing.T) {
	dir := onrampPinFixture(t)
	spec := &bundle.Spec{Onramp: &bundle.OnrampSpec{}, Manifests: []bundle.ManifestSpec{lppManifestSpec()}}
	recs, err := ResolveOnrampPins(spec, dir)
	if err != nil {
		t.Fatalf("ResolveOnrampPins: %v", err)
	}
	if spec.Manifests[0].Version != "v0.0.24" {
		t.Errorf("version = %q", spec.Manifests[0].Version)
	}
	if len(recs) != 1 || recs[0].Name != "manifests[local-path-storage].version" || recs[0].Origin != bundle.PinInherited {
		t.Errorf("records = %+v", recs)
	}

	m := lppManifestSpec()
	m.Version = "v0.0.30"
	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{}, Manifests: []bundle.ManifestSpec{m}}
	if _, err := ResolveOnrampPins(spec, dir); err == nil || !strings.Contains(err.Error(), "manifests[local-path-storage].override_reason") {
		t.Fatalf("expected override error, got %v", err)
	}

	m.OverrideReason = "needs a fix from v0.0.30"
	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{}, Manifests: []bundle.ManifestSpec{m}}
	recs, err = ResolveOnrampPins(spec, dir)
	if err != nil || recs[0].Origin != bundle.PinOverride || recs[0].Inherited != "v0.0.24" {
		t.Fatalf("override with reason: %+v, %v", recs, err)
	}

	m = lppManifestSpec()
	m.VersionFrom.Key = "core.mongodb.operator.lpp.verison"
	spec = &bundle.Spec{Onramp: &bundle.OnrampSpec{}, Manifests: []bundle.ManifestSpec{m}}
	if _, err := ResolveOnrampPins(spec, dir); err == nil || !strings.Contains(err.Error(), "lpp.verison") {
		t.Fatalf("expected absent key error, got %v", err)
	}
}
