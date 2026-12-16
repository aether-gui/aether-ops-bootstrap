// Package dockerimages loads the bundle's container image tarballs into
// Docker's image store at install time.
//
// The rke2 component stages those same tarballs into
// /var/lib/rancher/rke2/agent/images/ for containerd's airgap loader,
// but containerd and Docker keep separate image stores. OnRamp roles
// that drive Docker directly (ocudu, gnbsim, oai, srsran, n3iwf,
// oscric, plus the gNB Docker preflight) can't see anything that only
// landed in containerd. This component closes the gap.
//
// Docker itself arrives through the debs component (docker-ce from the
// bundled apt repo). The package's postinst normally starts the daemon,
// but that is not relied upon: when the daemon is installed and not
// reachable, this component starts docker.service and waits for it. A
// daemon that still does not answer fails the install, and so does any
// tarball that fails to load, so the component is never recorded as
// installed with images missing from Docker.
//
// On hosts with no Docker daemon installed at all the component reports
// components.ErrSkipped: nothing is loaded, and the launcher leaves the
// component pending so a later run loads the images once Docker exists.
package dockerimages

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/aether-gui/aether-ops-bootstrap/internal/cmdutil"
	"github.com/aether-gui/aether-ops-bootstrap/internal/components"
	"github.com/aether-gui/aether-ops-bootstrap/internal/state"
	"github.com/aether-gui/aether-ops-bootstrap/internal/systemd"
)

// dockerUnit is the systemd unit docker-ce ships for the daemon.
const dockerUnit = "docker.service"

// Default bounds for waiting on the daemon after starting it. `systemctl
// start` already blocks until dockerd signals readiness, so the poll only
// covers a socket that lags behind the unit state.
const (
	defaultReadyTimeout = 60 * time.Second
	defaultPollInterval = 2 * time.Second
)

// hostOps is the set of host interactions the component performs.
// Tests replace it to exercise the control flow without a Docker daemon.
type hostOps struct {
	// daemonInstalled reports whether the Docker daemon binary is present.
	daemonInstalled func() bool
	// dockerInfo returns nil when the daemon answers `docker info`.
	dockerInfo func(ctx context.Context) error
	// dockerLoad runs `docker load -i path` and returns its output.
	dockerLoad func(ctx context.Context, path string) ([]byte, error)
	// systemd starts the daemon unit.
	systemd systemd.Manager
}

func defaultHostOps() hostOps {
	return hostOps{
		daemonInstalled: func() bool {
			_, err := exec.LookPath("dockerd")
			return err == nil
		},
		dockerInfo: func(ctx context.Context) error {
			out, err := exec.CommandContext(ctx, "docker", "info").CombinedOutput()
			if err != nil {
				return fmt.Errorf("docker info: %w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		dockerLoad: func(ctx context.Context, path string) ([]byte, error) {
			return cmdutil.Run(ctx, exec.CommandContext(ctx, "docker", "load", "-i", path))
		},
		systemd: &systemd.SystemctlManager{},
	}
}

// Component loads bundled container image tarballs into Docker.
type Component struct {
	extractDir string
	manifest   *bundle.Manifest

	ops          hostOps
	readyTimeout time.Duration
	pollInterval time.Duration
}

// New constructs a dockerimages component reading from extractDir.
func New(extractDir string, manifest *bundle.Manifest) *Component {
	return &Component{
		extractDir:   extractDir,
		manifest:     manifest,
		ops:          defaultHostOps(),
		readyTimeout: defaultReadyTimeout,
		pollInterval: defaultPollInterval,
	}
}

func (c *Component) Name() string { return "dockerimages" }

// DesiredVersion is the bundle version when there are images to load,
// empty otherwise (which makes Plan a NoOp).
func (c *Component) DesiredVersion(b *bundle.Manifest) string {
	if b == nil || b.Components.Images == nil || len(b.Components.Images.Images) == 0 {
		return ""
	}
	return b.BundleVersion
}

func (c *Component) CurrentVersion(s *state.State) string {
	if cs, ok := s.Components["dockerimages"]; ok {
		return cs.Version
	}
	return ""
}

func (c *Component) Plan(current, desired string) (components.Plan, error) {
	if desired == "" || current == desired || c.manifest == nil || c.manifest.Components.Images == nil {
		return components.Plan{NoOp: true}, nil
	}
	images := c.manifest.Components.Images.Images
	if len(images) == 0 {
		return components.Plan{NoOp: true}, nil
	}
	actions := []components.Action{
		{
			Description: fmt.Sprintf("load %d images into Docker", len(images)),
			Fn: func(ctx context.Context) error {
				return c.loadImages(ctx, images)
			},
		},
	}
	return components.Plan{Actions: actions}, nil
}

func (c *Component) Apply(ctx context.Context, plan components.Plan) error {
	return components.ApplyPlan(ctx, c.Name(), plan)
}

// loadImages loads every tarball into Docker. Every tarball is attempted
// even after a failure so one bad file does not hide the state of the
// rest, but any failure is returned so the component is not recorded as
// installed.
func (c *Component) loadImages(ctx context.Context, images []bundle.ImageArtifact) error {
	if err := c.ensureDocker(ctx); err != nil {
		return err
	}
	var failed []string
	for _, img := range images {
		path := filepath.Join(c.extractDir, img.Path)
		if out, err := c.ops.dockerLoad(ctx, path); err != nil {
			log.Printf("  warning: docker load %s failed: %v\n%s", filepath.Base(path), err, out)
			failed = append(failed, img.Ref)
			continue
		}
		log.Printf("  loaded %s into Docker", img.Ref)
	}
	log.Printf("  loaded %d/%d bundled images into Docker", len(images)-len(failed), len(images))
	if len(failed) > 0 {
		return fmt.Errorf("docker load failed for %d of %d images: %s",
			len(failed), len(images), strings.Join(failed, ", "))
	}
	return nil
}

// ensureDocker returns nil once the Docker daemon answers `docker info`.
// A host without the daemon installed yields an error wrapping
// components.ErrSkipped. An installed but unreachable daemon is started
// through systemd and polled until readyTimeout; if it still does not
// answer, the last `docker info` error is returned.
//
// The start and every probe run under contexts bounded by readyTimeout,
// so a unit that stalls during activation, or a daemon that accepts the
// connection but never replies, cannot hold the install indefinitely
// even when ctx itself has no deadline.
func (c *Component) ensureDocker(ctx context.Context) error {
	probeCtx, cancelProbe := context.WithTimeout(ctx, c.readyTimeout)
	err := c.ops.dockerInfo(probeCtx)
	cancelProbe()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	if !c.ops.daemonInstalled() {
		return fmt.Errorf("%w: Docker daemon (dockerd) is not installed on this host; images not loaded", components.ErrSkipped)
	}

	log.Printf("  Docker daemon not reachable; starting %s", dockerUnit)
	startCtx, cancelStart := context.WithTimeout(ctx, c.readyTimeout)
	err = c.ops.systemd.Start(startCtx, dockerUnit)
	startErr := startCtx.Err()
	cancelStart()
	if err != nil {
		if ctx.Err() == nil && startErr != nil {
			err = errors.Join(startErr, err)
		}
		return fmt.Errorf("starting %s: %w", dockerUnit, err)
	}

	waitCtx, cancelWait := context.WithTimeout(ctx, c.readyTimeout)
	defer cancelWait()
	for {
		err := c.ops.dockerInfo(waitCtx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), err)
		}
		if waitCtx.Err() != nil {
			return fmt.Errorf("docker daemon not reachable %s after starting %s: %w", c.readyTimeout, dockerUnit, err)
		}
		select {
		case <-waitCtx.Done():
		case <-time.After(c.pollInterval):
		}
	}
}
