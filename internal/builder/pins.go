package builder

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/aether-gui/aether-ops-bootstrap/internal/bundle"
	"gopkg.in/yaml.v3"
)

// Pin inheritance.
//
// Each layer of the stack (aether-ops → bootstrap bundle → ISO) pins only
// what it adds itself and inherits everything else from the layer below.
// The bundle therefore takes the OnRamp repo/ref from the aether-ops
// release's versions.json, and the RKE2 version, Helm version and the
// refs of charts OnRamp installs from the OnRamp tree at that ref. A spec
// value that differs from the inherited one is an override and must carry
// an override_reason; every resolved pin is recorded in the manifest.

// AetherOpsVersionsFile is the name of the pins document aether-ops ships
// in each release archive.
const AetherOpsVersionsFile = "versions.json"

// aetherOpsVersionsSchema is the versions.json schema_version this
// builder understands. aether-ops bumps it only when a field is removed
// or changes meaning.
const aetherOpsVersionsSchema = 1

// AetherOpsVersions is the versions.json document published with each
// aether-ops release: the component pins that release was validated with.
type AetherOpsVersions struct {
	SchemaVersion int `json:"schema_version"`
	AetherOps     struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	} `json:"aether_ops"`
	OnRamp struct {
		Repo string `json:"repo"`
		Ref  string `json:"ref"`
	} `json:"onramp"`
}

// ParseAetherOpsVersions decodes and validates a versions.json document.
func ParseAetherOpsVersions(data []byte) (*AetherOpsVersions, error) {
	var v AetherOpsVersions
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", AetherOpsVersionsFile, err)
	}
	if v.SchemaVersion != aetherOpsVersionsSchema {
		return nil, fmt.Errorf("%s has schema_version %d; this builder understands %d",
			AetherOpsVersionsFile, v.SchemaVersion, aetherOpsVersionsSchema)
	}
	if v.OnRamp.Repo == "" || v.OnRamp.Ref == "" {
		return nil, fmt.Errorf("%s does not state onramp.repo and onramp.ref", AetherOpsVersionsFile)
	}
	return &v, nil
}

// pinInput describes one pin to resolve.
type pinInput struct {
	// Name is the spec path of the pin, used in records and errors.
	Name string
	// Field is the spec field that sets the value, named in errors.
	Field string
	// ReasonField is the spec field that declares an override reason.
	ReasonField string
	// Explicit is the value the spec sets ("" when omitted).
	Explicit string
	// Reason is the override reason the spec declares.
	Reason string
	// Inherited is the value the lower layer states ("" when none).
	Inherited string
	// From names the lower-layer source, e.g. "onramp vars/main.yml k8s.rke2.version".
	From string
	// NoInheritNote explains why Inherited is empty, appended to errors.
	NoInheritNote string
	// ReasonOptional accepts an explicit value without a reason when
	// there is no lower layer to inherit from at all (the bundle adds
	// the component itself).
	ReasonOptional bool
	// Equal compares two values; nil means string equality.
	Equal func(a, b string) bool
}

// resolvePin applies the inheritance rule to one pin and returns the
// value to use plus the manifest record describing it.
//
//   - Inherited value, spec silent       → inherited.
//   - Inherited value, spec equal        → inherited (spec pin is redundant).
//   - Inherited value, spec different    → override; reason required.
//   - No inherited value, spec silent    → error.
//   - No inherited value, spec set       → override; reason required
//     unless ReasonOptional, in which case the value is the spec's own.
func resolvePin(in pinInput) (string, bundle.PinRecord, error) {
	equal := in.Equal
	if equal == nil {
		equal = func(a, b string) bool { return a == b }
	}
	rec := bundle.PinRecord{Name: in.Name, From: in.From}

	if in.Inherited != "" {
		if in.Explicit == "" || equal(in.Explicit, in.Inherited) {
			rec.Value = in.Inherited
			if in.Explicit != "" {
				rec.Value = in.Explicit
				log.Printf("note: %s %q matches %s; the spec pin is redundant and can be removed", in.Field, in.Explicit, in.From)
			}
			rec.Origin = bundle.PinInherited
			return rec.Value, rec, nil
		}
		if in.Reason == "" {
			return "", rec, fmt.Errorf(
				"%s: the spec pins %q but %s states %q. "+
					"Remove %s to inherit %q, or keep it and declare why in %s",
				in.Name, in.Explicit, in.From, in.Inherited, in.Field, in.Inherited, in.ReasonField)
		}
		rec.Value = in.Explicit
		rec.Origin = bundle.PinOverride
		rec.Inherited = in.Inherited
		rec.Reason = in.Reason
		return rec.Value, rec, nil
	}

	note := ""
	if in.NoInheritNote != "" {
		note = " (" + in.NoInheritNote + ")"
	}
	if in.Explicit == "" {
		if in.ReasonOptional {
			return "", rec, fmt.Errorf("%s: nothing to inherit it from%s; set %s", in.Name, note, in.Field)
		}
		return "", rec, fmt.Errorf("%s: %s states no value%s; set %s and declare why in %s",
			in.Name, in.From, note, in.Field, in.ReasonField)
	}
	if in.Reason == "" {
		if in.ReasonOptional {
			rec.Value = in.Explicit
			rec.Origin = bundle.PinSpec
			return rec.Value, rec, nil
		}
		return "", rec, fmt.Errorf("%s: the spec pins %q but %s states no value%s, so the pin is an override; declare why in %s",
			in.Name, in.Explicit, in.From, note, in.ReasonField)
	}
	rec.Value = in.Explicit
	rec.Origin = bundle.PinOverride
	rec.Reason = in.Reason
	return rec.Value, rec, nil
}

// sameGitRef reports whether two refs name the same commit by string:
// equal, or one a hex SHA prefix (at least 7 characters) of the other.
func sameGitRef(a, b string) bool {
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	return len(short) >= 7 && isHex(short) && isHex(long) && strings.HasPrefix(long, short)
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return s != ""
}

// sameGitRepo compares clone URLs ignoring a trailing slash and ".git".
func sameGitRepo(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimRight(strings.TrimSpace(s), "/")
		return strings.TrimSuffix(s, ".git")
	}
	return norm(a) == norm(b)
}

// ResolveOnrampSource fills spec.Onramp.Repo and spec.Onramp.Ref from the
// aether-ops release pins and returns their manifest records.
//
// versions is the bundled aether-ops release's versions.json, nil when
// the release predates it. When the bundle has no aether_ops section the
// spec's own repo and ref are used as-is.
func ResolveOnrampSource(spec *bundle.Spec, versions *AetherOpsVersions) ([]bundle.PinRecord, error) {
	o := spec.Onramp
	if o == nil {
		return nil, nil
	}

	var inRepo, inRef pinInput
	inRepo = pinInput{
		Name: "onramp.repo", Field: "onramp.repo", ReasonField: "onramp.override_reason",
		Explicit: o.Repo, Reason: o.OverrideReason, Equal: sameGitRepo,
	}
	inRef = pinInput{
		Name: "onramp.ref", Field: "onramp.ref", ReasonField: "onramp.override_reason",
		Explicit: o.Ref, Reason: o.OverrideReason, Equal: sameGitRef,
	}

	switch {
	case spec.AetherOps == nil:
		inRepo.ReasonOptional, inRef.ReasonOptional = true, true
		inRepo.NoInheritNote = "the bundle has no aether_ops section"
		inRef.NoInheritNote = inRepo.NoInheritNote
	case versions == nil:
		from := fmt.Sprintf("aether-ops %s", spec.AetherOps.Version)
		note := fmt.Sprintf("the release has no %s; it predates published pins", AetherOpsVersionsFile)
		inRepo.From, inRef.From = from, from
		inRepo.NoInheritNote, inRef.NoInheritNote = note, note
		// The upstream repo is a stable default; the ref is what the
		// spec has to state, and its reason covers the repo too.
		if inRepo.Explicit == "" {
			inRepo.Explicit = defaultOnrampRepo
		}
	default:
		inRepo.Inherited = versions.OnRamp.Repo
		inRef.Inherited = versions.OnRamp.Ref
		inRepo.From = fmt.Sprintf("aether-ops %s %s onramp.repo", spec.AetherOps.Version, AetherOpsVersionsFile)
		inRef.From = fmt.Sprintf("aether-ops %s %s onramp.ref", spec.AetherOps.Version, AetherOpsVersionsFile)
	}

	// The ref is resolved first so a missing pin is reported against
	// the field the spec has to set.
	ref, refRec, err := resolvePin(inRef)
	if err != nil {
		return nil, err
	}
	repo, repoRec, err := resolvePin(inRepo)
	if err != nil {
		return nil, err
	}
	o.Repo, o.Ref = repo, ref
	return []bundle.PinRecord{repoRec, refRec}, nil
}

// defaultOnrampRepo is the upstream OnRamp repository, used when an
// aether-ops release predates versions.json and the spec omits the repo.
const defaultOnrampRepo = "https://github.com/opennetworkinglab/aether-onramp.git"

// OnRamp values the bundle inherits RKE2 and Helm versions from.
var (
	onrampRKE2Version = bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "k8s.rke2.version"}
	onrampHelmVersion = bundle.OnrampValueRef{OnrampFile: "vars/main.yml", Key: "k8s.helm.version"}
)

// ReadOnrampValue reads the scalar at ref.Key in ref.OnrampFile under
// onrampDir. found is false when any key along the path is absent; an
// explicit empty string or null is found with an empty value. A value
// that is a mapping or sequence is an error.
func ReadOnrampValue(onrampDir string, ref bundle.OnrampValueRef) (value string, found bool, err error) {
	path := filepath.Join(onrampDir, filepath.FromSlash(ref.OnrampFile))
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", ref, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return "", false, fmt.Errorf("%s: parsing: %w", ref, err)
	}
	n := &root
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return "", false, nil
		}
		n = n.Content[0]
	}
	for _, seg := range ref.KeyPath() {
		if n.Kind != yaml.MappingNode {
			return "", false, nil
		}
		var next *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == seg {
				next = n.Content[i+1]
				break
			}
		}
		if next == nil {
			return "", false, nil
		}
		n = next
	}
	if n.Kind != yaml.ScalarNode {
		return "", true, fmt.Errorf("%s is not a scalar", ref)
	}
	if n.Tag == "!!null" {
		return "", true, nil
	}
	return strings.TrimSpace(n.Value), true, nil
}

// inheritFromOnramp reads ref from the OnRamp tree and returns the value
// rendered through ref.Format plus a note explaining an empty result.
//
// An absent key is an error, not an unpinned value: it means the key was
// renamed upstream or is misspelled in the spec, and treating it as
// "unpinned" would let an existing override pass without ever comparing
// against OnRamp. Only a key that is present with an empty or null value
// means OnRamp leaves the pin open.
func inheritFromOnramp(onrampDir string, ref bundle.OnrampValueRef) (value, note string, err error) {
	raw, found, err := ReadOnrampValue(onrampDir, ref)
	if err != nil {
		return "", "", err
	}
	switch {
	case !found:
		return "", "", fmt.Errorf("onramp %s has no key %s; the key was renamed upstream or the spec names it wrongly",
			ref.OnrampFile, ref.Key)
	case raw == "":
		return "", "the value is empty, so OnRamp leaves it unpinned", nil
	}
	return ref.Apply(raw), "", nil
}

// ResolveOnrampPins fills the RKE2 version, Helm version and helm chart
// refs that the spec inherits from the OnRamp checkout at onrampDir, and
// returns their manifest records. It must run against the unpatched
// clone: the bundle's own OnRamp patches rewrite some of these values.
//
// onrampDir is "" when the bundle ships no OnRamp; the spec's own values
// are then recorded as bundle-level pins.
func ResolveOnrampPins(spec *bundle.Spec, onrampDir string) ([]bundle.PinRecord, error) {
	var records []bundle.PinRecord

	// fromOnramp resolves one pin against an OnRamp value.
	fromOnramp := func(in pinInput, ref bundle.OnrampValueRef) (string, error) {
		in.From = ref.String()
		if onrampDir == "" {
			in.ReasonOptional = true
			in.NoInheritNote = "the bundle has no onramp section"
		} else {
			inherited, note, err := inheritFromOnramp(onrampDir, ref)
			if err != nil {
				return "", err
			}
			in.Inherited, in.NoInheritNote = inherited, note
		}
		v, rec, err := resolvePin(in)
		if err != nil {
			return "", err
		}
		records = append(records, rec)
		return v, nil
	}

	if spec.RKE2 != nil {
		v, err := fromOnramp(pinInput{
			Name: "rke2.version", Field: "rke2.version", ReasonField: "rke2.override_reason",
			Explicit: spec.RKE2.Version, Reason: spec.RKE2.OverrideReason,
		}, onrampRKE2Version)
		if err != nil {
			return nil, err
		}
		spec.RKE2.Version = v
	}

	if spec.Helm != nil {
		v, err := fromOnramp(pinInput{
			Name: "helm.version", Field: "helm.version", ReasonField: "helm.override_reason",
			Explicit: spec.Helm.Version, Reason: spec.Helm.OverrideReason,
		}, onrampHelmVersion)
		if err != nil {
			return nil, err
		}
		spec.Helm.Version = v
	}

	for i := range spec.HelmCharts {
		hc := &spec.HelmCharts[i]
		name := fmt.Sprintf("helm_charts[%s].ref", hc.Name)
		if hc.RefFrom == nil {
			records = append(records, bundle.PinRecord{Name: name, Value: hc.Ref, Origin: bundle.PinSpec})
			continue
		}
		v, err := fromOnramp(pinInput{
			Name: name, Field: name, ReasonField: fmt.Sprintf("helm_charts[%s].override_reason", hc.Name),
			Explicit: hc.Ref, Reason: hc.OverrideReason, Equal: sameGitRef,
		}, *hc.RefFrom)
		if err != nil {
			return nil, err
		}
		hc.Ref = v
	}

	for i := range spec.Manifests {
		m := &spec.Manifests[i]
		name := fmt.Sprintf("manifests[%s].version", m.Name)
		if m.VersionFrom == nil {
			records = append(records, bundle.PinRecord{Name: name, Value: m.Version, Origin: bundle.PinSpec})
			continue
		}
		v, err := fromOnramp(pinInput{
			Name: name, Field: name, ReasonField: fmt.Sprintf("manifests[%s].override_reason", m.Name),
			Explicit: m.Version, Reason: m.OverrideReason,
		}, *m.VersionFrom)
		if err != nil {
			return nil, err
		}
		m.Version = v
	}

	return records, nil
}
