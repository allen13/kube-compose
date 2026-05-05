# kube-compose

Convert a `docker-compose.yml` into a set of Kubernetes manifests
(`Deployment`, `Service`, `PersistentVolumeClaim`, `Secret`, `ConfigMap`,
`Ingress`) that you can pipe directly to `kubectl apply`.

```sh
kube-compose -f docker-compose.yml | kubectl apply -f -
```

It's a small, dependency-light Go binary (~700 LoC + just `gopkg.in/yaml.v3`),
designed for the case where you have an existing compose file and want to
move to Kubernetes without rewriting from scratch.

---

## Install

```sh
go install github.com/allen13/kube-compose@latest
```

Or build from source:

```sh
git clone https://github.com/allen13/kube-compose
cd kube-compose
go build -o kube-compose .
```

---

## Quick start

Given:

```yaml
# docker-compose.yml
services:
  web:
    image: nginx:1.27
    ports:
      - "8080:80"
    environment:
      LOG_LEVEL: info
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost/"]
      interval: 30s
      timeout: 5s
      retries: 3

  db:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: secret
    volumes:
      - dbdata:/var/lib/postgresql/data

volumes:
  dbdata:
```

Run:

```sh
kube-compose -f docker-compose.yml
```

You get a `Deployment` per service, a `Service` for each that exposes ports,
a `PersistentVolumeClaim` for `dbdata`, exec probes derived from
`healthcheck`, and stable, sorted output suitable for golden tests or PR diffs.

---

## What gets converted

| Compose                                     | Kubernetes                                                |
| ------------------------------------------- | --------------------------------------------------------- |
| `services.<name>`                           | `Deployment` (selector `app=<name>`)                      |
| `services.<name>.ports`                     | `Service` (ClusterIP by default)                          |
| `services.<name>.environment` (list or map) | `container.env`                                           |
| `services.<name>.command` / `entrypoint`    | `args` / `command` (Docker semantics)                     |
| `services.<name>.healthcheck`               | exec `livenessProbe` + `readinessProbe`                   |
| `services.<name>.deploy.replicas`           | `Deployment.spec.replicas`                                |
| `services.<name>.deploy.resources`          | `container.resources` (CPU floats → millicores)           |
| `services.<name>.user`                      | `securityContext.runAsUser` / `runAsGroup`                |
| `services.<name>.tty` / `stdin_open`        | `container.tty` / `container.stdin`                       |
| `services.<name>.depends_on`                | `compose.kube/depends-on` annotation                      |
| `services.<name>.restart` (non-Always)      | `compose.kube/restart` annotation                         |
| `services.<name>.labels`                    | `Deployment` + pod-template labels                        |
| Bind mount (absolute path)                  | `hostPath` volume                                         |
| Bind mount (relative path)                  | `hostPath` volume + warning (won't resolve on the node)   |
| Named volume                                | `PersistentVolumeClaim` + `persistentVolumeClaim` source  |
| Anonymous volume (target only)              | `emptyDir`                                                |
| `secrets.<name>` + `services.<n>.secrets`   | `Secret` (or external) + volumeMount at `/run/secrets/<n>`|
| `configs.<name>` + `services.<n>.configs`   | `ConfigMap` (or external) + volumeMount at `/<n>`         |

All emitted resource names are normalized to RFC 1123 (lowercase
alphanumeric + hyphens) so generated manifests apply cleanly — `my_app`
becomes `my-app` automatically.

---

## CLI

```
kube-compose [flags]

Flags:
  -f, --file PATH       Path to compose file (repeatable: later files override
                        earlier ones per docker compose merge rules)
  -o, --out PATH        Output file (default: stdout) or directory (with --split)
      --split           One file per resource into the --out directory
  -n, --namespace NAME  Set metadata.namespace on every resource
      --storage SIZE    Default size for synthesized PVCs (default: 1Gi)
      --service-type T  Service type: ClusterIP|NodePort|LoadBalancer
      --ingress         Emit a basic Ingress per service that exposes ports
      --ingress-host-suffix DOMAIN
                        DNS suffix appended to ingress hosts
      --ingress-class NAME
                        Sets .spec.ingressClassName
      --strict          Reject unknown fields (catches typos like enviroment:)
  -h, --help            Show this help
```

### Multi-file merge

Just like `docker compose`, you can layer override files:

```sh
kube-compose -f compose.yml -f compose.prod.yml | kubectl apply -f -
```

Merge rules follow the compose spec:

- Scalars (image, restart, …): later file wins when non-empty
- Lists (ports, volumes, depends_on, secrets, configs, …): appended
- Maps (environment, labels): merged, later file wins on conflicts
- `command` / `entrypoint`: replaced wholesale (they're argv vectors)
- `healthcheck` / `deploy` / `build`: replaced wholesale

### Strict parsing

```sh
kube-compose --strict -f docker-compose.yml
```

With `--strict`, unknown top-level or service fields cause a parse error.
Common compose fields that aren't translated (`extra_hosts`, `cap_add`,
`logging`, `network_mode`, `sysctls`, `ulimits`, …) are still accepted —
only genuine typos like `enviroment:` get rejected.

### Exposing services externally

Default is `ClusterIP` (cluster-internal). For external access:

```sh
# NodePort — apiserver picks a port in 30000-32767
kube-compose --service-type=NodePort -f docker-compose.yml

# LoadBalancer — for managed clusters with a cloud LB
kube-compose --service-type=LoadBalancer -f docker-compose.yml

# Or generate basic Ingress rules
kube-compose --ingress --ingress-host-suffix=example.com --ingress-class=nginx \
  -f docker-compose.yml
```

---

## Warnings worth noting

`kube-compose` emits a warning to stderr (manifests still get printed) when:

- A bind mount uses a relative path (`./data:/data`) — `hostPath` is resolved
  on the node, not the host where you ran the converter.
- A named volume is mounted by more than one service — generated PVCs use
  `ReadWriteOnce`, which only allows single-pod access. Use a storage class
  with `ReadWriteMany` if you actually need sharing.
- A service has a `build:` block — Docker would build the image; Kubernetes
  expects pre-built images. The build is ignored (the `image:` field is
  required when `build:` is present).
- A top-level secret or config is `external: true` — the resource isn't
  emitted; you're expected to manage it yourself.

---

## Project layout

```
.
├── main.go                      CLI entry
├── internal/
│   ├── compose/                 Schema, parser, multi-file merge
│   ├── kube/                    Manifest types (no k8s.io/api dep)
│   └── convert/                 compose → kube transformation
├── examples/docker-compose.yml  Demo
└── integration/                 18 golden-file fixtures
    ├── basic/
    │   ├── compose.yml
    │   └── expected.yml
    ├── secrets/
    ├── ingress/
    ├── multi-file-merge/
    └── …
```

---

## Testing

```sh
go test ./...                         # everything
go test ./integration                 # just integration fixtures
go test ./integration -update         # refresh golden files
```

Each integration fixture is a folder with at least:

- `compose.yml` — the input
- `expected.yml` — the golden Kubernetes output
- `actual.yml` — regenerated each run for inspection
- `opts.yml` — optional, sets namespace / service_type / ingress / etc.
- `compose.<name>.yml` — optional override files (multi-file merge)

The harness auto-discovers any folder containing a `compose.yml`. Adding a
test is a matter of creating a folder, dropping in `compose.yml`, and
running `go test ./integration -update` to capture the golden.

---

## What it doesn't do

By design, this is a small and predictable converter, not a full
compose-compatibility shim. It deliberately doesn't try to:

- **Build images.** `build:` is warned and ignored.
- **Emulate compose networks.** Kubernetes service-DNS is the default
  network model; per-network isolation needs `NetworkPolicy`, which is too
  policy-specific to generate automatically.
- **Translate every option.** `cap_add`, `tmpfs`, `ulimits`, `logging`,
  `network_mode`, etc. are recognized (so `--strict` doesn't reject real
  compose files) but don't appear in the output.
- **Run `kubectl apply` for you.** Pipe the output yourself when you're
  ready.

If you need any of these, [Kompose](https://github.com/kubernetes/kompose)
is the more comprehensive tool.

---

## License

MIT
