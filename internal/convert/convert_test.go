package convert

import (
	"strings"
	"testing"

	"github.com/allen13/kube-compose/internal/compose"
	"github.com/allen13/kube-compose/internal/kube"
)

const sample = `
services:
  web:
    image: nginx:1.27
    ports:
      - "8080:80"
    environment:
      A: "1"
      B: "2"
    volumes:
      - ./html:/usr/share/nginx/html:ro
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost/"]
      interval: 30s
      timeout: 5s
      retries: 3
  db:
    image: postgres:16
    volumes:
      - dbdata:/var/lib/postgres
volumes:
  dbdata:
`

func parse(t *testing.T, s string) *compose.File {
	t.Helper()
	f, err := compose.Parse(strings.NewReader(s), nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return f
}

func TestConvertProducesExpectedKinds(t *testing.T) {
	res, err := Convert(parse(t, sample), Options{})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	got := map[string]int{}
	for _, o := range res.Objects {
		got[o.GetKind()]++
	}
	want := map[string]int{
		"Deployment":            2,
		"Service":               1, // only web has ports
		"PersistentVolumeClaim": 1, // dbdata
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("kind %s: got %d, want %d (full: %v)", k, got[k], v, got)
		}
	}
}

func TestPortMappingHostVsContainer(t *testing.T) {
	res, _ := Convert(parse(t, sample), Options{})
	for _, o := range res.Objects {
		s, ok := o.(*kube.Service)
		if !ok || s.Metadata.Name != "web" {
			continue
		}
		if len(s.Spec.Ports) != 1 {
			t.Fatalf("ports: %#v", s.Spec.Ports)
		}
		p := s.Spec.Ports[0]
		if p.Port != 8080 || p.TargetPort != 80 {
			t.Errorf("expected port=8080 target=80, got %+v", p)
		}
		return
	}
	t.Fatal("web Service not found")
}

func TestRelativeBindWarnings(t *testing.T) {
	res, _ := Convert(parse(t, sample), Options{})
	if len(res.Warnings) == 0 {
		t.Fatal("expected a warning for relative bind path")
	}
	if !strings.Contains(res.Warnings[0], "non-absolute") {
		t.Errorf("warning text: %q", res.Warnings[0])
	}
}

func TestEnvSortedDeterministic(t *testing.T) {
	res, _ := Convert(parse(t, sample), Options{})
	for _, o := range res.Objects {
		d, ok := o.(*kube.Deployment)
		if !ok || d.Metadata.Name != "web" {
			continue
		}
		env := d.Spec.Template.Spec.Containers[0].Env
		if len(env) != 2 || env[0].Name != "A" || env[1].Name != "B" {
			t.Errorf("env not sorted: %+v", env)
		}
		return
	}
	t.Fatal("web Deployment not found")
}

func TestNamedVolumeBecomesPVC(t *testing.T) {
	res, _ := Convert(parse(t, sample), Options{DefaultStorageSize: "5Gi"})
	for _, o := range res.Objects {
		pvc, ok := o.(*kube.PersistentVolumeClaim)
		if !ok {
			continue
		}
		if pvc.Metadata.Name != "dbdata" {
			t.Errorf("pvc name: %s", pvc.Metadata.Name)
		}
		if got := pvc.Spec.Resources.Requests["storage"]; got != "5Gi" {
			t.Errorf("storage size: %s", got)
		}
		return
	}
	t.Fatal("PVC not found")
}

func TestParseDurationSeconds(t *testing.T) {
	cases := []struct {
		in   string
		want int32
		ok   bool
	}{
		{"30s", 30, true},
		{"1m30s", 90, true},
		{"500ms", 0, false}, // <1s rounds to unset
		{"2m", 120, true},
		{"", 0, false},
		{"garbage", 0, false},
	}
	for _, c := range cases {
		got, ok := parseDurationSeconds(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("parseDurationSeconds(%q) = (%d, %v), want (%d, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestBuildWithoutImageErrors(t *testing.T) {
	const yml = `
services:
  app:
    build: ./Dockerfile
`
	_, err := Convert(parse(t, yml), Options{})
	if err == nil {
		t.Fatal("expected error when build: is set without image:")
	}
	if !strings.Contains(err.Error(), "build:") {
		t.Errorf("error should mention build:, got: %v", err)
	}
}

func TestBuildWithImageWarns(t *testing.T) {
	const yml = `
services:
  app:
    image: registry.example.com/app:v1
    build: ./Dockerfile
`
	res, err := Convert(parse(t, yml), Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "build:") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a build: warning in: %v", res.Warnings)
	}
}

func TestDNSName(t *testing.T) {
	cases := map[string]string{
		"web":           "web",
		"my_service":    "my-service",
		"My_Service":    "my-service",
		"a.b.c":         "a-b-c",
		"with spaces":   "with-spaces",
		"-leading":      "leading",
		"trailing-":     "trailing",
		"":              "",
		strings.Repeat("a", 100): strings.Repeat("a", 63),
	}
	for in, want := range cases {
		if got := dnsName(in); got != want {
			t.Errorf("dnsName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConvertMemory(t *testing.T) {
	cases := map[string]string{
		"256m":  "256Mi",
		"256mb": "256Mi",
		"1g":    "1Gi",
		"512":   "512", // no unit → passthrough
	}
	for in, want := range cases {
		if got := convertMemory(in); got != want {
			t.Errorf("convertMemory(%q) = %q, want %q", in, got, want)
		}
	}
}
