// Package integration_test runs golden-file conversion tests.
//
// Each subdirectory of this folder is a fixture with the layout:
//
//	<name>/
//	  compose.yml     compose input (required)
//	  expected.yml    golden Kubernetes output (required, see -update)
//	  actual.yml      regenerated each run for inspection
//	  opts.yml        optional Convert options override
//
// Run:  go test ./integration
// Refresh goldens:  go test ./integration -update
package integration_test

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/allen13/kube-compose/internal/compose"
	"github.com/allen13/kube-compose/internal/convert"
)

var update = flag.Bool("update", false, "rewrite expected.yml from current output")

func TestFixtures(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read fixtures dir: %v", err)
	}
	var ran int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := e.Name()
		composePath := filepath.Join(dir, "compose.yml")
		if _, err := os.Stat(composePath); err != nil {
			continue // not a fixture
		}
		ran++
		t.Run(dir, func(t *testing.T) { runFixture(t, dir) })
	}
	if ran == 0 {
		t.Fatal("no fixtures discovered")
	}
}

type fixtureOpts struct {
	Namespace         string `yaml:"namespace"`
	Storage           string `yaml:"storage"`
	ServiceType       string `yaml:"service_type"`
	Strict            bool   `yaml:"strict"`
	Ingress           bool   `yaml:"ingress"`
	IngressHostSuffix string `yaml:"ingress_host_suffix"`
	IngressClassName  string `yaml:"ingress_class"`
}

func runFixture(t *testing.T, dir string) {
	t.Helper()

	var fo fixtureOpts
	if data, err := os.ReadFile(filepath.Join(dir, "opts.yml")); err == nil {
		if err := yaml.Unmarshal(data, &fo); err != nil {
			t.Fatalf("parse opts.yml: %v", err)
		}
	}

	// A fixture may include additional compose.<NAME>.yml files to exercise
	// multi-file merge. We always load compose.yml first (the base), then
	// any compose.*.yml override files in lexicographic order.
	matches, err := filepath.Glob(filepath.Join(dir, "compose.*.yml"))
	if err != nil {
		t.Fatalf("glob compose overrides: %v", err)
	}
	files := append([]string{filepath.Join(dir, "compose.yml")}, matches...)
	parsed := make([]*compose.File, 0, len(files))
	for _, p := range files {
		f, err := compose.ParseFile(p, &compose.ParseOptions{Strict: fo.Strict})
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		parsed = append(parsed, f)
	}
	cf := compose.Merge(parsed...)

	opts := convert.Options{
		Namespace:          fo.Namespace,
		DefaultStorageSize: fo.Storage,
		ServiceType:        fo.ServiceType,
		Ingress:            fo.Ingress,
		IngressHostSuffix:  fo.IngressHostSuffix,
		IngressClassName:   fo.IngressClassName,
	}

	res, err := convert.Convert(cf, opts)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for _, o := range res.Objects {
		if err := enc.Encode(o); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	enc.Close()
	got := buf.Bytes()

	// Always write actual.yml — it's the human-inspectable record of the
	// last conversion. Cheap, and lets you compare against expected.yml in
	// any diff tool when a test fails.
	actualPath := filepath.Join(dir, "actual.yml")
	if err := os.WriteFile(actualPath, got, 0o644); err != nil {
		t.Fatalf("write actual.yml: %v", err)
	}

	expectedPath := filepath.Join(dir, "expected.yml")
	if *update {
		if err := os.WriteFile(expectedPath, got, 0o644); err != nil {
			t.Fatalf("write expected.yml: %v", err)
		}
		t.Logf("updated %s", expectedPath)
		return
	}

	want, err := os.ReadFile(expectedPath)
	if err != nil {
		t.Fatalf("read expected.yml (run with -update to create): %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("output mismatch for %s\nrun: go test ./integration -update\n%s",
			dir, simpleDiff(string(want), string(got)))
	}
}

// simpleDiff produces a compact line-by-line diff so a failing test points
// directly at the divergent region without pulling in a diff library.
func simpleDiff(want, got string) string {
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	var b strings.Builder
	max := len(wantLines)
	if len(gotLines) > max {
		max = len(gotLines)
	}
	for i := 0; i < max; i++ {
		var w, g string
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if w == g {
			continue
		}
		fmt.Fprintf(&b, "  line %d:\n  - %s\n  + %s\n", i+1, w, g)
		// Cap at a handful of differences — the rest is usually cascading.
		if strings.Count(b.String(), "line ") >= 5 {
			b.WriteString("  ... (truncated)\n")
			break
		}
	}
	return b.String()
}
