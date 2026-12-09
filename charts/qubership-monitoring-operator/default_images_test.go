package chart_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// floatingTag matches an image reference with a branch-like tag. A reference pinned by digest
// (the tag is followed by "@sha256:") is immutable and therefore allowed.
var floatingTag = regexp.MustCompile(`[\w./-]+:(?:main|master|latest)(@sha256:)?`)

func TestDefaultProjectImagesArePinnedToAppVersion(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is required to render the operator chart")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	chartDir := filepath.Dir(file)
	appVersion := chartAppVersion(t, chartDir)

	out, err := exec.Command("helm", "template", "m", chartDir,
		"--set", "integrationTests.install=true").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	// Templates checked out with CRLF line endings render lines that end in a carriage return.
	rendered := strings.ReplaceAll(string(out), "\r", "")

	for _, name := range []string{
		"qubership-monitoring-operator",
		"qubership-monitoring-int-tests",
		"qubership-etcd-certs-to-secret",
	} {
		want := "image: ghcr.io/netcracker/" + name + ":" + appVersion + "\n"
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered chart has no %q", strings.TrimSpace(want))
		}
	}
	for _, m := range floatingTag.FindAllStringSubmatch(rendered, -1) {
		if m[1] == "" {
			t.Errorf("default image %q uses a floating tag", m[0])
		}
	}
}

func chartAppVersion(t *testing.T, chartDir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "appVersion:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	t.Fatal("Chart.yaml has no appVersion")
	return ""
}
