package chart_test

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestDefaultProjectImagesUseAppVersion(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is required to render the operator chart")
	}
	chart, err := os.ReadFile("Chart.yaml")
	if err != nil {
		t.Fatal(err)
	}
	version := regexp.MustCompile(`(?m)^appVersion:[ \t]*([0-9]+\.[0-9]+\.[0-9]+)[ \t]*\r?$`).FindSubmatch(chart)
	if version == nil {
		t.Fatal("Chart.yaml must declare appVersion as MAJOR.MINOR.PATCH")
	}

	cmd := exec.Command("helm", "template", "monitoring", ".", "--set", "integrationTests.install=true")
	rendered, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("helm template: %v\n%s", err, exit.Stderr)
		}
		t.Fatal(err)
	}

	for _, name := range []string{
		"qubership-monitoring-operator",
		"qubership-monitoring-int-tests",
		"qubership-etcd-certs-to-secret",
	} {
		prefix := "ghcr.io/netcracker/" + name + ":"
		want := prefix + string(version[1])
		found := false
		for _, line := range strings.Split(string(rendered), "\n") {
			value, isImage := strings.CutPrefix(strings.TrimSpace(line), "image:")
			image := strings.Trim(strings.TrimSpace(value), `"'`)
			if !isImage || !strings.HasPrefix(image, prefix) {
				continue
			}
			found = true
			if image != want {
				t.Errorf("default image = %q, want %q", image, want)
			}
		}
		if !found {
			t.Errorf("no default image rendered for %s", name)
		}
	}
}
