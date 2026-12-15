package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aether-gui/aether-ops-bootstrap/internal/archive"
	"github.com/aether-gui/aether-ops-bootstrap/internal/builder"
	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"github.com/aether-gui/aether-ops-bootstrap/internal/deb"
)

var gitSHA string // set via ldflags: -X main.gitSHA=...

// resolveOnly stops each build after pin resolution; see --resolve-only.
var resolveOnly bool

func main() {
	specPath := flag.String("spec", "specs/bundle.yaml", "path to spec file or directory of spec files")
	output := flag.String("output", "dist/bundle.tar.zst", "output path (file for single spec, directory for multi-spec)")
	flag.BoolVar(&resolveOnly, "resolve-only", false, "resolve and print the bundle's version pins and image set (without chart-extracted images, which need the charts cloned), then exit without fetching artifacts or writing a bundle")
	flag.Parse()

	info, err := os.Stat(*specPath)
	if err != nil {
		log.Fatalf("stat %s: %v", *specPath, err)
	}

	if !info.IsDir() {
		// Single spec mode.
		lockPath := strings.TrimSuffix(*specPath, filepath.Ext(*specPath)) + ".lock.json"
		if err := buildOne(*specPath, *output, lockPath); err != nil {
			log.Fatalf("build failed: %v", err)
		}
		return
	}

	// Multi-spec mode: iterate over *.yaml files in the directory.
	// When --spec is a directory, --output must be a directory too.
	// If it looks like a file path (has an extension), use its parent.
	entries, err := os.ReadDir(*specPath)
	if err != nil {
		log.Fatalf("reading spec directory: %v", err)
	}

	outputDir := *output
	if filepath.Ext(outputDir) != "" {
		outputDir = filepath.Dir(outputDir)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		log.Fatalf("creating output directory: %v", err)
	}

	var built int
	for _, e := range entries {
		if e.IsDir() || (!strings.HasSuffix(e.Name(), ".yaml") && !strings.HasSuffix(e.Name(), ".yml")) {
			continue
		}
		specFile := filepath.Join(*specPath, e.Name())
		baseName := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		outFile := filepath.Join(outputDir, baseName+".tar.zst")
		lockFile := filepath.Join(*specPath, baseName+".lock.json")

		log.Printf("=== building %s ===", e.Name())
		if err := buildOne(specFile, outFile, lockFile); err != nil {
			log.Fatalf("build %s failed: %v", e.Name(), err)
		}
		built++
	}

	if built == 0 {
		log.Fatalf("no .yaml spec files found in %s", *specPath)
	}
	log.Printf("built %d bundles", built)
}

func buildOne(specPath, outputPath, lockPath string) error {
	// Parse and validate spec.
	spec, err := bundle.ParseSpec(specPath)
	if err != nil {
		return err
	}
	if err := bundle.ValidateSpec(spec); err != nil {
		return err
	}

	// Create temp staging directory.
	stageDir, err := os.MkdirTemp("", "aether-bundle-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	ctx := context.Background()
	dl := &builder.Downloader{Client: &http.Client{Timeout: 30 * time.Minute}}

	// Pin resolution runs first: aether-ops states the OnRamp ref, and
	// the OnRamp tree at that ref states the RKE2 and Helm versions and
	// the chart refs the rest of the build fetches.
	var pins []bundle.PinRecord

	// Acquire aether-ops and read the pins its release publishes.
	var aetherOpsEntry *bundle.AetherOpsEntry
	var aopsVersions *builder.AetherOpsVersions
	if spec.AetherOps != nil {
		if resolveOnly {
			log.Printf("reading aether-ops %s pins...", spec.AetherOps.Version)
			aopsVersions, err = builder.ResolveAetherOpsVersions(ctx, dl, spec.AetherOps)
		} else {
			log.Printf("building aether-ops %s...", spec.AetherOps.Version)
			aetherOpsEntry, aopsVersions, err = builder.BuildAetherOps(ctx, dl, spec.AetherOps, stageDir)
		}
		if err != nil {
			return err
		}
		if aetherOpsEntry != nil {
			log.Printf("aether-ops staged (%d files)", len(aetherOpsEntry.Files))
		}
		if aopsVersions != nil {
			log.Printf("aether-ops %s pins onramp %s @ %s", spec.AetherOps.Version, aopsVersions.OnRamp.Repo, aopsVersions.OnRamp.Ref)
			if got := aopsVersions.AetherOps.Version; got != "" && strings.TrimPrefix(got, "v") != strings.TrimPrefix(spec.AetherOps.Version, "v") {
				log.Printf("WARNING: aether_ops.version is %s but the artifact's %s describes aether-ops %s", spec.AetherOps.Version, builder.AetherOpsVersionsFile, got)
			}
		} else {
			log.Printf("aether-ops %s publishes no %s", spec.AetherOps.Version, builder.AetherOpsVersionsFile)
		}
		pins = append(pins, bundle.PinRecord{Name: "aether_ops.version", Value: spec.AetherOps.Version, Origin: bundle.PinSpec})
	}

	onrampSourcePins, err := builder.ResolveOnrampSource(spec, aopsVersions)
	if err != nil {
		return err
	}
	pins = append(pins, onrampSourcePins...)

	// Clone aether-onramp early: it supplies inherited pins, and its
	// dependency scan feeds later artifact resolution (debs, wheels,
	// images).
	var onrampEntry *bundle.OnrampEntry
	var onrampScan *builder.OnrampDependencyScan
	var onrampImages *builder.OnrampImageScan
	var onrampCheckout *builder.OnrampCheckout
	if spec.Onramp != nil {
		log.Printf("cloning aether-onramp from %s at %s...", spec.Onramp.Repo, spec.Onramp.Ref)
		onrampCheckout, err = builder.CloneOnramp(ctx, spec.Onramp, stageDir)
		if err != nil {
			return err
		}
	}
	onrampDir := ""
	if onrampCheckout != nil {
		onrampDir = onrampCheckout.Dir
	}
	onrampPins, err := builder.ResolveOnrampPins(spec, onrampDir)
	if err != nil {
		return err
	}
	pins = append(pins, onrampPins...)

	// Fetch the Kubernetes manifests OnRamp would apply from the
	// internet when online, at the versions just resolved. They are a
	// few KB each, so resolve-only fetches them too to list their images.
	var fetchedManifests []*builder.FetchedManifest
	var manifestEntries []bundle.ManifestEntry
	for _, ms := range spec.Manifests {
		fm, err := builder.FetchManifest(ctx, dl, ms, stageDir)
		if err != nil {
			return err
		}
		log.Printf("manifest %s %s fetched from %s (%d images)", fm.Entry.Name, fm.Entry.Version, fm.Entry.URL, len(fm.Images))
		fetchedManifests = append(fetchedManifests, fm)
		manifestEntries = append(manifestEntries, fm.Entry)
		pins = append(pins, builder.ManifestPins(fm)...)
	}

	if onrampCheckout != nil {
		// specDir lets Finalize resolve relative `source:` paths in
		// onramp.patches against the directory of the spec file.
		specDir := filepath.Dir(specPath)
		var versions builder.OnrampPatchVersions
		if spec.Helm != nil {
			versions.HelmVersion = spec.Helm.Version
		}
		if spec.RKE2 != nil {
			versions.RKE2Version = spec.RKE2.Version
		}
		onrampEntry, err = onrampCheckout.Finalize(specDir, versions)
		if err != nil {
			return err
		}
		log.Printf("onramp staged at %s (sha %s, %d files)", onrampEntry.Path, onrampEntry.ResolvedSHA[:min(12, len(onrampEntry.ResolvedSHA))], len(onrampEntry.Files))

		onrampRoot := filepath.Join(stageDir, onrampEntry.Path)
		if spec.Images != nil && len(spec.Images.OnrampComponents) > 0 {
			onrampImages, err = builder.ScanOnrampImages(onrampRoot, spec.Images.OnrampComponents)
			if err != nil {
				return fmt.Errorf("scanning onramp images: %w", err)
			}
			if len(onrampImages.Unresolved) > 0 {
				return fmt.Errorf("onramp image scan found %d image reference(s) that cannot be pinned at build time:\n- %s",
					len(onrampImages.Unresolved), strings.Join(onrampImages.Unresolved, "\n- "))
			}
			log.Printf("onramp image scan discovered %d images for components %s",
				len(onrampImages.Images), strings.Join(spec.Images.OnrampComponents, ", "))
		}

		if !resolveOnly {
			onrampScan, err = builder.ScanOnrampDependencies(onrampRoot)
			if err != nil {
				return fmt.Errorf("scanning onramp dependencies: %w", err)
			}
			log.Printf("onramp scan discovered %d apt packages and %d pip requirements", len(onrampScan.AptPackages), len(onrampScan.PipRequirements))
			if len(onrampScan.Unresolved) > 0 {
				return fmt.Errorf(
					"onramp dependency scan found %d unresolved offline requirement(s).\n"+
						"Bundle build continued far enough to collect everything the scanner could resolve, "+
						"but these references still need to be addressed before offline bundling is reliable.\n\n"+
						"Unresolved references:\n- %s",
					len(onrampScan.Unresolved),
					strings.Join(onrampScan.Unresolved, "\n- "),
				)
			}
		}
	}

	if resolveOnly {
		// Helm charts are not cloned in this mode, so the image set
		// covers OnRamp images and images.extra/list minus
		// images.exclude; chart-extracted images are added at build time.
		if spec.Images != nil {
			refs, prov, err := resolveImageRefs(spec.Images, nil, stageDir, onrampImages, fetchedManifests)
			if err != nil {
				return err
			}
			pins = append(pins, imagePins(refs, prov)...)
		}
		printPins(os.Stderr, pins)
		if spec.Images != nil && spec.Images.AutoExtract && len(spec.HelmCharts) > 0 {
			fmt.Fprintln(os.Stderr, "Note: images extracted from helm_charts are not listed; they are resolved and recorded at build time, after the charts are cloned.")
		}
		return nil
	}

	// Build RKE2 artifacts.
	var rke2Entry *bundle.RKE2Entry
	if spec.RKE2 != nil {
		log.Printf("fetching RKE2 %s artifacts...", spec.RKE2.Version)
		rke2Entry, err = builder.FetchAndVerifyRKE2(ctx, dl, spec.RKE2, spec.Ubuntu.Architectures, stageDir)
		if err != nil {
			return err
		}
		log.Printf("RKE2 artifacts staged (%d files)", len(rke2Entry.Artifacts))
	}

	// Fetch Helm binary.
	var helmEntry *bundle.HelmEntry
	if spec.Helm != nil {
		log.Printf("fetching Helm %s...", spec.Helm.Version)
		helmEntry, err = builder.FetchHelm(ctx, dl, spec.Helm, stageDir)
		if err != nil {
			return err
		}
		log.Printf("Helm staged (%d files)", len(helmEntry.Files))
	}

	// Filter out discovered apt packages the spec marks as pre-installed
	// on the target (e.g. kernel metapackages installed by the ISO).
	if onrampScan != nil && spec.Onramp != nil && len(spec.Onramp.DebsExclude) > 0 {
		excluded := make(map[string]bool, len(spec.Onramp.DebsExclude))
		for _, name := range spec.Onramp.DebsExclude {
			excluded[name] = true
		}
		var filtered []string
		for _, pkg := range onrampScan.AptPackages {
			if excluded[pkg] {
				log.Printf("excluding discovered deb %s (listed in onramp.debs_exclude)", pkg)
				continue
			}
			filtered = append(filtered, pkg)
		}
		onrampScan.AptPackages = filtered
	}

	effectiveAptSources, discoveredAptSources := mergeAptSources(spec.AptSources, onrampScan)

	// Fetch .deb packages.
	var debEntries []bundle.DebEntry
	var aptRepoTopLevel []string
	var aptRepoCodenames []string
	effectiveDebs, discoveredDebs := mergeDebSpecs(spec.Debs, onrampScan)
	if len(effectiveDebs) > 0 {
		log.Printf("resolving and fetching .deb packages...")
		specWithDiscoveredDebs := *spec
		specWithDiscoveredDebs.Debs = effectiveDebs
		specWithDiscoveredDebs.AptSources = effectiveAptSources
		debsResult, err := builder.FetchDebs(ctx, dl, &specWithDiscoveredDebs, stageDir)
		if err != nil {
			var missingErr *deb.MissingPackagesError
			if errors.As(err, &missingErr) {
				return formatMissingDebsError(spec.Ubuntu.Suites, effectiveDebs, discoveredDebs, discoveredAptSources, onrampScan, missingErr.Names)
			}
			return err
		}
		debEntries = debsResult.Entries
		aptRepoCodenames = debsResult.Codenames
		log.Printf("staged %d .deb packages", len(debEntries))

		// Top-level package names drive `apt-get install` at install
		// time. Apt walks Depends from there; the rest of the bundle's
		// closure sits in the local repo for the solver to pull from.
		aptRepoTopLevel = make([]string, 0, len(effectiveDebs))
		for _, d := range effectiveDebs {
			aptRepoTopLevel = append(aptRepoTopLevel, d.Name)
		}
		sort.Strings(aptRepoTopLevel)

		// Lockfile: build current, verify against existing, write updated.
		currentLock := builder.BuildLockfile(debEntries)
		existingLock, err := builder.ReadLockfile(lockPath)
		if err != nil {
			return err
		}
		if existingLock != nil {
			if err := builder.VerifyLockfile(existingLock, currentLock); err != nil {
				log.Printf("WARNING: %v", err)
			}
		}
		if err := builder.WriteLockfile(lockPath, currentLock); err != nil {
			return err
		}
	}

	// Build an offline wheelhouse for pip requirements referenced by the
	// vendored onramp tree.
	var wheelhouseEntry *bundle.WheelhouseEntry
	if onrampScan != nil && len(onrampScan.PipRequirements) > 0 {
		wheelPlan := builder.PlanWheelhouseRequirements(onrampScan.PipRequirements, effectiveDebs)
		for _, advisory := range wheelPlan.DistroSatisfiedPip {
			log.Printf("wheelhouse advisory: using bundled distro package for %s", advisory)
		}
		if len(wheelPlan.Requirements) > 0 {
			log.Printf("building wheelhouse for %d pip requirements...", len(wheelPlan.Requirements))
			wheelhouseEntry, err = builder.BuildWheelhouse(ctx, wheelPlan.Requirements, stageDir)
			if err != nil {
				return err
			}
			if wheelhouseEntry != nil {
				log.Printf("staged %d wheelhouse files", len(wheelhouseEntry.Files))
			}
		} else {
			log.Printf("all discovered pip requirements are satisfied by bundled distro packages; skipping wheelhouse download")
		}
	}

	// Stage templates.
	var templatesEntry *bundle.TemplatesEntry
	if spec.TemplatesDir != "" {
		templatesEntry, err = builder.StageTemplates(spec.TemplatesDir, stageDir)
		if err != nil {
			return err
		}
		if templatesEntry != nil {
			log.Printf("staged %d template files", len(templatesEntry.Files))
		}
	}

	// Clone helm chart repositories.
	var helmChartsEntries []bundle.HelmChartsEntry
	if len(spec.HelmCharts) > 0 {
		log.Printf("cloning %d helm chart repositories...", len(spec.HelmCharts))
		helmBinary := ""
		if helmEntry != nil {
			helmBinary = filepath.Join(stageDir, "helm", "helm")
		}
		helmChartsEntries, err = builder.BuildHelmCharts(ctx, spec.HelmCharts, stageDir, helmBinary)
		if err != nil {
			return err
		}
		for _, hc := range helmChartsEntries {
			log.Printf("helm chart %q staged at %s (sha %s)", hc.Name, hc.Path, hc.ResolvedSHA[:min(12, len(hc.ResolvedSHA))])
		}
	}

	// Resolve the set of container images to include in the bundle.
	var imagesEntry *bundle.ImagesEntry
	if spec.Images != nil {
		refs, prov, err := resolveImageRefs(spec.Images, helmChartsEntries, stageDir, onrampImages, fetchedManifests)
		if err != nil {
			return err
		}
		pins = append(pins, imagePins(refs, prov)...)
		if len(refs) > 0 {
			var sources map[string]bundle.ImageSourceSpec
			var buildRef string
			if spec.Images != nil {
				sources = spec.Images.Sources
				buildRef = spec.Images.BuildRef
			}
			if len(sources) > 0 {
				log.Printf("building/pulling %d container images (%d from source)...", len(refs), len(sources))
			} else {
				log.Printf("pulling %d container images...", len(refs))
			}
			imagesEntry, err = builder.BuildImages(ctx, refs, stageDir, sources, buildRef)
			if err != nil {
				return err
			}
			log.Printf("staged %d images", len(imagesEntry.Images))
		}
	}

	printPins(os.Stderr, pins)

	// Generate and write manifest.
	manifest := builder.BuildManifest(spec, gitSHA, builder.ManifestInputs{
		RKE2:             rke2Entry,
		Helm:             helmEntry,
		Wheelhouse:       wheelhouseEntry,
		AetherOps:        aetherOpsEntry,
		Debs:             debEntries,
		AptRepoTopLevel:  aptRepoTopLevel,
		AptRepoCodenames: aptRepoCodenames,
		Templates:        templatesEntry,
		Onramp:           onrampEntry,
		HelmCharts:       helmChartsEntries,
		Manifests:        manifestEntries,
		Images:           imagesEntry,
		Pins:             pins,
	})
	manifestPath := filepath.Join(stageDir, "manifest.json")
	if err := bundle.Write(manifestPath, manifest); err != nil {
		return err
	}

	// Create archive.
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}
	if err := archive.Archive(stageDir, outputPath); err != nil {
		return err
	}

	// Write bundle checksum sidecar.
	hash, err := builder.WriteBundleChecksum(outputPath)
	if err != nil {
		return err
	}

	logDynamicDiscoveryAdvisory(discoveredDebs, discoveredAptSources)
	logBuildSummary(outputPath, hash, rke2Entry, helmEntry, aetherOpsEntry, onrampEntry, debEntries, wheelhouseEntry, templatesEntry, helmChartsEntries, imagesEntry)
	return nil
}

func mergeDebSpecs(explicit []bundle.DebSpec, scan *builder.OnrampDependencyScan) ([]bundle.DebSpec, []string) {
	seen := make(map[string]bundle.DebSpec, len(explicit))
	for _, deb := range explicit {
		seen[deb.Name] = deb
	}
	var discovered []string
	if scan != nil {
		for _, name := range scan.AptPackages {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = bundle.DebSpec{Name: name}
			discovered = append(discovered, name)
		}
	}

	out := make([]bundle.DebSpec, 0, len(seen))
	for _, deb := range seen {
		out = append(out, deb)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	sort.Strings(discovered)
	return out, discovered
}

func mergeAptSources(explicit []bundle.AptSourceSpec, scan *builder.OnrampDependencyScan) ([]bundle.AptSourceSpec, []bundle.AptSourceSpec) {
	seen := make(map[string]bundle.AptSourceSpec, len(explicit))
	for _, src := range explicit {
		seen[src.Name] = src
	}
	var discovered []bundle.AptSourceSpec
	if scan != nil {
		for _, src := range scan.AptRepositories {
			if _, ok := seen[src.Name]; ok {
				continue
			}
			seen[src.Name] = src
			discovered = append(discovered, src)
		}
	}
	out := make([]bundle.AptSourceSpec, 0, len(seen))
	for _, src := range seen {
		out = append(out, src)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sort.Slice(discovered, func(i, j int) bool { return discovered[i].Name < discovered[j].Name })
	return out, discovered
}

func formatMissingDebsError(suites []string, effective []bundle.DebSpec, discovered []string, discoveredSources []bundle.AptSourceSpec, scan *builder.OnrampDependencyScan, missing []string) error {
	explicitSet := make(map[string]bool, len(effective))
	for _, d := range effective {
		explicitSet[d.Name] = true
	}
	discoveredSet := make(map[string]bool, len(discovered))
	for _, name := range discovered {
		discoveredSet[name] = true
	}

	var missingExplicit []string
	var missingDiscovered []string
	for _, name := range missing {
		if discoveredSet[name] {
			missingDiscovered = append(missingDiscovered, name)
			continue
		}
		if explicitSet[name] {
			missingExplicit = append(missingExplicit, name)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "some requested .deb packages could not be resolved from the Ubuntu package indexes for suites %s.\n", strings.Join(suites, ", "))
	if len(discoveredSources) > 0 {
		fmt.Fprintf(&b, "\nAuto-discovered apt repositories added for this build (%d):\n", len(discoveredSources))
		for _, src := range discoveredSources {
			fmt.Fprintf(&b, "- %s (%s)\n", src.Name, src.URL)
			if scan != nil && len(scan.AptRepoSources[src.Name]) > 0 {
				fmt.Fprintf(&b, "  discovered from:\n")
				for _, ref := range scan.AptRepoSources[src.Name] {
					fmt.Fprintf(&b, "  - %s\n", ref)
				}
			}
		}
	}
	if len(discovered) > 0 {
		fmt.Fprintf(&b, "\nAuto-discovered apt packages added for this build (%d):\n- %s\n", len(discovered), strings.Join(discovered, "\n- "))
	}
	if len(missingDiscovered) > 0 {
		fmt.Fprintf(&b, "\nAuto-discovered packages not found in the Ubuntu indexes:\n")
		for _, name := range missingDiscovered {
			fmt.Fprintf(&b, "- %s", name)
			if scan != nil && len(scan.AptSources[name]) > 0 {
				fmt.Fprintf(&b, "\n  discovered from:\n")
				for _, src := range scan.AptSources[name] {
					fmt.Fprintf(&b, "  - %s\n", src)
				}
			} else {
				fmt.Fprintf(&b, "\n")
			}
		}
	}
	if len(missingExplicit) > 0 {
		fmt.Fprintf(&b, "\nExplicit spec packages not found in the Ubuntu indexes:\n- %s\n", strings.Join(missingExplicit, "\n- "))
	}
	fmt.Fprintf(&b, "\nThis usually means the package comes from a third-party repository (for example Docker packages like containerd.io) rather than the Ubuntu archive. When that happens, dynamically adding the package name is not enough; bootstrap needs explicit handling for that package source or an Ubuntu-native alternative package name.\n\nConsider adding the discovered repositories and first-level package dependencies to bundle.yaml so the bundle spec explicitly reflects the upstream dependency sources, even though bootstrap will continue resolving deeper dependency chains automatically.")
	return errors.New(b.String())
}

func logDynamicDiscoveryAdvisory(discoveredDebs []string, discoveredSources []bundle.AptSourceSpec) {
	if len(discoveredDebs) == 0 && len(discoveredSources) == 0 {
		return
	}

	log.Printf("")
	log.Printf("=== Dependency Discovery Summary ===")
	log.Printf("The bundle build succeeded, but first-level upstream dependencies were discovered dynamically.")
	log.Printf("Consider adding them to bundle.yaml so the spec explicitly captures the intended dependency sources.")
	if len(discoveredSources) > 0 {
		log.Printf("")
		log.Printf("Apt Repositories Discovered:")
		for _, src := range discoveredSources {
			log.Printf("  %s:", displaySourceName(src.Name))
			log.Printf("    name: %s", src.Name)
			log.Printf("    url: %s", src.URL)
			log.Printf("    components: [%s]", strings.Join(src.Components, ", "))
			if len(src.Suites) > 0 {
				log.Printf("    suites: [%s]", strings.Join(src.Suites, ", "))
			} else {
				log.Printf("    suites: <inherits ubuntu.suites>")
			}
			if len(src.Architectures) > 0 {
				log.Printf("    architectures: [%s]", strings.Join(src.Architectures, ", "))
			} else {
				log.Printf("    architectures: <inherits ubuntu.architectures>")
			}
			if src.KeyURL != "" {
				log.Printf("    key_url: %s", src.KeyURL)
			}
		}
	}
	if len(discoveredDebs) > 0 {
		log.Printf("")
		log.Printf("Apt Packages Discovered:")
		for _, name := range discoveredDebs {
			log.Printf("  - %s", name)
		}
	}
	log.Printf("")
	log.Printf("=== End Dependency Discovery Summary ===")
}

func displaySourceName(name string) string {
	if name == "" {
		return "Repository"
	}
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '.'
	})
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	if len(parts) == 0 {
		return name
	}
	return strings.Join(parts, " ")
}

func logBuildSummary(
	outputPath, hash string,
	rke2Entry *bundle.RKE2Entry,
	helmEntry *bundle.HelmEntry,
	aetherOpsEntry *bundle.AetherOpsEntry,
	onrampEntry *bundle.OnrampEntry,
	debEntries []bundle.DebEntry,
	wheelhouseEntry *bundle.WheelhouseEntry,
	templatesEntry *bundle.TemplatesEntry,
	helmChartsEntries []bundle.HelmChartsEntry,
	imagesEntry *bundle.ImagesEntry,
) {
	log.Printf("")
	log.Printf("=== Bundle Build Summary ===")
	log.Printf("Bundle Path: %s", outputPath)
	log.Printf("Bundle SHA256: %s", hash)
	log.Printf("")
	log.Printf("Components:")
	log.Printf("  .deb packages: %d", len(debEntries))

	if rke2Entry != nil {
		log.Printf("  RKE2 artifacts: %d", len(rke2Entry.Artifacts))
	}
	if helmEntry != nil {
		log.Printf("  Helm files: %d", len(helmEntry.Files))
	}
	if aetherOpsEntry != nil {
		log.Printf("  aether-ops files: %d", len(aetherOpsEntry.Files))
	}
	if onrampEntry != nil {
		log.Printf("  aether-onramp files: %d", len(onrampEntry.Files))
	}
	if wheelhouseEntry != nil {
		log.Printf("  wheelhouse requirements: %d", len(wheelhouseEntry.Requirements))
		log.Printf("  wheelhouse files: %d", len(wheelhouseEntry.Files))
	}
	if templatesEntry != nil {
		log.Printf("  template files: %d", len(templatesEntry.Files))
	}
	if len(helmChartsEntries) > 0 {
		log.Printf("  Helm chart repositories: %d", len(helmChartsEntries))
	}
	if imagesEntry != nil {
		log.Printf("  container images: %d", len(imagesEntry.Images))
	}

	log.Printf("")
	log.Printf("=== End Bundle Build Summary ===")
}

// imageOrigin is the provenance of one resolved image reference.
type imageOrigin struct {
	Origin    string // bundle.PinInherited, bundle.PinOverride or bundle.PinSpec
	From      string
	Inherited string // for overrides: the value the lower layer stated
	Reason    string // for overrides: the declared reason
}

// resolveImageRefs computes the final set of image references to pull
// for a given spec. When auto_extract is true, it walks each cloned helm
// chart's values.yaml files and unions the discovered set with the
// images the selected OnRamp components use (onramp may be nil) and the
// operator-provided Extra list. When auto_extract is false, it simply
// returns the explicit List from the spec. Entries in Exclude are then
// removed — useful for skipping images that cannot be pulled (for
// example, legacy Docker v1 manifests).
//
// Images used by fetched manifests (manifests may be nil) are added in
// auto_extract mode too.
//
// The returned map gives the provenance of every returned reference.
// An image named by several sources keeps the most specific lower-layer
// origin: OnRamp, then a fetched manifest, then a chart, then the spec
// itself.
func resolveImageRefs(spec *bundle.ImagesSpec, charts []bundle.HelmChartsEntry, stageDir string, onramp *builder.OnrampImageScan, manifests []*builder.FetchedManifest) ([]string, map[string]imageOrigin, error) {
	var refs []string
	prov := map[string]imageOrigin{}
	add := func(ref string, o imageOrigin) {
		refs = append(refs, ref)
		if _, ok := prov[ref]; !ok {
			prov[ref] = o
		}
	}
	if spec.AutoExtract {
		if onramp != nil {
			for _, ref := range onramp.Images {
				add(ref, imageOrigin{Origin: bundle.PinInherited, From: "onramp " + strings.Join(onramp.Sources[ref], "; ")})
			}
			warnExtraShadowsOnramp(spec.Extra, onramp.Images)
		}
		for _, fm := range manifests {
			for _, img := range fm.Images {
				from := fmt.Sprintf("manifest %s %s: %s", fm.Entry.Name, fm.Entry.Version, strings.Join(img.Location, "; "))
				o := imageOrigin{Origin: bundle.PinInherited, From: from}
				if img.Tag != nil {
					o = imageOrigin{Origin: bundle.PinOverride, From: from, Inherited: img.Tag.Image + " (untagged)", Reason: img.Tag.OverrideReason}
				}
				add(img.Ref, o)
			}
		}
		for _, hc := range charts {
			chartDir := filepath.Join(stageDir, hc.Path)
			extracted, err := builder.ExtractImagesFromChart(chartDir)
			if err != nil {
				return nil, nil, err
			}
			log.Printf("extracted %d image refs from chart %q", len(extracted), hc.Name)
			for _, ref := range extracted {
				add(ref, imageOrigin{Origin: bundle.PinInherited, From: fmt.Sprintf("helm chart %s at %s", hc.Name, chartRefLabel(hc.Ref))})
			}
		}
		for _, ref := range spec.Extra {
			add(ref, imageOrigin{Origin: bundle.PinSpec, From: "images.extra"})
		}
	} else {
		for _, ref := range spec.List {
			add(ref, imageOrigin{Origin: bundle.PinSpec, From: "images.list"})
		}
	}

	if len(spec.Exclude) == 0 {
		return refs, prov, nil
	}
	excluded := map[string]bool{}
	for _, e := range spec.Exclude {
		excluded[e] = true
	}
	out := refs[:0]
	for _, r := range refs {
		if excluded[r] {
			log.Printf("excluding image %s (listed in images.exclude)", r)
			delete(prov, r)
			continue
		}
		out = append(out, r)
	}
	return out, prov, nil
}

// chartRefLabel returns ref, or "HEAD" when a chart has no explicit ref.
func chartRefLabel(s string) string {
	if s == "" {
		return "HEAD"
	}
	return s
}

// warnExtraShadowsOnramp logs images.extra entries that name an image
// OnRamp already supplies at a different tag. Both tags would be bundled;
// the extra entry is usually a stale hand pin.
func warnExtraShadowsOnramp(extra, onramp []string) {
	byRepo := map[string]string{}
	for _, ref := range onramp {
		byRepo[imageRepo(ref)] = ref
	}
	for _, ref := range extra {
		if want, ok := byRepo[imageRepo(ref)]; ok && want != ref {
			log.Printf("WARNING: images.extra lists %s but OnRamp uses %s; both are bundled. Remove the extra entry unless the old tag is still needed.", ref, want)
		}
	}
}

// imageRepo strips the tag and digest from an image reference.
func imageRepo(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// imagePins records one pin per image in the final resolved set, sorted
// and deduplicated, so excluded images never appear and spec-added
// images are recorded with origin "spec".
func imagePins(refs []string, prov map[string]imageOrigin) []bundle.PinRecord {
	seen := map[string]bool{}
	var unique []string
	for _, ref := range refs {
		if !seen[ref] {
			seen[ref] = true
			unique = append(unique, ref)
		}
	}
	sort.Strings(unique)
	out := make([]bundle.PinRecord, 0, len(unique))
	for _, ref := range unique {
		o := prov[ref]
		out = append(out, bundle.PinRecord{
			Name:      fmt.Sprintf("images[%s]", imageRepo(ref)),
			Value:     ref,
			Origin:    o.Origin,
			From:      o.From,
			Inherited: o.Inherited,
			Reason:    o.Reason,
		})
	}
	return out
}

// printPins writes the resolved pin table.
func printPins(w io.Writer, pins []bundle.PinRecord) {
	if len(pins) == 0 {
		return
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "=== Resolved Pins ===")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tVALUE\tORIGIN\tSOURCE")
	for _, p := range pins {
		detail := p.From
		if p.Origin == bundle.PinOverride {
			inherited := p.Inherited
			if inherited == "" {
				inherited = "none"
			}
			detail = fmt.Sprintf("%s (inherited: %s; reason: %s)", p.From, inherited, p.Reason)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.Value, p.Origin, detail)
	}
	tw.Flush()
	fmt.Fprintln(w, "=== End Resolved Pins ===")
	fmt.Fprintln(w, "")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
