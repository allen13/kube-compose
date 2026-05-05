// Package convert turns a parsed docker-compose File into a slice of
// Kubernetes manifests. Each compose service yields a Deployment plus an
// optional Service (when ports are exposed) and PVCs for every named volume
// it mounts.
package convert

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/allen13/kube-compose/internal/compose"
	"github.com/allen13/kube-compose/internal/kube"
)

// Options tweaks output that has multiple reasonable choices.
type Options struct {
	// Namespace, if non-empty, is set on every emitted resource.
	Namespace string
	// DefaultStorageSize is the size assigned to PVCs synthesized from named
	// compose volumes. Defaults to "1Gi" if empty.
	DefaultStorageSize string
	// ServiceType controls .spec.type on emitted Services. One of
	// "ClusterIP", "NodePort", "LoadBalancer". Empty defaults to ClusterIP.
	// Note: NodePort allocations are left to the apiserver — compose host
	// ports below 30000 cannot be used as nodePort directly.
	ServiceType string
	// Ingress, if true, emits an Ingress per service that has at least one
	// port. The hostname is "<service>.<IngressHostSuffix>" (or just
	// "<service>" when suffix is empty), routing to the first port (or 80
	// when present).
	Ingress bool
	// IngressHostSuffix is the DNS suffix appended to each Ingress host.
	// E.g. with suffix "example.local" a service named "web" gets host
	// "web.example.local".
	IngressHostSuffix string
	// IngressClassName, if non-empty, sets .spec.ingressClassName.
	IngressClassName string
}

// Result is the output of a conversion: the manifests plus advisory
// warnings about lossy translations the caller may want to surface.
type Result struct {
	Objects  []kube.Object
	Warnings []string
}

// Convert produces Kubernetes objects from a compose file.
//
// Conversion rules:
//   - one Deployment per service
//   - one ClusterIP Service per service that declares ports
//   - one PVC per top-level named volume that any service mounts
//   - bind-mount volumes become hostPath (k8s discourages this — flagged)
//   - anonymous volumes (only target given) become emptyDir
//   - healthcheck → readinessProbe + livenessProbe (exec)
//   - depends_on becomes an annotation; k8s has no native equivalent
func Convert(f *compose.File, opts Options) (*Result, error) {
	if opts.DefaultStorageSize == "" {
		opts.DefaultStorageSize = "1Gi"
	}
	switch opts.ServiceType {
	case "", "ClusterIP", "NodePort", "LoadBalancer":
	default:
		return nil, fmt.Errorf("invalid service type %q (want ClusterIP, NodePort, or LoadBalancer)", opts.ServiceType)
	}
	if opts.ServiceType == "" {
		opts.ServiceType = "ClusterIP"
	}

	res := &Result{}

	// Resolve top-level secrets and configs first so service conversion can
	// reference the in-cluster names (which may differ from the compose key
	// when `name:` is set or when `external: true`).
	secretObjs, secretRefs, sWarns, err := convertSecrets(f.Secrets, f.BaseDir(), opts)
	if err != nil {
		return nil, err
	}
	res.Warnings = append(res.Warnings, sWarns...)

	configObjs, configRefs, cWarns, err := convertConfigs(f.Configs, f.BaseDir(), opts)
	if err != nil {
		return nil, err
	}
	res.Warnings = append(res.Warnings, cWarns...)

	// volumeMounters tracks how many services mount each named volume so we
	// can warn when ReadWriteOnce won't actually allow shared access.
	volumeMounters := map[string][]string{}
	names := sortedKeys(f.Services)

	for _, name := range names {
		svc := f.Services[name]
		dep, kSvc, ing, vols, warns, err := convertService(name, svc, opts, secretRefs, configRefs)
		if err != nil {
			return nil, fmt.Errorf("service %q: %w", name, err)
		}
		res.Objects = append(res.Objects, dep)
		if kSvc != nil {
			res.Objects = append(res.Objects, kSvc)
		}
		if ing != nil {
			res.Objects = append(res.Objects, ing)
		}
		res.Warnings = append(res.Warnings, warns...)
		for _, v := range vols {
			volumeMounters[v] = append(volumeMounters[v], name)
		}
	}
	for vol, mounters := range volumeMounters {
		if len(mounters) > 1 {
			sort.Strings(mounters)
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"named volume %q is mounted by multiple services (%s); generated PVC uses ReadWriteOnce — switch to a ReadWriteMany storage class for true sharing",
				vol, strings.Join(mounters, ", ")))
		}
	}

	// Top-level resources (PVCs, ConfigMaps, Secrets) come after services
	// so the manifest reads top-down: workloads first, dependencies after.
	pvcNames := make([]string, 0, len(volumeMounters))
	for v := range volumeMounters {
		pvcNames = append(pvcNames, v)
	}
	sort.Strings(pvcNames)
	for _, v := range pvcNames {
		res.Objects = append(res.Objects, makePVC(v, opts))
	}
	res.Objects = append(res.Objects, configObjs...)
	res.Objects = append(res.Objects, secretObjs...)

	return res, nil
}

// convertSecrets reads each top-level secret's `file:` (relative to baseDir)
// and emits a kube.Secret. External secrets aren't emitted — we only return
// the in-cluster name reference so service mounts can point at them.
//
// Returns:
//   - the kube.Secret objects to emit (Object slice for direct append)
//   - a name map: compose-key → in-cluster Secret name
//   - any warnings
func convertSecrets(secrets map[string]compose.Secret, baseDir string, opts Options) ([]kube.Object, map[string]string, []string, error) {
	if len(secrets) == 0 {
		return nil, nil, nil, nil
	}
	refs := make(map[string]string, len(secrets))
	var objs []kube.Object
	var warnings []string

	for _, key := range sortedKeys(secrets) {
		s := secrets[key]
		k8sName := dnsName(key)
		if s.Name != "" {
			k8sName = dnsName(s.Name)
		}
		refs[key] = k8sName

		if s.External {
			warnings = append(warnings, fmt.Sprintf(
				"secret %q is external — referencing %q without emitting a Secret resource",
				key, k8sName))
			continue
		}
		if s.File == "" {
			return nil, nil, nil, fmt.Errorf(
				"secret %q: must set either file: or external: true", key)
		}

		path := s.File
		if !filepath.IsAbs(path) && baseDir != "" {
			path = filepath.Join(baseDir, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("secret %q: read %s: %w", key, path, err)
		}

		objs = append(objs, &kube.Secret{
			TypeMeta:   kube.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			Metadata:   kube.ObjectMeta{Name: k8sName, Namespace: opts.Namespace},
			Type:       "Opaque",
			StringData: map[string]string{key: string(data)},
		})
	}
	return objs, refs, warnings, nil
}

// convertConfigs mirrors convertSecrets for compose configs → ConfigMap.
func convertConfigs(configs map[string]compose.Config, baseDir string, opts Options) ([]kube.Object, map[string]string, []string, error) {
	if len(configs) == 0 {
		return nil, nil, nil, nil
	}
	refs := make(map[string]string, len(configs))
	var objs []kube.Object
	var warnings []string

	for _, key := range sortedKeys(configs) {
		c := configs[key]
		k8sName := dnsName(key)
		if c.Name != "" {
			k8sName = dnsName(c.Name)
		}
		refs[key] = k8sName

		if c.External {
			warnings = append(warnings, fmt.Sprintf(
				"config %q is external — referencing %q without emitting a ConfigMap resource",
				key, k8sName))
			continue
		}
		if c.File == "" {
			return nil, nil, nil, fmt.Errorf(
				"config %q: must set either file: or external: true", key)
		}

		path := c.File
		if !filepath.IsAbs(path) && baseDir != "" {
			path = filepath.Join(baseDir, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("config %q: read %s: %w", key, path, err)
		}

		objs = append(objs, &kube.ConfigMap{
			TypeMeta: kube.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			Metadata: kube.ObjectMeta{Name: k8sName, Namespace: opts.Namespace},
			Data:     map[string]string{key: string(data)},
		})
	}
	return objs, refs, warnings, nil
}

func convertService(composeName string, s compose.Service, opts Options, secretRefs, configRefs map[string]string) (*kube.Deployment, *kube.Service, *kube.Ingress, []string, []string, error) {
	// Use the DNS-safe form for everything that lands in k8s metadata,
	// labels, selectors, and refs. The compose name is kept only for
	// diagnostic messages.
	name := dnsName(composeName)
	var warnings []string

	if s.Build != nil {
		if s.Image == "" {
			return nil, nil, nil, nil, nil, fmt.Errorf(
				"build: is set but image: is empty — kube-compose does not run builds; specify a pre-built image")
		}
		warnings = append(warnings, fmt.Sprintf(
			"service %q: build: is ignored — ensure %s is built and pushed out-of-band",
			composeName, s.Image))
	}

	labels := map[string]string{"app": name}
	for k, v := range s.Labels {
		labels[k] = v
	}

	replicas := int32(1)
	if s.Replicas != nil {
		replicas = int32(*s.Replicas)
	} else if s.Deploy != nil && s.Deploy.Replicas != nil {
		replicas = int32(*s.Deploy.Replicas)
	}

	container := kube.Container{
		Name:       name,
		Image:      s.Image,
		WorkingDir: s.WorkingDir,
		TTY:        s.TTY,
		Stdin:      s.StdinOpen,
	}

	// Docker semantics: ENTRYPOINT is the command, CMD is the default args.
	// If only `command` is set on a compose service, that's the override of
	// CMD (args). If `entrypoint` is set too, `command` becomes args.
	if len(s.Entrypoint) > 0 {
		container.Command = []string(s.Entrypoint)
		container.Args = []string(s.Command)
	} else if len(s.Command) > 0 {
		container.Args = []string(s.Command)
	}

	// Environment — sort for stable output.
	if len(s.Environment) > 0 {
		keys := make([]string, 0, len(s.Environment))
		for k := range s.Environment {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			container.Env = append(container.Env, kube.EnvVar{Name: k, Value: s.Environment[k]})
		}
	}

	// Container ports.
	for _, p := range s.Ports {
		container.Ports = append(container.Ports, kube.ContainerPort{
			ContainerPort: p.Container,
			Protocol:      strings.ToUpper(defaultStr(p.Protocol, "tcp")),
		})
	}

	// Resources from deploy.resources.
	if s.Deploy != nil && s.Deploy.Resources != nil {
		r := &kube.Resources{}
		if s.Deploy.Resources.Limits != nil {
			r.Limits = resourceMap(s.Deploy.Resources.Limits)
		}
		if s.Deploy.Resources.Reservations != nil {
			r.Requests = resourceMap(s.Deploy.Resources.Reservations)
		}
		if len(r.Limits) > 0 || len(r.Requests) > 0 {
			container.Resources = r
		}
	}

	// Healthcheck → both probes. Compose only models one check; using it for
	// liveness alone risks restart loops on slow starts, so we copy it to
	// readiness too with a small initial delay.
	if s.HealthCheck != nil && !s.HealthCheck.Disable && len(s.HealthCheck.Test) > 0 {
		probe := healthcheckToProbe(s.HealthCheck)
		container.LivenessProbe = probe
		container.ReadinessProbe = probe
	}

	var podVolumes []kube.PodVolume
	var namedVols []string

	// Service secrets become a secret-typed volume + mount at /run/secrets/<target>.
	for _, ref := range s.Secrets {
		k8sName, ok := secretRefs[ref.Source]
		if !ok {
			return nil, nil, nil, nil, nil, fmt.Errorf(
				"service %q references secret %q but it is not declared at top level",
				composeName, ref.Source)
		}
		volName := dnsName("secret-" + ref.Source)
		target := ref.Target
		if target == "" {
			target = ref.Source
		}
		container.VolumeMounts = append(container.VolumeMounts, kube.VolumeMount{
			Name:      volName,
			MountPath: "/run/secrets/" + target,
			ReadOnly:  true,
		})
		podVolumes = append(podVolumes, kube.PodVolume{
			Name:   volName,
			Secret: &kube.SecretVolumeSource{SecretName: k8sName},
		})
	}

	// Service configs become a configMap-typed volume + mount at /<target>.
	// Compose default is /<source>; we follow that.
	for _, ref := range s.Configs {
		k8sName, ok := configRefs[ref.Source]
		if !ok {
			return nil, nil, nil, nil, nil, fmt.Errorf(
				"service %q references config %q but it is not declared at top level",
				composeName, ref.Source)
		}
		volName := dnsName("config-" + ref.Source)
		target := ref.Target
		if target == "" {
			target = "/" + ref.Source
		}
		container.VolumeMounts = append(container.VolumeMounts, kube.VolumeMount{
			Name:      volName,
			MountPath: target,
			ReadOnly:  true,
		})
		podVolumes = append(podVolumes, kube.PodVolume{
			Name:      volName,
			ConfigMap: &kube.ConfigMapVolumeSource{Name: k8sName},
		})
	}

	for i, v := range s.Volumes {
		mountName, podVol, isNamed := volumeFor(name, i, v)
		container.VolumeMounts = append(container.VolumeMounts, kube.VolumeMount{
			Name:      mountName,
			MountPath: v.Target,
			ReadOnly:  v.ReadOnly,
		})
		podVolumes = append(podVolumes, podVol)
		if isNamed {
			namedVols = append(namedVols, v.Source)
		}
		// Relative bind paths can't reach a Kubernetes node; flag them so
		// the operator notices instead of getting a confused kubelet later.
		if v.Type == "bind" && !strings.HasPrefix(v.Source, "/") {
			warnings = append(warnings, fmt.Sprintf(
				"service %q: bind mount %q has a non-absolute source; hostPath requires an absolute path on the node",
				name, v.Source))
		}
	}

	dep := &kube.Deployment{
		TypeMeta: kube.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		Metadata: kube.ObjectMeta{
			Name:        name,
			Namespace:   opts.Namespace,
			Labels:      labels,
			Annotations: serviceAnnotations(s),
		},
		Spec: kube.DeploymentSpec{
			Replicas: replicas,
			// Selector is intentionally narrow: only "app=<name>". Adding
			// user labels here would lock the deployment to a specific
			// label set forever — selectors are immutable post-creation.
			Selector: kube.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: kube.PodTemplateSpec{
				Metadata: kube.ObjectMeta{Labels: labels},
				Spec: kube.PodSpec{
					Containers:      []kube.Container{container},
					Volumes:         podVolumes,
					RestartPolicy:   "Always", // Deployments only accept Always.
					Hostname:        s.Hostname,
					SecurityContext: securityContextFromUser(s.User),
				},
			},
		},
	}

	var ksvc *kube.Service
	if len(s.Ports) > 0 {
		ksvc = makeService(name, opts.Namespace, labels, s.Ports, opts.ServiceType)
	}

	var ing *kube.Ingress
	if opts.Ingress && len(s.Ports) > 0 {
		ing = makeIngress(name, opts, s.Ports)
	}

	return dep, ksvc, ing, namedVols, warnings, nil
}

// makeIngress emits a single host-based Ingress for one service. The host is
// "<name>.<suffix>" or just "<name>" when suffix is empty. The backend port
// prefers a service port that targets container port 80, otherwise the
// first port declared.
func makeIngress(name string, opts Options, ports []compose.Port) *kube.Ingress {
	var ingressPort int
	for _, p := range ports {
		if p.Container == 80 {
			ingressPort = chooseIngressPort(p)
			break
		}
	}
	if ingressPort == 0 {
		ingressPort = chooseIngressPort(ports[0])
	}

	host := name
	if opts.IngressHostSuffix != "" {
		host = name + "." + opts.IngressHostSuffix
	}

	return &kube.Ingress{
		TypeMeta: kube.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
		Metadata: kube.ObjectMeta{Name: name, Namespace: opts.Namespace},
		Spec: kube.IngressSpec{
			IngressClassName: opts.IngressClassName,
			Rules: []kube.IngressRule{{
				Host: host,
				HTTP: &kube.IngressHTTP{
					Paths: []kube.IngressPath{{
						Path:     "/",
						PathType: "Prefix",
						Backend: kube.IngressBackend{
							Service: kube.IngressBackendService{
								Name: name,
								Port: kube.IngressServicePort{Number: ingressPort},
							},
						},
					}},
				},
			}},
		},
	}
}

// chooseIngressPort picks the Service port number for an Ingress backend:
// host port if set (matches what the Service exposes), otherwise container.
func chooseIngressPort(p compose.Port) int {
	if p.Host != "" {
		if h, err := strconv.Atoi(p.Host); err == nil {
			return h
		}
	}
	return p.Container
}

func makeService(name, ns string, labels map[string]string, ports []compose.Port, svcType string) *kube.Service {
	svc := &kube.Service{
		TypeMeta: kube.TypeMeta{APIVersion: "v1", Kind: "Service"},
		Metadata: kube.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Spec: kube.ServiceSpec{
			Type:     svcType,
			Selector: map[string]string{"app": name},
		},
	}
	for i, p := range ports {
		port := p.Container
		if p.Host != "" {
			if h, err := strconv.Atoi(p.Host); err == nil {
				port = h
			}
		}
		svc.Spec.Ports = append(svc.Spec.Ports, kube.ServicePort{
			Name:       fmt.Sprintf("port-%d", i),
			Port:       port,
			TargetPort: p.Container,
			Protocol:   strings.ToUpper(defaultStr(p.Protocol, "tcp")),
		})
	}
	return svc
}

func makePVC(volName string, opts Options) *kube.PersistentVolumeClaim {
	return &kube.PersistentVolumeClaim{
		TypeMeta: kube.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		Metadata: kube.ObjectMeta{Name: dnsName(volName), Namespace: opts.Namespace},
		Spec: kube.PVCSpec{
			AccessModes: []string{"ReadWriteOnce"},
			Resources: kube.PVCResourceRequest{
				Requests: map[string]string{"storage": opts.DefaultStorageSize},
			},
		},
	}
}

// volumeFor builds the pod-level volume entry for one mount. Returns the
// generated mount name, the volume source, and whether it referenced a named
// volume (so the caller can synthesize a PVC).
//
// All names are DNS-1123 normalized: pod volume names and PVC names share
// the apiserver's identifier rules.
func volumeFor(svcName string, idx int, v compose.ServiceVolume) (string, kube.PodVolume, bool) {
	switch v.Type {
	case "bind":
		mountName := dnsName(fmt.Sprintf("%s-host-%d", svcName, idx))
		return mountName, kube.PodVolume{
			Name:     mountName,
			HostPath: &kube.HostPathVolumeSource{Path: v.Source},
		}, false
	case "volume":
		// Named volume → PVC reference. The PVC itself is emitted at the top
		// level by Convert under the same sanitized name.
		pvcName := dnsName(v.Source)
		return pvcName, kube.PodVolume{
			Name:                  pvcName,
			PersistentVolumeClaim: &kube.PVCVolumeSource{ClaimName: pvcName},
		}, true
	default:
		mountName := dnsName(fmt.Sprintf("%s-anon-%d", svcName, idx))
		return mountName, kube.PodVolume{
			Name:     mountName,
			EmptyDir: &kube.EmptyDirVolumeSource{},
		}, false
	}
}

func healthcheckToProbe(h *compose.HealthCheck) *kube.Probe {
	cmd := []string(h.Test)
	// Compose conventions: first element may be CMD or CMD-SHELL.
	if len(cmd) > 0 {
		switch cmd[0] {
		case "CMD":
			cmd = cmd[1:]
		case "CMD-SHELL":
			cmd = []string{"sh", "-c", strings.Join(cmd[1:], " ")}
		case "NONE":
			return nil
		}
	}
	probe := &kube.Probe{Exec: &kube.ExecAction{Command: cmd}}
	if d, ok := parseDurationSeconds(h.Interval); ok {
		probe.PeriodSeconds = d
	}
	if d, ok := parseDurationSeconds(h.Timeout); ok {
		probe.TimeoutSeconds = d
	}
	if d, ok := parseDurationSeconds(h.StartPeriod); ok {
		probe.InitialDelaySeconds = d
	}
	if h.Retries > 0 {
		probe.FailureThreshold = int32(h.Retries)
	}
	return probe
}

// parseDurationSeconds accepts compose durations like "30s", "1m30s", "500ms".
// We round to whole seconds and ignore values <1s. Returns ok=false on a
// parse error, leaving the field unset rather than failing the whole convert.
func parseDurationSeconds(s string) (int32, bool) {
	if s == "" {
		return 0, false
	}
	// Tiny hand-rolled parser: sum up <num><unit> pairs.
	var total float64
	var num strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || c == '.' {
			num.WriteByte(c)
			continue
		}
		// unit
		val, err := strconv.ParseFloat(num.String(), 64)
		if err != nil {
			return 0, false
		}
		num.Reset()
		// Detect 2-char units (ms, us, ns) before single-char.
		unit := string(c)
		if i+1 < len(s) && (s[i+1] == 's') && (c == 'm' || c == 'u' || c == 'n') {
			unit = s[i : i+2]
			i++
		}
		switch unit {
		case "ns":
			total += val / 1e9
		case "us":
			total += val / 1e6
		case "ms":
			total += val / 1e3
		case "s":
			total += val
		case "m":
			total += val * 60
		case "h":
			total += val * 3600
		default:
			return 0, false
		}
	}
	if num.Len() > 0 {
		// trailing digits with no unit → treat as seconds
		val, err := strconv.ParseFloat(num.String(), 64)
		if err != nil {
			return 0, false
		}
		total += val
	}
	if total < 1 {
		return 0, false
	}
	return int32(total), true
}

// resourceMap converts a compose ResourceSpec to a k8s resource map. CPU is
// converted to millicores; memory units are mapped from compose suffixes
// (b/k/m/g/t, with optional 'b') to Kubernetes IEC suffixes.
func resourceMap(r *compose.ResourceSpec) map[string]string {
	out := map[string]string{}
	if r.CPUs != "" {
		if v, err := strconv.ParseFloat(r.CPUs, 64); err == nil {
			out["cpu"] = fmt.Sprintf("%dm", int(v*1000))
		} else {
			out["cpu"] = r.CPUs
		}
	}
	if r.Memory != "" {
		out["memory"] = convertMemory(r.Memory)
	}
	return out
}

// convertMemory maps "256m"/"256mb"/"256M" → "256Mi". Compose accepts these
// loose forms; k8s wants strict IEC suffixes.
func convertMemory(s string) string {
	clean := strings.TrimSpace(strings.ToLower(s))
	clean = strings.TrimSuffix(clean, "b")
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c >= '0' && c <= '9' || c == '.' {
			continue
		}
		num := clean[:i]
		unit := clean[i:]
		switch unit {
		case "k":
			return num + "Ki"
		case "m":
			return num + "Mi"
		case "g":
			return num + "Gi"
		case "t":
			return num + "Ti"
		}
		break
	}
	return s
}

// securityContextFromUser parses compose's `user:` field. Accepts "uid",
// "uid:gid", or named users — we only handle numeric forms because k8s
// runAsUser/runAsGroup are integers. Names are dropped with no error since
// compose lets you say `user: nobody`, which has no portable mapping.
func securityContextFromUser(user string) *kube.SecurityContext {
	if user == "" {
		return nil
	}
	parts := strings.SplitN(user, ":", 2)
	uid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil
	}
	sc := &kube.SecurityContext{RunAsUser: &uid}
	if len(parts) == 2 {
		if gid, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			sc.RunAsGroup = &gid
		}
	}
	return sc
}

func serviceAnnotations(s compose.Service) map[string]string {
	a := map[string]string{}
	if len(s.DependsOn) > 0 {
		a["compose.kube/depends-on"] = strings.Join(s.DependsOn, ",")
	}
	if s.Restart != "" && s.Restart != "always" && s.Restart != "unless-stopped" {
		// k8s Deployments require Always; record the original intent so a
		// reader can see why it changed.
		a["compose.kube/restart"] = s.Restart
	}
	if len(a) == 0 {
		return nil
	}
	return a
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func defaultStr(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// dnsName normalizes a compose-style identifier to RFC-1123 form so it's
// accepted by the Kubernetes apiserver: lowercase, alphanumeric and hyphens
// only, must start and end with alphanumeric, max 63 characters.
//
// Compose conventionally uses snake_case for services and volumes, which
// fails admission silently in real clusters. Normalizing on the way out is
// less surprising than failing to apply.
func dnsName(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + 32) // to lowercase
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case c == '_', c == '.', c == ' ':
			b.WriteByte('-')
		default:
			b.WriteByte('-')
		}
	}
	out := b.String()
	out = strings.Trim(out, "-")
	if len(out) > 63 {
		out = strings.TrimRight(out[:63], "-")
	}
	return out
}
