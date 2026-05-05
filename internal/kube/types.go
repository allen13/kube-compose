// Package kube defines a minimal subset of Kubernetes manifest types as plain
// Go structs. We emit YAML directly rather than depending on the full
// k8s.io/api module: the surface we generate is small and stable.
package kube

// Object is the minimal interface every manifest satisfies. It exists so the
// converter can return a heterogeneous slice that callers iterate over.
type Object interface {
	GetKind() string
	GetName() string
}

// ObjectMeta is shared by every emitted resource. Name is omitempty so it
// can be used unset for embedded pod-template metadata; top-level resources
// always populate it.
type ObjectMeta struct {
	Name        string            `yaml:"name,omitempty"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

// TypeMeta carries apiVersion/kind, written first in the YAML output via
// explicit field ordering (yaml.v3 honors struct order).
type TypeMeta struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
}

// Deployment

type Deployment struct {
	TypeMeta   `yaml:",inline"`
	Metadata   ObjectMeta     `yaml:"metadata"`
	Spec       DeploymentSpec `yaml:"spec"`
}

type DeploymentSpec struct {
	Replicas int32           `yaml:"replicas"`
	Selector LabelSelector   `yaml:"selector"`
	Template PodTemplateSpec `yaml:"template"`
	Strategy *Strategy       `yaml:"strategy,omitempty"`
}

type Strategy struct {
	Type string `yaml:"type,omitempty"`
}

type LabelSelector struct {
	MatchLabels map[string]string `yaml:"matchLabels,omitempty"`
}

type PodTemplateSpec struct {
	Metadata ObjectMeta `yaml:"metadata"`
	Spec     PodSpec    `yaml:"spec"`
}

type PodSpec struct {
	Containers      []Container      `yaml:"containers"`
	Volumes         []PodVolume      `yaml:"volumes,omitempty"`
	RestartPolicy   string           `yaml:"restartPolicy,omitempty"`
	Hostname        string           `yaml:"hostname,omitempty"`
	SecurityContext *SecurityContext `yaml:"securityContext,omitempty"`
}

// SecurityContext is a small subset; we only populate runAsUser/runAsGroup
// because that's all compose's `user:` field maps to.
type SecurityContext struct {
	RunAsUser  *int64 `yaml:"runAsUser,omitempty"`
	RunAsGroup *int64 `yaml:"runAsGroup,omitempty"`
}

type Container struct {
	Name            string         `yaml:"name"`
	Image           string         `yaml:"image"`
	Command         []string       `yaml:"command,omitempty"`
	Args            []string       `yaml:"args,omitempty"`
	WorkingDir      string         `yaml:"workingDir,omitempty"`
	Ports           []ContainerPort `yaml:"ports,omitempty"`
	Env             []EnvVar       `yaml:"env,omitempty"`
	VolumeMounts    []VolumeMount  `yaml:"volumeMounts,omitempty"`
	Resources       *Resources     `yaml:"resources,omitempty"`
	LivenessProbe   *Probe         `yaml:"livenessProbe,omitempty"`
	ReadinessProbe  *Probe         `yaml:"readinessProbe,omitempty"`
	TTY             bool           `yaml:"tty,omitempty"`
	Stdin           bool           `yaml:"stdin,omitempty"`
}

type ContainerPort struct {
	Name          string `yaml:"name,omitempty"`
	ContainerPort int    `yaml:"containerPort"`
	Protocol      string `yaml:"protocol,omitempty"`
}

type EnvVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type VolumeMount struct {
	Name      string `yaml:"name"`
	MountPath string `yaml:"mountPath"`
	ReadOnly  bool   `yaml:"readOnly,omitempty"`
}

type Resources struct {
	Limits   map[string]string `yaml:"limits,omitempty"`
	Requests map[string]string `yaml:"requests,omitempty"`
}

type Probe struct {
	Exec                *ExecAction `yaml:"exec,omitempty"`
	InitialDelaySeconds int32       `yaml:"initialDelaySeconds,omitempty"`
	PeriodSeconds       int32       `yaml:"periodSeconds,omitempty"`
	TimeoutSeconds      int32       `yaml:"timeoutSeconds,omitempty"`
	FailureThreshold    int32       `yaml:"failureThreshold,omitempty"`
}

type ExecAction struct {
	Command []string `yaml:"command,omitempty"`
}

// PodVolume is the spec under .spec.volumes (one entry per volume the pod
// references). Exactly one of the source fields should be set.
type PodVolume struct {
	Name                  string                 `yaml:"name"`
	HostPath              *HostPathVolumeSource  `yaml:"hostPath,omitempty"`
	PersistentVolumeClaim *PVCVolumeSource       `yaml:"persistentVolumeClaim,omitempty"`
	EmptyDir              *EmptyDirVolumeSource  `yaml:"emptyDir,omitempty"`
	Secret                *SecretVolumeSource    `yaml:"secret,omitempty"`
	ConfigMap             *ConfigMapVolumeSource `yaml:"configMap,omitempty"`
}

type HostPathVolumeSource struct {
	Path string `yaml:"path"`
	Type string `yaml:"type,omitempty"`
}

type PVCVolumeSource struct {
	ClaimName string `yaml:"claimName"`
	ReadOnly  bool   `yaml:"readOnly,omitempty"`
}

type EmptyDirVolumeSource struct{}

func (Deployment) GetKind() string  { return "Deployment" }
func (d Deployment) GetName() string { return d.Metadata.Name }

// Service

type Service struct {
	TypeMeta `yaml:",inline"`
	Metadata ObjectMeta  `yaml:"metadata"`
	Spec     ServiceSpec `yaml:"spec"`
}

type ServiceSpec struct {
	Type     string            `yaml:"type,omitempty"`
	Selector map[string]string `yaml:"selector,omitempty"`
	Ports    []ServicePort     `yaml:"ports,omitempty"`
}

type ServicePort struct {
	Name       string `yaml:"name,omitempty"`
	Port       int    `yaml:"port"`
	TargetPort int    `yaml:"targetPort,omitempty"`
	Protocol   string `yaml:"protocol,omitempty"`
}

func (Service) GetKind() string  { return "Service" }
func (s Service) GetName() string { return s.Metadata.Name }

// PersistentVolumeClaim

type PersistentVolumeClaim struct {
	TypeMeta `yaml:",inline"`
	Metadata ObjectMeta `yaml:"metadata"`
	Spec     PVCSpec    `yaml:"spec"`
}

type PVCSpec struct {
	AccessModes []string             `yaml:"accessModes"`
	Resources   PVCResourceRequest   `yaml:"resources"`
}

type PVCResourceRequest struct {
	Requests map[string]string `yaml:"requests"`
}

func (PersistentVolumeClaim) GetKind() string   { return "PersistentVolumeClaim" }
func (p PersistentVolumeClaim) GetName() string { return p.Metadata.Name }

// ConfigMap

type ConfigMap struct {
	TypeMeta `yaml:",inline"`
	Metadata ObjectMeta        `yaml:"metadata"`
	Data     map[string]string `yaml:"data,omitempty"`
}

func (ConfigMap) GetKind() string   { return "ConfigMap" }
func (c ConfigMap) GetName() string { return c.Metadata.Name }

// Secret

// Secret holds the small subset of v1.Secret we generate. We use stringData
// rather than data because (a) it's UTF-8 readable in golden tests, and (b)
// kubectl converts it to data on apply — operators don't see a difference.
type Secret struct {
	TypeMeta   `yaml:",inline"`
	Metadata   ObjectMeta        `yaml:"metadata"`
	Type       string            `yaml:"type,omitempty"`
	StringData map[string]string `yaml:"stringData,omitempty"`
}

func (Secret) GetKind() string   { return "Secret" }
func (s Secret) GetName() string { return s.Metadata.Name }

// Secret/ConfigMap volume sources for use in PodVolume.

type SecretVolumeSource struct {
	SecretName string `yaml:"secretName"`
}

type ConfigMapVolumeSource struct {
	Name string `yaml:"name"`
}

// Ingress (networking.k8s.io/v1)

type Ingress struct {
	TypeMeta `yaml:",inline"`
	Metadata ObjectMeta  `yaml:"metadata"`
	Spec     IngressSpec `yaml:"spec"`
}

type IngressSpec struct {
	IngressClassName string        `yaml:"ingressClassName,omitempty"`
	Rules            []IngressRule `yaml:"rules,omitempty"`
}

type IngressRule struct {
	Host string         `yaml:"host,omitempty"`
	HTTP *IngressHTTP   `yaml:"http,omitempty"`
}

type IngressHTTP struct {
	Paths []IngressPath `yaml:"paths"`
}

type IngressPath struct {
	Path     string         `yaml:"path"`
	PathType string         `yaml:"pathType"`
	Backend  IngressBackend `yaml:"backend"`
}

type IngressBackend struct {
	Service IngressBackendService `yaml:"service"`
}

type IngressBackendService struct {
	Name string             `yaml:"name"`
	Port IngressServicePort `yaml:"port"`
}

type IngressServicePort struct {
	Number int `yaml:"number"`
}

func (Ingress) GetKind() string   { return "Ingress" }
func (i Ingress) GetName() string { return i.Metadata.Name }
