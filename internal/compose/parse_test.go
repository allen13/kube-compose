package compose

import (
	"strings"
	"testing"
)

const validCompose = `
services:
  web:
    image: nginx:1.27
    ports:
      - "80"
`

const typoCompose = `
services:
  web:
    image: nginx:1.27
    enviroment:
      FOO: bar
`

const tolerableExtras = `
services:
  web:
    image: nginx:1.27
    cap_add: [NET_ADMIN]
    extra_hosts:
      - "host.docker.internal:host-gateway"
    privileged: false
    network_mode: bridge
    stop_signal: SIGTERM
    stop_grace_period: 30s
`

func TestParseLenientAcceptsTypos(t *testing.T) {
	if _, err := Parse(strings.NewReader(typoCompose), nil); err != nil {
		t.Errorf("lenient parse should accept unknown fields, got: %v", err)
	}
}

func TestParseStrictRejectsTypos(t *testing.T) {
	_, err := Parse(strings.NewReader(typoCompose), &ParseOptions{Strict: true})
	if err == nil {
		t.Fatal("expected strict parse to reject `enviroment:` typo")
	}
	if !strings.Contains(err.Error(), "enviroment") {
		t.Errorf("error should mention the offending field, got: %v", err)
	}
}

func TestParseStrictAcceptsTolerableFields(t *testing.T) {
	// These are real compose fields we don't *implement* but recognize so
	// strict parsers don't reject realistic compose files.
	if _, err := Parse(strings.NewReader(tolerableExtras), &ParseOptions{Strict: true}); err != nil {
		t.Errorf("strict parse should accept recognized-but-unsupported fields, got: %v", err)
	}
}

func TestParseStrictAcceptsValidFile(t *testing.T) {
	if _, err := Parse(strings.NewReader(validCompose), &ParseOptions{Strict: true}); err != nil {
		t.Errorf("strict parse should accept fully-valid compose, got: %v", err)
	}
}
