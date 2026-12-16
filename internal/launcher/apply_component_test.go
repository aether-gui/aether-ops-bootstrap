package launcher

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/aether-gui/aether-ops-bootstrap/internal/components"
	"github.com/aether-gui/aether-ops-bootstrap/internal/state"
)

// applyStub is a Component whose Apply returns a fixed error.
type applyStub struct {
	applyErr error
}

func (a *applyStub) Name() string                             { return "stub" }
func (a *applyStub) DesiredVersion(_ *bundle.Manifest) string { return "" }
func (a *applyStub) CurrentVersion(_ *state.State) string     { return "" }
func (a *applyStub) Plan(_, _ string) (components.Plan, error) {
	return components.Plan{}, nil
}
func (a *applyStub) Apply(_ context.Context, _ components.Plan) error { return a.applyErr }

func TestApplyComponentRecordsSuccess(t *testing.T) {
	st := &state.State{}
	if err := applyComponent(context.Background(), &applyStub{}, components.Plan{}, "1.0", st); err != nil {
		t.Fatalf("applyComponent: %v", err)
	}
	if got := st.Components["stub"].Version; got != "1.0" {
		t.Errorf("recorded version = %q, want %q", got, "1.0")
	}
}

func TestApplyComponentDoesNotRecordSkip(t *testing.T) {
	st := &state.State{Components: map[string]state.ComponentState{
		"stub":  {Version: "0.9"},
		"other": {Version: "1.0"},
	}}
	skip := fmt.Errorf("%w: prerequisite missing", components.ErrSkipped)
	if err := applyComponent(context.Background(), &applyStub{applyErr: skip}, components.Plan{}, "1.0", st); err != nil {
		t.Fatalf("applyComponent returned %v for a skip, want nil", err)
	}
	if rec, ok := st.Components["stub"]; ok {
		t.Errorf("component still recorded after skip: %+v", rec)
	}
	if got := st.Components["other"].Version; got != "1.0" {
		t.Errorf("unrelated component version = %q after skip, want %q", got, "1.0")
	}
}

// A repair run re-applies a component already recorded at the desired
// version. If that apply is skipped, the stale record must not survive:
// otherwise a later same-version run sees current == desired and never
// applies the component.
func TestApplyComponentSkipDuringRepairClearsMatchingRecord(t *testing.T) {
	st := &state.State{Components: map[string]state.ComponentState{
		"stub": {Version: "1.0"},
	}}
	skip := fmt.Errorf("%w: prerequisite missing", components.ErrSkipped)
	if err := applyComponent(context.Background(), &applyStub{applyErr: skip}, components.Plan{}, "1.0", st); err != nil {
		t.Fatalf("applyComponent returned %v for a skip, want nil", err)
	}
	if got := st.Components["stub"].Version; got == "1.0" {
		t.Errorf("recorded version = %q after skipped repair, want record cleared so a later run re-applies", got)
	}
}

func TestApplyComponentDoesNotRecordFailure(t *testing.T) {
	st := &state.State{}
	boom := errors.New("boom")
	err := applyComponent(context.Background(), &applyStub{applyErr: boom}, components.Plan{}, "1.0", st)
	if !errors.Is(err, boom) {
		t.Fatalf("applyComponent error = %v, want %v", err, boom)
	}
	if _, ok := st.Components["stub"]; ok {
		t.Errorf("component recorded after failed Apply: %+v", st.Components["stub"])
	}
}
