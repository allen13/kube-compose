package compose

// Merge combines multiple parsed compose files in order, returning a new File
// that follows Docker Compose's documented multi-file merge rules:
//
//   - Top-level maps (services, volumes, secrets, configs) are merged at the
//     key level. When a key appears in multiple files, the corresponding
//     values are themselves merged (for services) or replaced wholesale
//     (for volumes/secrets/configs, which have less compositional meaning).
//   - Per-service scalars (image, restart, hostname, etc.) follow last-wins
//     when the later value is non-zero.
//   - Per-service lists that are conventionally additive (ports, volumes,
//     depends_on, secrets, configs, dns, expose, cap_add, cap_drop, tmpfs,
//     env_file, extra_hosts, links) are appended.
//   - Per-service maps (environment, labels) are merged with later-wins on
//     conflicts.
//   - command and entrypoint are full replacements when the later value is
//     non-empty: they're ordered argv lists, not additive sets.
//   - healthcheck and deploy are last-wins as a whole when set on the later
//     file (per-field merging would force users to remember which fields
//     got reset and which didn't).
//
// The returned File's BaseDir is taken from the first file with a non-empty
// BaseDir, since that's where relative `file:` references resolve.
func Merge(files ...*File) *File {
	if len(files) == 0 {
		return &File{}
	}
	out := &File{
		Services: map[string]Service{},
		Volumes:  map[string]Volume{},
		Secrets:  map[string]Secret{},
		Configs:  map[string]Config{},
	}
	for _, f := range files {
		if f == nil {
			continue
		}
		if f.Version != "" {
			out.Version = f.Version
		}
		if out.baseDir == "" {
			out.baseDir = f.baseDir
		}
		for k, v := range f.Volumes {
			out.Volumes[k] = v
		}
		for k, v := range f.Secrets {
			out.Secrets[k] = v
		}
		for k, v := range f.Configs {
			out.Configs[k] = v
		}
		for k, svc := range f.Services {
			if existing, ok := out.Services[k]; ok {
				out.Services[k] = mergeService(existing, svc)
			} else {
				out.Services[k] = svc
			}
		}
	}
	return out
}

func mergeService(a, b Service) Service {
	// Scalars: later wins when non-zero.
	if b.Image != "" {
		a.Image = b.Image
	}
	if b.Restart != "" {
		a.Restart = b.Restart
	}
	if b.WorkingDir != "" {
		a.WorkingDir = b.WorkingDir
	}
	if b.User != "" {
		a.User = b.User
	}
	if b.Hostname != "" {
		a.Hostname = b.Hostname
	}
	if b.NetworkMode != "" {
		a.NetworkMode = b.NetworkMode
	}
	if b.ContainerName != "" {
		a.ContainerName = b.ContainerName
	}
	if b.StopSignal != "" {
		a.StopSignal = b.StopSignal
	}
	if b.StopGracePeriod != "" {
		a.StopGracePeriod = b.StopGracePeriod
	}
	if b.ShmSize != "" {
		a.ShmSize = b.ShmSize
	}
	if b.DomainName != "" {
		a.DomainName = b.DomainName
	}
	if b.MacAddress != "" {
		a.MacAddress = b.MacAddress
	}
	if b.Platform != "" {
		a.Platform = b.Platform
	}
	if b.Runtime != "" {
		a.Runtime = b.Runtime
	}
	if b.Pid != "" {
		a.Pid = b.Pid
	}
	if b.TTY {
		a.TTY = b.TTY
	}
	if b.StdinOpen {
		a.StdinOpen = b.StdinOpen
	}
	if b.Privileged {
		a.Privileged = b.Privileged
	}
	if b.ReadOnly {
		a.ReadOnly = b.ReadOnly
	}
	if b.Init {
		a.Init = b.Init
	}
	if b.Replicas != nil {
		a.Replicas = b.Replicas
	}

	// command and entrypoint are argv vectors — replace, don't append.
	if len(b.Command) > 0 {
		a.Command = b.Command
	}
	if len(b.Entrypoint) > 0 {
		a.Entrypoint = b.Entrypoint
	}

	// Lists: append.
	a.Ports = append(a.Ports, b.Ports...)
	a.Volumes = append(a.Volumes, b.Volumes...)
	a.DependsOn = append(a.DependsOn, b.DependsOn...)
	a.Secrets = append(a.Secrets, b.Secrets...)
	a.Configs = append(a.Configs, b.Configs...)
	a.Networks = append(a.Networks, b.Networks...)
	a.Expose = append(a.Expose, b.Expose...)
	a.ExtraHosts = append(a.ExtraHosts, b.ExtraHosts...)
	a.CapAdd = append(a.CapAdd, b.CapAdd...)
	a.CapDrop = append(a.CapDrop, b.CapDrop...)
	a.DNS = append(a.DNS, b.DNS...)
	a.DNSSearch = append(a.DNSSearch, b.DNSSearch...)
	a.Tmpfs = append(a.Tmpfs, b.Tmpfs...)
	a.Links = append(a.Links, b.Links...)
	a.ExternalLinks = append(a.ExternalLinks, b.ExternalLinks...)
	a.EnvFile = append(a.EnvFile, b.EnvFile...)
	a.Profiles = append(a.Profiles, b.Profiles...)

	// Maps: merge, later wins.
	if len(b.Environment) > 0 {
		if a.Environment == nil {
			a.Environment = EnvMap{}
		}
		for k, v := range b.Environment {
			a.Environment[k] = v
		}
	}
	if len(b.Labels) > 0 {
		if a.Labels == nil {
			a.Labels = Labels{}
		}
		for k, v := range b.Labels {
			a.Labels[k] = v
		}
	}

	// Composite fields — replace whole-block on override. Per-field merging
	// would force users to remember which fields got reset, which is more
	// surprising than wholesale replacement.
	if b.HealthCheck != nil {
		a.HealthCheck = b.HealthCheck
	}
	if b.Deploy != nil {
		a.Deploy = b.Deploy
	}
	if b.Build != nil {
		a.Build = b.Build
	}

	return a
}
