package dockerimages

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/aether-gui/aether-ops-bootstrap/internal/components"
	"github.com/aether-gui/aether-ops-bootstrap/internal/state"
	"github.com/aether-gui/aether-ops-bootstrap/internal/systemd"
)

var _ components.Component = (*Component)(nil)

func TestName(t *testing.T) {
	c := New("", nil)
	if c.Name() != "dockerimages" {
		t.Errorf("Name() = %q, want %q", c.Name(), "dockerimages")
	}
}

func TestDesiredVersionEmptyWhenNoImages(t *testing.T) {
	c := New("", nil)

	// Manifest with no Images entry: empty.
	if v := c.DesiredVersion(&bundle.Manifest{BundleVersion: "1.0"}); v != "" {
		t.Errorf("DesiredVersion with no Images = %q, want empty", v)
	}

	// Empty Images list: empty (so Plan stays a NoOp).
	m := &bundle.Manifest{
		BundleVersion: "1.0",
		Components:    bundle.ComponentList{Images: &bundle.ImagesEntry{}},
	}
	if v := c.DesiredVersion(m); v != "" {
		t.Errorf("DesiredVersion with empty Images = %q, want empty", v)
	}
}

func TestDesiredVersionReturnsBundleVersion(t *testing.T) {
	c := New("", nil)
	m := &bundle.Manifest{
		BundleVersion: "2026.05.05.4",
		Components: bundle.ComponentList{
			Images: &bundle.ImagesEntry{
				Images: []bundle.ImageArtifact{
					{Ref: "ghcr.io/example/x:v1", Path: "images/x.tar"},
				},
			},
		},
	}
	if v := c.DesiredVersion(m); v != "2026.05.05.4" {
		t.Errorf("DesiredVersion = %q, want %q", v, "2026.05.05.4")
	}
}

func TestPlanNoOpWhenAtDesired(t *testing.T) {
	m := &bundle.Manifest{
		BundleVersion: "1.0",
		Components: bundle.ComponentList{
			Images: &bundle.ImagesEntry{
				Images: []bundle.ImageArtifact{{Ref: "x:v1", Path: "images/x.tar"}},
			},
		},
	}
	c := New("", m)
	plan, err := c.Plan("1.0", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NoOp || len(plan.Actions) != 0 {
		t.Errorf("expected NoOp plan when current==desired, got %+v", plan)
	}
}

func TestPlanProducesActionWhenWorkPending(t *testing.T) {
	m := &bundle.Manifest{
		BundleVersion: "1.0",
		Components: bundle.ComponentList{
			Images: &bundle.ImagesEntry{
				Images: []bundle.ImageArtifact{
					{Ref: "x:v1", Path: "images/x.tar"},
					{Ref: "y:v2", Path: "images/y.tar"},
				},
			},
		},
	}
	c := New("/tmp/extract", m)
	plan, err := c.Plan("", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if plan.NoOp {
		t.Fatal("expected non-NoOp plan when there's work to do")
	}
	if len(plan.Actions) != 1 {
		t.Errorf("expected 1 batched action, got %d", len(plan.Actions))
	}
}

func TestCurrentVersionFromState(t *testing.T) {
	c := New("", nil)
	s := &state.State{
		Components: map[string]state.ComponentState{
			"dockerimages": {Version: "1.0"},
		},
	}
	if v := c.CurrentVersion(s); v != "1.0" {
		t.Errorf("CurrentVersion = %q, want %q", v, "1.0")
	}
}

// fakeHost scripts the host interactions loadImages performs.
type fakeHost struct {
	installed   bool
	infoResults []error // consumed in order; the last value repeats
	infoCalls   int
	infoBlocks  bool             // dockerInfo blocks until its context is done
	loadErrs    map[string]error // keyed by tarball base name
	loaded      []string
	mgr         *systemd.MockManager
}

func (f *fakeHost) ops() hostOps {
	return hostOps{
		daemonInstalled: func() bool { return f.installed },
		dockerInfo: func(ctx context.Context) error {
			i := f.infoCalls
			f.infoCalls++
			if f.infoBlocks {
				<-ctx.Done()
				return ctx.Err()
			}
			if i >= len(f.infoResults) {
				i = len(f.infoResults) - 1
			}
			return f.infoResults[i]
		},
		dockerLoad: func(_ context.Context, path string) ([]byte, error) {
			base := filepath.Base(path)
			if err := f.loadErrs[base]; err != nil {
				return []byte("load error output"), err
			}
			f.loaded = append(f.loaded, base)
			return nil, nil
		},
		systemd: f.mgr,
	}
}

func testComponent(f *fakeHost) *Component {
	c := New("/extract", nil)
	c.ops = f.ops()
	c.readyTimeout = 50 * time.Millisecond
	c.pollInterval = time.Millisecond
	return c
}

var testImages = []bundle.ImageArtifact{
	{Ref: "x:v1", Path: "images/x.tar"},
	{Ref: "y:v2", Path: "images/y.tar"},
}

var errDown = errors.New("cannot connect to the Docker daemon")

func startCalls(m *systemd.MockManager) []string {
	var units []string
	for _, call := range m.Calls {
		if call.Method == "Start" {
			units = append(units, call.Unit)
		}
	}
	return units
}

func TestLoadImagesDaemonRunning(t *testing.T) {
	f := &fakeHost{installed: true, infoResults: []error{nil}, mgr: &systemd.MockManager{}}
	if err := testComponent(f).loadImages(context.Background(), testImages); err != nil {
		t.Fatalf("loadImages: %v", err)
	}
	if len(f.loaded) != 2 {
		t.Errorf("loaded %v, want both tarballs", f.loaded)
	}
	if units := startCalls(f.mgr); len(units) != 0 {
		t.Errorf("started %v, want no start when the daemon already answers", units)
	}
}

func TestLoadImagesStartsInstalledDaemon(t *testing.T) {
	f := &fakeHost{
		installed:   true,
		infoResults: []error{errDown, errDown, nil},
		mgr:         &systemd.MockManager{},
	}
	if err := testComponent(f).loadImages(context.Background(), testImages); err != nil {
		t.Fatalf("loadImages: %v", err)
	}
	if units := startCalls(f.mgr); len(units) != 1 || units[0] != "docker.service" {
		t.Errorf("started %v, want [docker.service]", units)
	}
	if len(f.loaded) != 2 {
		t.Errorf("loaded %v, want both tarballs", f.loaded)
	}
}

func TestLoadImagesFailsWhenDaemonNeverAnswers(t *testing.T) {
	f := &fakeHost{installed: true, infoResults: []error{errDown}, mgr: &systemd.MockManager{}}
	err := testComponent(f).loadImages(context.Background(), testImages)
	if err == nil {
		t.Fatal("loadImages succeeded with an unreachable daemon, want error")
	}
	if errors.Is(err, components.ErrSkipped) {
		t.Errorf("error %v wraps ErrSkipped; an installed daemon that never answers must fail", err)
	}
	if !errors.Is(err, errDown) {
		t.Errorf("error %v does not carry the last docker info failure", err)
	}
	if len(f.loaded) != 0 {
		t.Errorf("loaded %v with no daemon", f.loaded)
	}
}

func TestLoadImagesFailsWhenStartFails(t *testing.T) {
	startErr := errors.New("unit docker.service failed")
	f := &fakeHost{
		installed:   true,
		infoResults: []error{errDown},
		mgr:         &systemd.MockManager{StartErr: startErr},
	}
	err := testComponent(f).loadImages(context.Background(), testImages)
	if !errors.Is(err, startErr) {
		t.Fatalf("loadImages error = %v, want wrapping %v", err, startErr)
	}
	if errors.Is(err, components.ErrSkipped) {
		t.Errorf("error %v wraps ErrSkipped; a failed start must fail", err)
	}
}

func TestLoadImagesSkipsWithoutDaemon(t *testing.T) {
	f := &fakeHost{installed: false, infoResults: []error{errDown}, mgr: &systemd.MockManager{}}
	err := testComponent(f).loadImages(context.Background(), testImages)
	if !errors.Is(err, components.ErrSkipped) {
		t.Fatalf("loadImages error = %v, want ErrSkipped", err)
	}
	if len(f.mgr.Calls) != 0 {
		t.Errorf("systemd calls %v, want none when Docker is not installed", f.mgr.Calls)
	}
	if len(f.loaded) != 0 {
		t.Errorf("loaded %v with no daemon", f.loaded)
	}
}

func TestLoadImagesFailsOnTarballError(t *testing.T) {
	f := &fakeHost{
		installed:   true,
		infoResults: []error{nil},
		loadErrs:    map[string]error{"x.tar": errors.New("invalid tar header")},
		mgr:         &systemd.MockManager{},
	}
	err := testComponent(f).loadImages(context.Background(), testImages)
	if err == nil {
		t.Fatal("loadImages succeeded with a failed tarball, want error")
	}
	if !strings.Contains(err.Error(), "x:v1") {
		t.Errorf("error %q does not name the failed image", err)
	}
	// The remaining tarball is still attempted.
	if len(f.loaded) != 1 || f.loaded[0] != "y.tar" {
		t.Errorf("loaded %v, want [y.tar]", f.loaded)
	}
}

func TestLoadImagesStopsWaitingOnCancel(t *testing.T) {
	f := &fakeHost{installed: true, infoResults: []error{errDown}, mgr: &systemd.MockManager{}}
	c := testComponent(f)
	c.readyTimeout = time.Hour
	c.pollInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.loadImages(ctx, testImages); !errors.Is(err, context.Canceled) {
		t.Fatalf("loadImages error = %v, want context.Canceled", err)
	}
}

func TestLoadImagesBoundsStalledProbe(t *testing.T) {
	f := &fakeHost{installed: true, infoBlocks: true, mgr: &systemd.MockManager{}}
	c := testComponent(f)
	c.pollInterval = time.Hour

	done := make(chan error, 1)
	go func() { done <- c.loadImages(context.Background(), testImages) }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("loadImages succeeded with a stalled daemon, want error")
		}
		if errors.Is(err, components.ErrSkipped) {
			t.Errorf("error %v wraps ErrSkipped; a stalled installed daemon must fail", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %v does not report the probe deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadImages still blocked on a stalled docker info past the ready timeout")
	}
	if units := startCalls(f.mgr); len(units) != 1 {
		t.Errorf("started %v, want one start of docker.service", units)
	}
	if len(f.loaded) != 0 {
		t.Errorf("loaded %v with a stalled daemon", f.loaded)
	}
}

// blockingStart is a systemd manager whose Start waits for its context
// to be cancelled, as `systemctl start` does when a unit stalls during
// activation.
type blockingStart struct {
	*systemd.MockManager
}

func (b blockingStart) Start(ctx context.Context, unit string) error {
	_ = b.MockManager.Start(ctx, unit)
	<-ctx.Done()
	return ctx.Err()
}

func TestLoadImagesBoundsStalledStart(t *testing.T) {
	mock := &systemd.MockManager{}
	f := &fakeHost{installed: true, infoResults: []error{errDown}, mgr: mock}
	c := testComponent(f)
	c.ops.systemd = blockingStart{mock}

	done := make(chan error, 1)
	go func() { done <- c.loadImages(context.Background(), testImages) }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("loadImages succeeded with a stalled start, want error")
		}
		if errors.Is(err, components.ErrSkipped) {
			t.Errorf("error %v wraps ErrSkipped; a stalled start must fail", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %v does not report the start deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadImages still blocked on a stalled docker.service start past the ready timeout")
	}
	if units := startCalls(mock); len(units) != 1 || units[0] != "docker.service" {
		t.Errorf("started %v, want [docker.service]", units)
	}
	if len(f.loaded) != 0 {
		t.Errorf("loaded %v after a stalled start", f.loaded)
	}
}
