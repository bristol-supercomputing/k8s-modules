# Writing modules

A **Module** is a named, versioned bundle of shared libraries and executables
(plus optional environment variables and directory masks) packaged as a
digest-pinned OCI image that pods can load. Modules are cluster-scoped
`modules.isambard.ac.uk/v1alpha1` resources that admins publish. Users load
them with a pod annotation, similar to running `module load` on Isambard.

> **Scope:** As of `0.2.0`, every `Module` uses an OCI `ImageVolume`
> (`spec.source.image`). Kernel- or host-matched libraries such as `libcxi`,
> Cray `libfabric`, or `libxpmem` belong in the node's DRA/CDI device driver so
> they are co-allocated and scheduled alongside `/dev/cxi*`.

## How a module reaches a container

1. The user annotates the pod:

   ```yaml
   metadata:
     annotations:
       modules.isambard.ac.uk/load: aws-ofi-nccl-1.18.0   # comma-separated; a family name loads its default
       modules.isambard.ac.uk/load-containers: trainer     # optional: which containers get the modules
   ```

2. **Admission** looks up each requested `Module` and its controller-resolved
   dependency closure. It adds a read-only `ImageVolume` and mount to every
   container named in `load-containers` (by default, every container in
   `spec.containers`), injects `env.set` variables, records the resolved
   metadata in `resolved.modules.isambard.ac.uk/<family>` annotations, and
   ensures `"modules"` is included in `required-plugins.noderesource.dev/pod`.
   It rejects the pod if a module is unknown, unresolved, not permitted in the
   namespace, or conflicts with another loaded module.
3. **module-nri**, the stateless node NRI plugin, runs when each selected
   container is created. It prepends every module's `LD_LIBRARY_PATH` and
   `PATH` directories ahead of the container's existing values, sets
   `ISAMBARD_MODULES`, and mounts any `maskPaths`.

Every module is mounted read-only at a fixed path:

```
/opt/modules/<family>/<version>
```

### Ordering (`LD_LIBRARY_PATH`, `PATH`, and `ISAMBARD_MODULES`)

- **`LD_LIBRARY_PATH` & `PATH`:** Dependent modules come ahead of the modules
  they depend on (descending rank). At equal rank, modules appear in the
  left-to-right order they were listed in `modules.isambard.ac.uk/load`
  (whether named explicitly or by family default), and remaining ties fall back
  to module name. The container's existing `LD_LIBRARY_PATH` or `PATH` stays at
  the end (defaulting `PATH` to `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`
  if unset).
- **`ISAMBARD_MODULES`:** Colon-separated list of loaded module names in
  dependency-first order (ascending rank, matching `status.resolved.modules` and
  Lmod's `LOADEDMODULES`), with equal-rank ties broken by `load` order and then
  module name.

### Selecting containers

`load-containers` is a comma-separated list of names from `spec.containers`.
Every loaded module goes to all the listed containers; to give containers
different modules, run them in separate pods. A pod is rejected if the list
names a container it doesn't have, or selects none. Like `load`, it can't be
changed after the pod is created. Init containers do not get modules. Ephemeral containers added via
`kubectl debug` automatically inherit the pod's loaded modules, unless
`--target` names a container excluded by `load-containers` (and `--copy-to`
pods inherit module annotations at pod creation).

## Module fields

```yaml
apiVersion: modules.isambard.ac.uk/v1alpha1
kind: Module
metadata:
  name: aws-ofi-nccl-1.18.0               # must be <family>-<version>
  labels:
    modules.isambard.ac.uk/family: aws-ofi-nccl   # optional; if set, must equal spec.family
    modules.isambard.ac.uk/default: "true"        # optional: `load: aws-ofi-nccl` picks this one (one per family)
spec:
  family: aws-ofi-nccl                    # lowercase [a-z0-9-], at most 40 chars
  version: 1.18.0                         # lowercase [a-z0-9.-], at most 20 chars
  source:
    image:
      reference: registry.isambard/modules/aws-ofi-nccl@sha256:<64 hex>
  dependsOn: []                           # exact Module names, never family names; at most 32
  env:
    prependPath:
      LD_LIBRARY_PATH: [lib]              # relative to mount path; LD_LIBRARY_PATH and PATH supported
      PATH: [bin]                         # optional: tool/benchmark executables
    set:
      NCCL_NET: "AWS Libfabric"
  maskPaths: [/opt/amazon]                # optional absolute directory paths hidden under an empty ro tmpfs
  access:
    matchLabels: {team: hpc}              # namespace labels; omit to allow every namespace
```

Rules to keep in mind:

- **`spec` is immutable.** To change a module, publish a new version. To
  change which version `load: <family>` picks, move the
  `modules.isambard.ac.uk/default` label (the one mutable part).
- **Name and version characters:** `metadata.name` must equal
  `<family>-<version>`, and both `family` and `version` must use lowercase
  DNS-compatible characters (`[a-z0-9-]` for `family`; `[a-z0-9.-]` for
  `version`, no uppercase or `_`).
- **Labels:** if `modules.isambard.ac.uk/family` is set, it must equal
  `spec.family`. At most one `Module` per family may carry
  `modules.isambard.ac.uk/default: "true"`.
- **Image references:** must be pinned by `@sha256:<64 lowercase hex>`, contain
  no `.` or `..` path segments, and start with a prefix in `registryAllowlist`
  (default `registry.isambard/modules/`).
- **`env.set` names** allow any valid environment variable name by default
  (sites may optionally restrict prefixes via Helm's `envPrefixAllowlist`), and
  cannot overwrite reserved runtime/container variables (`LD_*`, `KUBERNETES_*`,
  `PATH`, `GLIBC_TUNABLES`, `ISAMBARD_MODULES`, `HOME`, `USER`, `PWD`,
  `TMPDIR`, `HOSTNAME`, `SHLVL`, `TERM`). Values are capped at 4096
  characters. Use `prependPath.PATH` for executables rather than `env.set`.
- **User env wins:** a variable the user sets explicitly in the container
  overrides the module's `env.set` value.
- **`maskPaths`:** absolute directory paths only (files cannot be masked with
  `tmpfs`). Duplicate paths across modules in a closure are deduplicated.
  Relative paths, `.` / `..` segments, `/`, `/opt`, `/opt/modules*`, `/proc*`,
  `/sys*`, and `/dev*` are rejected.
- **Conflicts:**
  - Two modules of the same family can't be loaded together.
  - Two modules can't set the same variable to different values.
  - Both are checked across the full `dependsOn` closure.
- **In-use deletion guard:** a `Module` cannot be deleted while another resolved
  `Module` lists it in `dependsOn`. Deleting a retired `Module` that no other
  module depends on does **not** break already-admitted running or restarting
  pods (assuming the digest-pinned image remains pullable).

After you apply a module, check that the controller resolved it:

```bash
kubectl get modules
kubectl get module aws-ofi-nccl-1.18.0 -o jsonpath='{.status.conditions}'
```

A pod that loads a module whose `Resolved` condition is not `True` is rejected
with that condition's message (or `"was not loaded"` if admission sees the
status check first).

---

## Building and publishing an image module

The module's files live in an OCI image, which kubelet mounts as a read-only
[image volume](https://kubernetes.io/docs/concepts/storage/volumes/#image).
Images are immutable and pinned by digest; they are cached per node so every
pod gets the exact same bytes without shared-filesystem metadata load.

### 1. Lay out the image

The image is only a filesystem, with no OS and no entrypoint. Lay it out the
way the module should appear under `/opt/modules/<family>/<version>`:

```
lib/libnccl-net.so
include/...               # optional: headers or docs
```

```dockerfile
# Dockerfile
FROM scratch
COPY lib/ /lib/
```

Build it for every node architecture, push it to a registry in
`registryAllowlist`, and record the digest:

```bash
# podman
podman build --platform linux/arm64 -t registry.isambard/modules/aws-ofi-nccl:1.18.0 .
podman push --digestfile digest registry.isambard/modules/aws-ofi-nccl:1.18.0
cat digest    # sha256:…

# or docker buildx, multi-arch
docker buildx build --platform linux/amd64,linux/arm64 --push \
  --metadata-file meta.json -t registry.isambard/modules/aws-ofi-nccl:1.18.0 .
jq -r '."containerimage.digest"' meta.json
```

### 2. Write the `Module`

```yaml
apiVersion: modules.isambard.ac.uk/v1alpha1
kind: Module
metadata:
  name: aws-ofi-nccl-1.18.0
  labels:
    modules.isambard.ac.uk/family: aws-ofi-nccl
    modules.isambard.ac.uk/default: "true"
spec:
  family: aws-ofi-nccl
  version: 1.18.0
  source:
    image:
      # A tag is not accepted: the reference must end in @sha256:<digest>.
      reference: registry.isambard/modules/aws-ofi-nccl@sha256:<64 hex digits>
  env:
    prependPath:
      LD_LIBRARY_PATH: [lib]
    set:
      NCCL_NET: "AWS Libfabric"
  maskPaths: [/opt/amazon]
```

> **Note on NCCL & container runtimes:** Deep-learning containers (such as NGC
> PyTorch) already ship a matched `libnccl.so.2`. Do **not** add an `nccl`
> dependency to `aws-ofi-nccl` unless you intentionally want to override the
> container's NCCL via `LD_LIBRARY_PATH`. When overriding only the NCCL net
> plugin, `lib/libnccl-net.so` (with `maskPaths: [/opt/amazon]` if the image
> bundles an EFA plugin) avoids shadowing `libnccl.so.2`.

### 3. Packaging private dependencies (`$ORIGIN/../deps`)

Spack and CMake builds often record absolute build-prefix `RPATH`/`RUNPATH`s
(such as `/projects/…/lib`), which don't exist inside user containers. Rather
than exposing helper libraries like `hwloc`, `libcurl`, or `libstdc++` to the
entire container process via `LD_LIBRARY_PATH`, keep private helpers in a
`deps/` directory inside the module image and rewrite your root shared library's
`RUNPATH` before building the `FROM scratch` image:

```bash
patchelf --set-rpath '$ORIGIN/../deps' lib/libnccl-net.so
```

With `$ORIGIN/../deps` set on `DT_RUNPATH` and only `lib` in
`prependPath.LD_LIBRARY_PATH`, the dynamic linker resolves private dependencies
from `deps/` strictly for that module's `.so` without clobbering the container
image's own libraries. Text files and wrapper scripts that hardcode original
Spack prefixes are not relocated automatically.

For binary/tool modules (`prependPath.PATH: [bin]`, e.g. `nccl-tests` or
benchmark tools), note that dynamically linked executables run against the user
container's `libc.so.6`. Build tool modules against an older baseline `glibc`
(such as Debian Bookworm or Alma/Rocky 8/9) so they remain portable across
older user images.

---

## Common errors

| Message | Meaning |
|---|---|
| `module "X" was not loaded: not found, not resolved, not permitted in namespace "ns", or in conflict with another loaded module` | Check `kubectl get module X` and its conditions, and the module's `access.matchLabels` |
| `module "X" is not resolved: …` | A dependency is missing, there is a cycle, or a family/env conflict exists |
| `module "X" requires resolved.modules.isambard.ac.uk/<family>=…, but the pod has …` | Two loaded modules (or their dependencies) need different versions of one family, or set one variable differently |
| `image … is not in an allowed registry` | Push the module image to a registry in `registryAllowlist` |
| `env.set name X must start with one of …` | Rename the variable, or add its prefix to `envPrefixAllowlist` |
| `module "X" is already the default for family "f"` | Remove the default label from the old version first |
| `cannot delete module "X": resolved module "Y" depends on it` | Delete `Y` (or resolve its replacement) before deleting `X` |
| `required plugin "modules" not present` | `module-nri` isn't running on that node; the pod fails closed rather than starting without its modules |
