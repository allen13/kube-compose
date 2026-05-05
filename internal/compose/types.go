package compose

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// File mirrors the subset of the Docker Compose v3 schema we care about for
// translating into Kubernetes resources. With strict parsing on (see
// ParseStrict), only fields declared here are accepted — typos like
// `enviroment:` will surface as decode errors. Fields tagged with the
// `unsupported:` comment are recognized so they don't trip strict mode but
// have no effect on the generated manifests.
type File struct {
	Version  string             `yaml:"version"`
	Services map[string]Service `yaml:"services"`
	Volumes  map[string]Volume  `yaml:"volumes"`
	Secrets  map[string]Secret  `yaml:"secrets"`
	Configs  map[string]Config  `yaml:"configs"`
	Networks map[string]any     `yaml:"networks"` // unsupported: parsed but ignored

	baseDir string `yaml:"-"`
}

type Service struct {
	Image       string          `yaml:"image"`
	Command     StringList      `yaml:"command"`
	Entrypoint  StringList      `yaml:"entrypoint"`
	Environment EnvMap          `yaml:"environment"`
	Ports       []Port          `yaml:"ports"`
	Volumes     []ServiceVolume `yaml:"volumes"`
	DependsOn   StringList      `yaml:"depends_on"`
	Restart     string          `yaml:"restart"`
	Labels      Labels          `yaml:"labels"`
	WorkingDir  string          `yaml:"working_dir"`
	User        string          `yaml:"user"`
	Hostname    string          `yaml:"hostname"`
	HealthCheck *HealthCheck    `yaml:"healthcheck"`
	Deploy      *Deploy         `yaml:"deploy"`
	Replicas    *int            `yaml:"replicas"`
	TTY         bool            `yaml:"tty"`
	StdinOpen   bool            `yaml:"stdin_open"`
	Networks    StringList      `yaml:"networks"`

	// Functional but emit warnings/errors at convert time.
	Build   any             `yaml:"build"` // unsupported: warned at convert time, image must be set
	Secrets []ServiceSecret `yaml:"secrets"`
	Configs []ServiceConfig `yaml:"configs"`

	// Recognized so strict mode doesn't trip; otherwise unused. Each is a
	// real compose field that could be mapped to k8s but isn't yet —
	// removing this list would force users to pre-strip them.
	Expose          []string   `yaml:"expose"`
	ExtraHosts      StringList `yaml:"extra_hosts"`
	CapAdd          []string   `yaml:"cap_add"`
	CapDrop         []string   `yaml:"cap_drop"`
	Privileged      bool       `yaml:"privileged"`
	ReadOnly        bool       `yaml:"read_only"`
	DNS             StringList `yaml:"dns"`
	DNSSearch       StringList `yaml:"dns_search"`
	Init            bool       `yaml:"init"`
	NetworkMode     string     `yaml:"network_mode"`
	ContainerName   string     `yaml:"container_name"`
	StopSignal      string     `yaml:"stop_signal"`
	StopGracePeriod string     `yaml:"stop_grace_period"`
	ShmSize         string     `yaml:"shm_size"`
	Tmpfs           StringList `yaml:"tmpfs"`
	DomainName      string     `yaml:"domainname"`
	MacAddress      string     `yaml:"mac_address"`
	Platform        string     `yaml:"platform"`
	Runtime         string     `yaml:"runtime"`
	Pid             string     `yaml:"pid"`
	Logging         any        `yaml:"logging"`
	Sysctls         any        `yaml:"sysctls"`
	Ulimits         any        `yaml:"ulimits"`
	Links           []string   `yaml:"links"`
	ExternalLinks   []string   `yaml:"external_links"`
	EnvFile         StringList `yaml:"env_file"`
	Profiles        []string   `yaml:"profiles"`
}

type Volume struct {
	Driver     string            `yaml:"driver"`
	DriverOpts map[string]string `yaml:"driver_opts"`
	External   bool              `yaml:"external"`
	Name       string            `yaml:"name"`
}

// Secret is a top-level compose secret definition. `file:` populates the
// value from a local file at parse time; `external: true` means the secret
// is managed outside compose and we should reference it without emitting
// a Secret resource.
type Secret struct {
	File     string `yaml:"file"`
	External bool   `yaml:"external"`
	Name     string `yaml:"name"` // override for the in-cluster Secret name
}

// Config is the same shape as Secret but maps to a Kubernetes ConfigMap.
type Config struct {
	File     string `yaml:"file"`
	External bool   `yaml:"external"`
	Name     string `yaml:"name"`
}

// ServiceSecret references a top-level secret from a service. Short form is
// just a name (string); long form is a {source, target, mode, uid, gid}
// mapping. We only honor source and target — the rest informs file
// permissions, which Kubernetes Secret volumes encode separately.
type ServiceSecret struct {
	Source string `yaml:"source"`
	Target string `yaml:"target"`
}

func (s *ServiceSecret) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		s.Source = node.Value
		return nil
	case yaml.MappingNode:
		var raw struct {
			Source string `yaml:"source"`
			Target string `yaml:"target"`
			// Tolerated but ignored — common in real compose files.
			Mode string `yaml:"mode"`
			UID  string `yaml:"uid"`
			GID  string `yaml:"gid"`
		}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		s.Source = raw.Source
		s.Target = raw.Target
		return nil
	}
	return fmt.Errorf("unsupported service secret node kind: %v", node.Kind)
}

// ServiceConfig mirrors ServiceSecret for compose configs.
type ServiceConfig struct {
	Source string `yaml:"source"`
	Target string `yaml:"target"`
}

func (c *ServiceConfig) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		c.Source = node.Value
		return nil
	case yaml.MappingNode:
		var raw struct {
			Source string `yaml:"source"`
			Target string `yaml:"target"`
			Mode   string `yaml:"mode"`
			UID    string `yaml:"uid"`
			GID    string `yaml:"gid"`
		}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		c.Source = raw.Source
		c.Target = raw.Target
		return nil
	}
	return fmt.Errorf("unsupported service config node kind: %v", node.Kind)
}

type HealthCheck struct {
	Test        StringList `yaml:"test"`
	Interval    string     `yaml:"interval"`
	Timeout     string     `yaml:"timeout"`
	Retries     int        `yaml:"retries"`
	StartPeriod string     `yaml:"start_period"`
	Disable     bool       `yaml:"disable"`
}

type Deploy struct {
	Replicas  *int             `yaml:"replicas"`
	Resources *DeployResources `yaml:"resources"`
}

type DeployResources struct {
	Limits       *ResourceSpec `yaml:"limits"`
	Reservations *ResourceSpec `yaml:"reservations"`
}

type ResourceSpec struct {
	CPUs   string `yaml:"cpus"`
	Memory string `yaml:"memory"`
}

// Port is a normalized form of a compose port mapping.
// Short syntax accepted: "80", "8080:80", "127.0.0.1:8080:80", "8080:80/udp".
type Port struct {
	Host      string // optional host port (string to allow ranges? we don't support ranges)
	HostIP    string
	Container int
	Protocol  string // tcp|udp
}

func (p *Port) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return parsePortString(node.Value, p)
	case yaml.MappingNode:
		var raw struct {
			Target    int    `yaml:"target"`
			Published any    `yaml:"published"`
			Protocol  string `yaml:"protocol"`
			HostIP    string `yaml:"host_ip"`
		}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		p.Container = raw.Target
		if raw.Published != nil {
			p.Host = fmt.Sprint(raw.Published)
		}
		p.Protocol = raw.Protocol
		p.HostIP = raw.HostIP
		if p.Protocol == "" {
			p.Protocol = "tcp"
		}
		return nil
	}
	return fmt.Errorf("unsupported port node kind: %v", node.Kind)
}

func parsePortString(s string, p *Port) error {
	proto := "tcp"
	if i := strings.Index(s, "/"); i >= 0 {
		proto = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ":")
	var host, container string
	switch len(parts) {
	case 1:
		container = parts[0]
	case 2:
		host, container = parts[0], parts[1]
	case 3:
		p.HostIP = parts[0]
		host, container = parts[1], parts[2]
	default:
		return fmt.Errorf("invalid port mapping %q", s)
	}
	cn, err := strconv.Atoi(container)
	if err != nil {
		return fmt.Errorf("invalid container port %q: %w", container, err)
	}
	p.Container = cn
	p.Host = host
	p.Protocol = proto
	return nil
}

// ServiceVolume captures one entry of a service's `volumes:` list.
// Short form: "src:dst[:mode]" or just "dst" (anonymous).
// Source may be a host path (starts with . or /) or a named volume reference.
type ServiceVolume struct {
	Type     string // "bind", "volume", or empty (auto)
	Source   string
	Target   string
	ReadOnly bool
}

func (v *ServiceVolume) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return parseShortVolume(node.Value, v)
	case yaml.MappingNode:
		var raw struct {
			Type     string `yaml:"type"`
			Source   string `yaml:"source"`
			Target   string `yaml:"target"`
			ReadOnly bool   `yaml:"read_only"`
		}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		v.Type = raw.Type
		v.Source = raw.Source
		v.Target = raw.Target
		v.ReadOnly = raw.ReadOnly
		return nil
	}
	return fmt.Errorf("unsupported volume node kind: %v", node.Kind)
}

func parseShortVolume(s string, v *ServiceVolume) error {
	parts := strings.SplitN(s, ":", 3)
	switch len(parts) {
	case 1:
		// Single-string form: only the in-container target is given. This
		// is an anonymous volume; leave Type empty so it becomes emptyDir.
		v.Target = parts[0]
	case 2:
		v.Source = parts[0]
		v.Target = parts[1]
	case 3:
		v.Source = parts[0]
		v.Target = parts[1]
		if strings.Contains(parts[2], "ro") {
			v.ReadOnly = true
		}
	default:
		return fmt.Errorf("invalid volume mapping %q", s)
	}
	if v.Type == "" {
		if strings.HasPrefix(v.Source, ".") || strings.HasPrefix(v.Source, "/") || strings.HasPrefix(v.Source, "~") {
			v.Type = "bind"
		} else if v.Source != "" {
			v.Type = "volume"
		}
	}
	return nil
}

// StringList accepts either a single string or a list of strings.
type StringList []string

func (s *StringList) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		*s = []string{node.Value}
		return nil
	case yaml.SequenceNode:
		out := make([]string, 0, len(node.Content))
		for _, c := range node.Content {
			out = append(out, c.Value)
		}
		*s = out
		return nil
	case yaml.MappingNode:
		// e.g. depends_on as map of {svc: {condition: ...}} — keep keys.
		out := make([]string, 0, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			out = append(out, node.Content[i].Value)
		}
		*s = out
		return nil
	}
	return fmt.Errorf("unsupported string-list node kind: %v", node.Kind)
}

// EnvMap accepts either a list of "KEY=VAL" strings or a map.
type EnvMap map[string]string

func (e *EnvMap) UnmarshalYAML(node *yaml.Node) error {
	out := EnvMap{}
	switch node.Kind {
	case yaml.SequenceNode:
		for _, c := range node.Content {
			kv := c.Value
			i := strings.Index(kv, "=")
			if i < 0 {
				out[kv] = "" // env var passthrough
				continue
			}
			out[kv[:i]] = kv[i+1:]
		}
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			k := node.Content[i].Value
			v := node.Content[i+1].Value
			out[k] = v
		}
	default:
		return fmt.Errorf("unsupported environment node kind: %v", node.Kind)
	}
	*e = out
	return nil
}

// Labels accepts a list of "k=v" strings or a map.
type Labels map[string]string

func (l *Labels) UnmarshalYAML(node *yaml.Node) error {
	out := Labels{}
	switch node.Kind {
	case yaml.SequenceNode:
		for _, c := range node.Content {
			kv := c.Value
			i := strings.Index(kv, "=")
			if i < 0 {
				out[kv] = ""
				continue
			}
			out[kv[:i]] = kv[i+1:]
		}
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			out[node.Content[i].Value] = node.Content[i+1].Value
		}
	default:
		return fmt.Errorf("unsupported labels node kind: %v", node.Kind)
	}
	*l = out
	return nil
}
