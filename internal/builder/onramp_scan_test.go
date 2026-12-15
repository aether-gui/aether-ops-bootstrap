package builder

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestScanOnrampDependencies(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "deps", "role", "tasks", "main.yml"), `
- name: install apt deps
  ansible.builtin.apt:
    name:
      - python3-pip
      - python3-venv

- name: generic package module still matters on ubuntu
  package:
    name: python3-docker

- name: inline pip names
  pip:
    name:
      - requests==2.31.0
      - urllib3==2.2.1

- name: requirements file
  ansible.builtin.pip:
    requirements: ../files/requirements.txt

- name: shell pip installs
  ansible.builtin.shell: |
    python3 -m pip install pyyaml==6.0.2
    pip install charset-normalizer==3.3.2

- name: shell pip requirements file
  command: pip install -r ../files/shell-requirements.txt

- name: loop-driven apt packages
  apt:
    name: "{{ item }}"
  loop:
    - iproute2
    - net-tools

- name: add docker repo
  copy:
    dest: /etc/apt/sources.list.d/docker.sources
    content: |
      Types: deb
      URIs: https://download.docker.com/linux/ubuntu
      Suites: noble
      Components: stable
`)

	writeOnrampScanTestFile(t, filepath.Join(root, "deps", "role", "files", "requirements.txt"), `
ansible-core==2.17.1
-r nested.txt
# comment
`)

	writeOnrampScanTestFile(t, filepath.Join(root, "deps", "role", "files", "nested.txt"), `
docker==7.1.0
`)

	writeOnrampScanTestFile(t, filepath.Join(root, "deps", "role", "files", "shell-requirements.txt"), `
certifi==2024.2.2
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}

	wantApt := []string{"iproute2", "net-tools", "python3-docker", "python3-pip", "python3-venv"}
	if !reflect.DeepEqual(scan.AptPackages, wantApt) {
		t.Fatalf("AptPackages = %#v, want %#v", scan.AptPackages, wantApt)
	}
	if got := scan.AptSources["iproute2"]; len(got) != 1 || got[0] != filepath.Join(root, "deps", "role", "tasks", "main.yml") {
		t.Fatalf("AptSources[iproute2] = %#v", got)
	}
	if len(scan.AptRepositories) != 1 {
		t.Fatalf("AptRepositories = %#v, want 1 entry", scan.AptRepositories)
	}
	if scan.AptRepositories[0].Name != "docker" || scan.AptRepositories[0].URL != "https://download.docker.com/linux/ubuntu" {
		t.Fatalf("AptRepositories[0] = %#v", scan.AptRepositories[0])
	}
	if got := scan.AptRepoSources["docker"]; len(got) != 1 || got[0] != filepath.Join(root, "deps", "role", "tasks", "main.yml") {
		t.Fatalf("AptRepoSources[docker] = %#v", got)
	}

	wantPip := []string{"ansible-core==2.17.1", "certifi==2024.2.2", "charset-normalizer==3.3.2", "docker==7.1.0", "pyyaml==6.0.2", "requests==2.31.0", "urllib3==2.2.1"}
	if !reflect.DeepEqual(scan.PipRequirements, wantPip) {
		t.Fatalf("PipRequirements = %#v, want %#v", scan.PipRequirements, wantPip)
	}

	if len(scan.Unresolved) != 0 {
		t.Fatalf("Unresolved = %#v, want empty", scan.Unresolved)
	}
}

func TestScanOnrampDependenciesTracksUnresolved(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "tasks.yml"), `
- apt:
    name: "{{ runtime_pkg }}"
- pip:
    requirements: /tmp/requirements.txt
- ansible.builtin.pip:
    name: "{{ runtime_pip_pkg }}"
- shell: pip install https://example.com/pkg.whl
- apt:
    name: "{{ item }}"
  loop: "{{ packages }}"
`)

	writeOnrampScanTestFile(t, filepath.Join(root, "reqs.txt"), `
git+https://example.com/repo.git
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}

	if len(scan.Unresolved) != 5 {
		t.Fatalf("len(Unresolved) = %d, want 5 (%#v)", len(scan.Unresolved), scan.Unresolved)
	}
}

func TestScanOnrampDependenciesWithItemsScalarList(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "tasks.yml"), `
- ansible.builtin.apt:
    name: "{{ item }}"
  with_items: curl, wget
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}

	wantApt := []string{"curl", "wget"}
	if !reflect.DeepEqual(scan.AptPackages, wantApt) {
		t.Fatalf("AptPackages = %#v, want %#v", scan.AptPackages, wantApt)
	}
	if len(scan.Unresolved) != 0 {
		t.Fatalf("Unresolved = %#v, want empty", scan.Unresolved)
	}
}

func TestScanOnrampDependenciesIgnoresAbsentAptTasks(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "tasks.yml"), `
- name: remove conflicting docker packages
  apt:
    name:
      - docker.io
      - podman-docker
      - runc
    state: absent

- name: install docker packages
  apt:
    name:
      - docker-ce
      - docker-ce-cli
    state: present
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}

	wantApt := []string{"docker-ce", "docker-ce-cli"}
	if !reflect.DeepEqual(scan.AptPackages, wantApt) {
		t.Fatalf("AptPackages = %#v, want %#v", scan.AptPackages, wantApt)
	}
	if len(scan.Unresolved) != 0 {
		t.Fatalf("Unresolved = %#v, want empty", scan.Unresolved)
	}
}

func TestScanOnrampDependenciesRequirementsOutsideRepo(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "tasks.yml"), `
- pip:
    requirements: ../outside.txt
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}
	if len(scan.Unresolved) != 1 {
		t.Fatalf("len(Unresolved) = %d, want 1 (%#v)", len(scan.Unresolved), scan.Unresolved)
	}
}

func TestResolveJinjaDefault(t *testing.T) {
	tests := []struct {
		input  string
		want   string
		wantOK bool
	}{
		{"{{ foo | default('bar') }}", "bar", true},
		{`{{ foo | default("baz") }}`, "baz", true},
		{"{{ (x.y | default({})).z | default('fallback') }}", "fallback", true},
		{"{{ runtime_pkg }}", "", false},                                                                             // no default filter
		{"{{ foo | default([]) }}", "", false},                                                                       // non-string default
		{"{{ foo | default(bar) }}", "", false},                                                                      // variable default
		{"  {{ foo | default('trimmed') }}  ", "trimmed", true},                                                      // whitespace
		{"{{ (ocudu.dpdk | default({})).rt_kernel_pkg | default('linux-realtime', true) }}", "linux-realtime", true}, // boolean 2nd arg
		{"{{ foo | default('bar', false) }}", "bar", true},                                                           // boolean 2nd arg false
	}
	for _, tt := range tests {
		got, ok := resolveJinjaDefault(tt.input)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("resolveJinjaDefault(%q) = (%q, %v), want (%q, %v)", tt.input, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestScanOnrampDependenciesResolvesJinjaDefaults(t *testing.T) {
	root := t.TempDir()

	writeOnrampScanTestFile(t, filepath.Join(root, "tasks.yml"), `
- apt:
    name: "{{ (ocudu.dpdk | default({})).rt_kernel_pkg | default('linux-realtime', true) }}"
`)

	scan, err := ScanOnrampDependencies(root)
	if err != nil {
		t.Fatalf("ScanOnrampDependencies: %v", err)
	}

	wantApt := []string{"linux-realtime"}
	if !reflect.DeepEqual(scan.AptPackages, wantApt) {
		t.Fatalf("AptPackages = %#v, want %#v", scan.AptPackages, wantApt)
	}
	if len(scan.Unresolved) != 0 {
		t.Fatalf("Unresolved = %#v, want empty", scan.Unresolved)
	}
}

func writeOnrampScanTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// onrampImageTree mirrors the image-bearing files of OnRamp 9a015eb.
var onrampImageTree = map[string]string{
	"deps/common/roles/preflight/defaults/main.yml": `preflight_min_cpus: 4
preflight_probe_image: "ghcr.io/omec-project/pod-init:rel-1.3.2"
preflight_probe_image_purge: true
`,
	"deps/ocudu/roles/gNB/defaults/main.yml": `ocudu:
  docker:
    container:
      gnb_image: aetherproject/ocudu:rel-1.1.0
    preflight:
      probe_image: "ghcr.io/omec-project/pod-init:rel-1.3.2"
      purge_probe_image: true
`,
	"deps/ocudu/roles/uEsimulator/defaults/main.yml": `ocudu:
  docker:
    container:
      ue_image: aetherproject/srsran-ue:rel-1.1.0
`,
	"deps/gnbsim/roles/docker/defaults/main.yml": `gnbsim:
  docker:
    container:
      image: ghcr.io/omec-project/5gc-gnbsim:rel-2.3.3
`,
	"deps/oai/roles/gNb/defaults/main.yml": `oai:
  docker:
    container:
      gnb_image: oaisoftwarealliance/oai-gnb:2026.w10
`,
	"vars/main.yml": `gnbsim:
  docker:
    container:
      image: ghcr.io/omec-project/5gc-gnbsim:rel-2.3.3
core:
  helm:
    chart_ref: oci://ghcr.io/omec-project/sd-core
`,
	"vars/main-ocudu.yml": `ocudu:
  docker:
    container:
      gnb_image: aetherproject/ocudu:rel-1.2.0
      ue_image: aetherproject/srsran-ue:rel-1.1.0
`,
	"vars/main-oai.yml": `oai:
  docker:
    container:
      gnb_image: oaisoftwarealliance/oai-gnb:2026.w10
`,
}

func TestScanOnrampImages(t *testing.T) {
	root := writeTree(t, onrampImageTree)
	scan, err := ScanOnrampImages(root, []string{"common", "ocudu", "gnbsim"})
	if err != nil {
		t.Fatalf("ScanOnrampImages: %v", err)
	}
	want := []string{
		"docker.io/aetherproject/ocudu:rel-1.1.0",
		"docker.io/aetherproject/ocudu:rel-1.2.0", // blueprint override is bundled too
		"docker.io/aetherproject/srsran-ue:rel-1.1.0",
		"ghcr.io/omec-project/5gc-gnbsim:rel-2.3.3",
		"ghcr.io/omec-project/pod-init:rel-1.3.2",
	}
	if strings.Join(scan.Images, "\n") != strings.Join(want, "\n") {
		t.Errorf("images =\n%s\nwant\n%s", strings.Join(scan.Images, "\n"), strings.Join(want, "\n"))
	}
	if len(scan.Unresolved) != 0 {
		t.Errorf("unresolved = %v", scan.Unresolved)
	}
	src := scan.Sources["ghcr.io/omec-project/pod-init:rel-1.3.2"]
	wantSrc := []string{
		"deps/common/roles/preflight/defaults/main.yml preflight_probe_image",
		"deps/ocudu/roles/gNB/defaults/main.yml ocudu.docker.preflight.probe_image",
	}
	if strings.Join(src, "|") != strings.Join(wantSrc, "|") {
		t.Errorf("pod-init sources = %v", src)
	}
	for _, img := range scan.Images {
		if strings.Contains(img, "oai") {
			t.Errorf("unselected component image %s was scanned", img)
		}
	}
}

func TestScanOnrampImagesUnknownComponent(t *testing.T) {
	root := writeTree(t, onrampImageTree)
	_, err := ScanOnrampImages(root, []string{"ocudu", "srsran"})
	if err == nil || !strings.Contains(err.Error(), "deps/srsran") {
		t.Fatalf("expected missing component error, got %v", err)
	}
}

func TestScanOnrampImagesUnresolved(t *testing.T) {
	root := writeTree(t, map[string]string{
		"deps/x/roles/r/defaults/main.yml": `x:
  image: "{{ registry }}/x:1"
  fallback_image: "{{ x_image | default('ghcr.io/example/x:2') }}"
  latest_image: ghcr.io/example/untagged
`,
	})
	scan, err := ScanOnrampImages(root, []string{"x"})
	if err != nil {
		t.Fatalf("ScanOnrampImages: %v", err)
	}
	if strings.Join(scan.Images, ",") != "ghcr.io/example/x:2" {
		t.Errorf("images = %v", scan.Images)
	}
	if len(scan.Unresolved) != 2 {
		t.Fatalf("unresolved = %v", scan.Unresolved)
	}
	joined := strings.Join(scan.Unresolved, "\n")
	if !strings.Contains(joined, "templated") || !strings.Contains(joined, "untagged") {
		t.Errorf("unresolved = %v", scan.Unresolved)
	}
}

func TestQualifyImageRef(t *testing.T) {
	cases := map[string]string{
		"busybox:1.37":                        "docker.io/library/busybox:1.37",
		"aetherproject/ocudu:rel-1.1.0":       "docker.io/aetherproject/ocudu:rel-1.1.0",
		"ghcr.io/omec-project/pod-init:rel-1": "ghcr.io/omec-project/pod-init:rel-1",
		"localhost/x:1":                       "localhost/x:1",
		"registry.local:5000/x:1":             "registry.local:5000/x:1",
		"docker.io/aetherproject/ocudu:rel-1": "docker.io/aetherproject/ocudu:rel-1",
	}
	for in, want := range cases {
		if got := qualifyImageRef(in); got != want {
			t.Errorf("qualifyImageRef(%q) = %q, want %q", in, got, want)
		}
	}
}
