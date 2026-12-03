# k8s-modules

An Lmod-style shared-library module system for Kubernetes. Admins publish
versioned OCI image `Module` resources (`modules.isambard.ac.uk/v1alpha1`);
users load them into a pod with an annotation:

```yaml
metadata:
  annotations:
    modules.isambard.ac.uk/load: aws-ofi-nccl-1.18.0
```

Modules go to every container in `spec.containers` unless
`modules.isambard.ac.uk/load-containers` lists which ones (e.g. `trainer`).
Ephemeral containers attached with `kubectl debug` inherit the pod's loaded
modules too, unless `--target` names a container excluded by `load-containers`.

- **module-controller** resolves each `Module`'s dependency closure into its
  `status`.
- **Admission policies** (a `MutatingAdmissionPolicy` and
  `ValidatingAdmissionPolicy`s, no webhook) inject read-only OCI `ImageVolume`s,
  mounts and env vars, reject conflicting, forged or unpermitted loads, and
  prevent deleting a `Module` while resolved modules depend on it.
- **module-nri**, a stateless NRI plugin DaemonSet, applies what only the
  container runtime can:
  - `LD_LIBRARY_PATH` and `PATH` prepend (ahead of image/pod values) and
    `ISAMBARD_MODULES`;
  - `maskPaths` (deduplicated read-only empty `tmpfs` directory masks);
  - fail-closed container start when the plugin is absent.

**Writing modules:** [`docs/writing-modules.md`](docs/writing-modules.md)
covers building and publishing OCI image modules with worked examples.

## Install

```bash
helm install k8s-modules oci://ghcr.io/isambard-sc/charts/k8s-modules \
  --version <chart version> --namespace module-system --create-namespace
```

Nodes need Kubernetes 1.36+ (`MutatingAdmissionPolicy` v1, `ImageVolume`) and
containerd 2.x with NRI's default validator enabled; see
[the chart README](deploy/helm/k8s-modules/README.md) (including 0.1.x → 0.2.0
CRD upgrade instructions).

Images: `ghcr.io/isambard-sc/module-controller` and
`ghcr.io/isambard-sc/module-nri`. They are built by
[`build.yaml`](.github/workflows/build.yaml):
- `main` and `sha` tags on every push to `main`;
- `X.Y.Z` and `X.Y` tags for `vX.Y.Z` git tags;
- `pr-N` tags for same-repo PRs.

[`release-chart.yaml`](.github/workflows/release-chart.yaml) validates and
publishes the chart whenever the version in `Chart.yaml` changes. The chart's
default image tag is its `appVersion`, so tag `v<appVersion>` to publish those
images.

## Develop

```bash
make build test test-envtest   # CGO_ENABLED=0 is exported by the Makefile
make kind-up test-e2e          # kind v1.36 on docker or podman, local registry
make kind-down
```
