# k8s-modules

Installs the `Module` CRD, `module-controller`, the CEL admission policies that
inject and guard modules on pods, and the stateless `module-nri` DaemonSet into
the Helm release namespace.

To publish modules once the chart is installed, see
[docs/writing-modules.md](../../../docs/writing-modules.md).

## Node requirements

- Kubernetes 1.36+ (`MutatingAdmissionPolicy` v1, OCI `ImageVolume`).
- containerd 2.x with NRI enabled and its default validator switched on,
  so pods that load modules fail closed when `module-nri` is not running:

  ```toml
  [plugins."io.containerd.nri.v1.nri".default_validator]
    enable = true
  ```

  Without the validator, a module pod on a node without the plugin starts
  without `LD_LIBRARY_PATH` prepends, `ISAMBARD_MODULES`, or `maskPaths`. Leave
  the validator's `tolerate_missing_plugins_annotation` unset: any annotation it
  names would let a pod opt out.

## NRI plugin coexistence & limits

- Pods that load modules carry `required-plugins.noderesource.dev/pod` containing
  `"modules"` in a JSON array. If a pod already sets
  `required-plugins.noderesource.dev/pod` (for example `'["cxi"]'`), admission
  appends `"modules"` (`'["cxi","modules"]'`).
- Module pods may not set any other `*.noderesource.dev` annotation (such as
  `required-plugins.noderesource.dev/container.<name>`, the bare key, or
  `tolerate-missing-plugins.noderesource.dev*`), because container-scoped keys
  override `/pod`.
- `module-nri` runs without Kubernetes API access (`automountServiceAccountToken:
  false`) and mounts only `/var/run/nri`.

## Upgrading from 0.1.x

Helm does not update or delete CRDs in `crds/` on `helm upgrade`. Before
upgrading an existing `0.1.x` release to `0.2.0`:

```bash
kubectl apply --server-side -f deploy/helm/k8s-modules/crds/modules.isambard.ac.uk_modules.yaml
kubectl delete crd modulenodereports.modules.isambard.ac.uk --ignore-not-found
```

(`0.2.0` removes `source.host`, `source.pvc`, `ModuleNodeReport`, and the
`modulesNamespace` value in favour of OCI `ImageVolume`s only and deploying all
components into `.Release.Namespace`.)
