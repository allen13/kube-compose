package compose

import (
	"strings"
	"testing"
)

const baseFile = `
services:
  web:
    image: nginx:1.27
    ports:
      - "80"
    environment:
      LOG_LEVEL: info
      FEATURE_X: "0"
    command: ["nginx", "-g", "daemon off;"]
`

const overrideFile = `
services:
  web:
    image: nginx:1.27.3
    ports:
      - "8080:80"
    environment:
      FEATURE_X: "1"
      DEBUG: "true"
    command: ["nginx", "-c", "/etc/nginx.conf"]
  sidecar:
    image: example/sidecar:latest
`

func mustParse(t *testing.T, s string) *File {
	t.Helper()
	f, err := Parse(strings.NewReader(s), nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return f
}

func TestMergeAddsNewService(t *testing.T) {
	out := Merge(mustParse(t, baseFile), mustParse(t, overrideFile))
	if _, ok := out.Services["sidecar"]; !ok {
		t.Error("sidecar from override should appear in merged file")
	}
}

func TestMergeScalarLastWins(t *testing.T) {
	out := Merge(mustParse(t, baseFile), mustParse(t, overrideFile))
	if got := out.Services["web"].Image; got != "nginx:1.27.3" {
		t.Errorf("image last-wins: got %q, want nginx:1.27.3", got)
	}
}

func TestMergeListsAppend(t *testing.T) {
	out := Merge(mustParse(t, baseFile), mustParse(t, overrideFile))
	ports := out.Services["web"].Ports
	if len(ports) != 2 {
		t.Errorf("ports should be appended: got %d entries, want 2 (%v)", len(ports), ports)
	}
}

func TestMergeMapsMerge(t *testing.T) {
	out := Merge(mustParse(t, baseFile), mustParse(t, overrideFile))
	env := out.Services["web"].Environment
	if env["LOG_LEVEL"] != "info" {
		t.Errorf("base env should survive: %v", env)
	}
	if env["FEATURE_X"] != "1" {
		t.Errorf("override env should win: %v", env)
	}
	if env["DEBUG"] != "true" {
		t.Errorf("new env key should be added: %v", env)
	}
}

func TestMergeCommandReplaces(t *testing.T) {
	out := Merge(mustParse(t, baseFile), mustParse(t, overrideFile))
	cmd := out.Services["web"].Command
	if len(cmd) != 3 || cmd[0] != "nginx" || cmd[1] != "-c" {
		t.Errorf("command should be replaced wholesale, got %v", cmd)
	}
}
