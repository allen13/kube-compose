package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/allen13/kube-compose/internal/compose"
	"github.com/allen13/kube-compose/internal/convert"
	"github.com/allen13/kube-compose/internal/kube"
)

const defaultComposeFile = "docker-compose.yml"

const usage = `kube-compose — convert a docker-compose file to Kubernetes manifests.

Usage:
  kube-compose [flags]

Flags:
  -f, --file PATH       Path to compose file (repeatable; later files override
                        earlier ones per docker compose merge rules; default: docker-compose.yml)
  -o, --out PATH        Output file (default: stdout) or directory (with --split)
      --split           Write one file per resource into the --out directory
  -n, --namespace NAME  Set metadata.namespace on every resource
      --storage SIZE    Default size for synthesized PVCs (default: 1Gi)
      --service-type T  Service type: ClusterIP|NodePort|LoadBalancer (default: ClusterIP)
      --ingress         Emit a basic Ingress per service that exposes ports
      --ingress-host-suffix DOMAIN
                        DNS suffix appended to ingress hosts (e.g. example.local)
      --ingress-class NAME
                        Sets .spec.ingressClassName on emitted Ingresses
      --strict          Reject unknown fields in the compose file (catches typos)
  -h, --help            Show this help
`

type cliFlags struct {
	files             stringList
	out               string
	split             bool
	namespace         string
	storage           string
	strict            bool
	serviceType       string
	ingress           bool
	ingressHostSuffix string
	ingressClassName  string
	help              bool
}

// stringList is a flag.Value that accumulates repeated -f values so we can
// support `-f base.yml -f override.yml` like docker compose itself does.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func parseFlags(args []string) (*cliFlags, error) {
	c := &cliFlags{storage: "1Gi"}
	fs := flag.NewFlagSet("kube-compose", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // we print our own usage
	fs.Var(&c.files, "f", "")
	fs.Var(&c.files, "file", "")
	fs.StringVar(&c.out, "o", c.out, "")
	fs.StringVar(&c.out, "out", c.out, "")
	fs.BoolVar(&c.split, "split", c.split, "")
	fs.StringVar(&c.namespace, "n", c.namespace, "")
	fs.StringVar(&c.namespace, "namespace", c.namespace, "")
	fs.StringVar(&c.storage, "storage", c.storage, "")
	fs.StringVar(&c.serviceType, "service-type", c.serviceType, "")
	fs.BoolVar(&c.ingress, "ingress", c.ingress, "")
	fs.StringVar(&c.ingressHostSuffix, "ingress-host-suffix", c.ingressHostSuffix, "")
	fs.StringVar(&c.ingressClassName, "ingress-class", c.ingressClassName, "")
	fs.BoolVar(&c.strict, "strict", c.strict, "")
	fs.BoolVar(&c.help, "h", c.help, "")
	fs.BoolVar(&c.help, "help", c.help, "")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return c, nil
}

func main() {
	c, err := parseFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if c.help {
		fmt.Print(usage)
		return
	}

	files := c.files
	if len(files) == 0 {
		files = []string{defaultComposeFile}
	}
	parsed := make([]*compose.File, 0, len(files))
	for _, path := range files {
		f, err := compose.ParseFile(path, &compose.ParseOptions{Strict: c.strict})
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		parsed = append(parsed, f)
	}
	cf := compose.Merge(parsed...)

	res, err := convert.Convert(cf, convert.Options{
		Namespace:          c.namespace,
		DefaultStorageSize: c.storage,
		ServiceType:        c.serviceType,
		Ingress:            c.ingress,
		IngressHostSuffix:  c.ingressHostSuffix,
		IngressClassName:   c.ingressClassName,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}

	if err := write(res.Objects, c); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func write(objs []kube.Object, c *cliFlags) error {
	if c.split {
		dir := c.out
		if dir == "" {
			dir = "manifests"
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, o := range objs {
			fn := fmt.Sprintf("%s-%s.yaml", strings.ToLower(o.GetKind()), o.GetName())
			path := filepath.Join(dir, fn)
			if err := writeYAMLFile(path, o); err != nil {
				return err
			}
		}
		fmt.Fprintf(os.Stderr, "wrote %d manifests to %s\n", len(objs), dir)
		return nil
	}

	var w io.Writer = os.Stdout
	if c.out != "" {
		fh, err := os.Create(c.out)
		if err != nil {
			return err
		}
		defer fh.Close()
		w = fh
	}
	return writeYAMLStream(w, objs)
}

func writeYAMLStream(w io.Writer, objs []kube.Object) error {
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	defer enc.Close()
	for _, o := range objs {
		if err := enc.Encode(o); err != nil {
			return err
		}
	}
	return nil
}

func writeYAMLFile(path string, o kube.Object) error {
	fh, err := os.Create(path)
	if err != nil {
		return err
	}
	defer fh.Close()
	enc := yaml.NewEncoder(fh)
	enc.SetIndent(2)
	defer enc.Close()
	return enc.Encode(o)
}
