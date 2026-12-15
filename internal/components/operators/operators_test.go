package operators

import (
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/aether-gui/aether-ops-bootstrap/internal/state"
)

func TestName(t *testing.T) {
	c := New("/tmp/extract", nil)
	if got := c.Name(); got != "operators" {
		t.Errorf("Name() = %q, want %q", got, "operators")
	}
}

func TestDesiredVersion_NoManifest(t *testing.T) {
	c := New("/tmp/extract", nil)
	if got := c.DesiredVersion(nil); got != "" {
		t.Errorf("DesiredVersion with nil manifest = %q, want empty", got)
	}
}

func TestDesiredVersion_NoOperatorCharts(t *testing.T) {
	m := &bundle.Manifest{
		Components: bundle.ComponentList{
			HelmCharts: []bundle.HelmChartsEntry{
				{Name: "sdcore-helm-charts", ResolvedSHA: "abc123def456"},
			},
		},
	}
	c := New("/tmp/extract", m)
	if got := c.DesiredVersion(m); got != "" {
		t.Errorf("DesiredVersion with only sdcore chart = %q, want empty", got)
	}
}

func TestDesiredVersion_WithOperatorCharts(t *testing.T) {
	m := &bundle.Manifest{
		Components: bundle.ComponentList{
			HelmCharts: []bundle.HelmChartsEntry{
				{Name: "sdcore-helm-charts", ResolvedSHA: "abc123def456"},
				{Name: "mongodb-kubernetes", ResolvedSHA: "aaa111bbb222ccc333"},
				{Name: "strimzi-kafka-operator", ResolvedSHA: "ddd444eee555fff666"},
			},
		},
	}
	c := New("/tmp/extract", m)
	got := c.DesiredVersion(m)
	want := "mongodb-kubernetes=aaa111bbb222,strimzi-kafka-operator=ddd444eee555"
	if got != want {
		t.Errorf("DesiredVersion = %q, want %q", got, want)
	}
}

func TestCurrentVersion_Empty(t *testing.T) {
	c := New("/tmp/extract", nil)
	s := &state.State{}
	if got := c.CurrentVersion(s); got != "" {
		t.Errorf("CurrentVersion on empty state = %q, want empty", got)
	}
}

func TestCurrentVersion_Recorded(t *testing.T) {
	c := New("/tmp/extract", nil)
	s := &state.State{
		Components: map[string]state.ComponentState{
			"operators": {Version: "v1"},
		},
	}
	if got := c.CurrentVersion(s); got != "v1" {
		t.Errorf("CurrentVersion = %q, want %q", got, "v1")
	}
}

func TestPlan_NoOp_NoCharts(t *testing.T) {
	c := New("/tmp/extract", &bundle.Manifest{})
	plan, err := c.Plan("", "")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NoOp {
		t.Error("expected NoOp when desired version is empty")
	}
}

func TestPlan_NoOp_SameVersion(t *testing.T) {
	m := &bundle.Manifest{
		Components: bundle.ComponentList{
			HelmCharts: []bundle.HelmChartsEntry{
				{Name: "mongodb-kubernetes", ResolvedSHA: "aaa111bbb222ccc333"},
			},
		},
	}
	c := New("/tmp/extract", m)
	plan, err := c.Plan("mongodb-kubernetes=aaa111bbb222", "mongodb-kubernetes=aaa111bbb222")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NoOp {
		t.Error("expected NoOp when current == desired")
	}
}

func lppBundle() *bundle.Manifest {
	return &bundle.Manifest{
		Components: bundle.ComponentList{
			HelmCharts: []bundle.HelmChartsEntry{
				{Name: "mongodb-kubernetes", ResolvedSHA: "aaa111bbb222ccc333"},
			},
			Manifests: []bundle.ManifestEntry{
				{Name: "local-path-storage", Path: "manifests/local-path-storage.yaml", SHA256: "9d65ec999349f21f49"},
			},
		},
	}
}

func TestDesiredVersion_IncludesLocalPathManifest(t *testing.T) {
	m := lppBundle()
	c := New("/tmp/extract", m)
	want := "mongodb-kubernetes=aaa111bbb222,local-path-storage=9d65ec999349"
	if got := c.DesiredVersion(m); got != want {
		t.Errorf("DesiredVersion = %q, want %q", got, want)
	}
}

func TestPlan_LocalPathFromBundledManifest(t *testing.T) {
	c := New("/tmp/extract", lppBundle())
	plan, err := c.Plan("", "x")
	if err != nil {
		t.Fatal(err)
	}
	if plan.NoOp || len(plan.Actions) != 2 || plan.Actions[0].Description != "install local-path-provisioner StorageClass" {
		t.Errorf("plan = %+v", plan)
	}

	// Without a bundled manifest there is nothing to stage or apply.
	m := lppBundle()
	m.Components.Manifests = nil
	plan, err = New("/tmp/extract", m).Plan("", "x")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan.Actions {
		if a.Description == "install local-path-provisioner StorageClass" {
			t.Error("unexpected local-path-provisioner action without a bundled manifest")
		}
	}
}

func TestShouldApplyLocalPath(t *testing.T) {
	cases := []struct {
		defaults []string
		want     bool
	}{
		{nil, true},                            // fresh cluster: install
		{[]string{"local-path"}, true},         // installed earlier: reapply so upgrades land
		{[]string{"ceph-rbd"}, false},          // operator-managed default: leave alone
		{[]string{"local-path", "nfs"}, false}, // another default present: leave alone
	}
	for _, c := range cases {
		if got := shouldApplyLocalPath(c.defaults); got != c.want {
			t.Errorf("shouldApplyLocalPath(%v) = %v, want %v", c.defaults, got, c.want)
		}
	}
}
