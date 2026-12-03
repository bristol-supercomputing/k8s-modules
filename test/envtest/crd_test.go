package integration

import (
	"strings"
	"testing"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

func TestCRDValidation(t *testing.T) {
	ok := func(f string) *v1.Module { return imageModule(f, "1.0") }
	cases := []struct {
		name   string
		mutate func(*v1.Module)
		want   string // "" means the create must succeed
	}{
		{"valid image", func(m *v1.Module) {}, ""},
		{"name mismatch", func(m *v1.Module) { m.Name = m.Name + "x" }, "metadata.name must be <spec.family>-<spec.version>"},
		{"mismatched family label", func(m *v1.Module) { m.Labels[v1.LabelFamily] = "wrong" }, "modules.isambard.ac.uk/family label must equal spec.family"},
		{"tag not digest", func(m *v1.Module) { m.Spec.Source.Image.Reference = testRegistry + "x:latest" }, "spec.source.image.reference"},
		{"uppercase digest", func(m *v1.Module) {
			m.Spec.Source.Image.Reference = testRegistry + "x@sha256:" + strings.Repeat("A", 64)
		}, "spec.source.image.reference"},
		{"image reference dotdot", func(m *v1.Module) {
			m.Spec.Source.Image.Reference = testRegistry + "../evil/x" + digest()
		}, "must not contain empty, '.' or '..' path segments"},
		{"uppercase version", func(m *v1.Module) {
			m.Spec.Version = "1.0A"
			m.Name = m.Spec.Family + "-" + m.Spec.Version
		}, "spec.version"},
		{"underscore version", func(m *v1.Module) {
			m.Spec.Version = "1.0_rc"
			m.Name = m.Spec.Family + "-" + m.Spec.Version
		}, "spec.version"},
		{"prependPath PATH", func(m *v1.Module) {
			m.Spec.Env = &v1.ModuleEnv{PrependPath: map[string]v1.PathList{"PATH": {"bin"}, "LD_LIBRARY_PATH": {"lib"}}}
		}, ""},
		{"prependPath invalid key PYTHONPATH", func(m *v1.Module) {
			m.Spec.Env = &v1.ModuleEnv{PrependPath: map[string]v1.PathList{"PYTHONPATH": {"lib"}}}
		}, "only LD_LIBRARY_PATH and PATH may be prepended"},
		{"prependPath absolute", func(m *v1.Module) { withLib("/lib")(m) }, "spec.env.prependPath"},
		{"prependPath dotdot", func(m *v1.Module) { withLib("lib/../..")(m) }, "'..' segments"},
		{"prependPath colon", func(m *v1.Module) { withLib("lib:evil")(m) }, "spec.env.prependPath"},
		{"env LD_PRELOAD", func(m *v1.Module) { withEnv("LD_PRELOAD", "x")(m) }, "may not set LD_*"},
		{"env LD_DEBUG", func(m *v1.Module) { withEnv("LD_DEBUG", "libs")(m) }, "may not set LD_*"},
		{"env KUBERNETES_PORT", func(m *v1.Module) { withEnv("KUBERNETES_PORT", "1")(m) }, "may not set LD_*"},
		{"env HOME", func(m *v1.Module) { withEnv("HOME", "/tmp")(m) }, "may not set LD_*"},
		{"env GLIBC_TUNABLES", func(m *v1.Module) { withEnv("GLIBC_TUNABLES", "x")(m) }, "may not set LD_*"},
		{"env ISAMBARD_MODULES", func(m *v1.Module) { withEnv("ISAMBARD_MODULES", "x")(m) }, "may not set LD_*"},
		{"env PATH", func(m *v1.Module) { withEnv("PATH", "x")(m) }, "may not set LD_*"},
		{"env bad name", func(m *v1.Module) { withEnv("1NCCL", "x")(m) }, "env.set names must match"},
		{"self dependency", func(m *v1.Module) { m.Spec.DependsOn = []string{m.Name} }, "cannot depend on itself"},
		{"relative maskPath", func(m *v1.Module) { m.Spec.MaskPaths = []string{"usr/lib"} }, "spec.maskPaths"},
		{"maskPath root", func(m *v1.Module) { m.Spec.MaskPaths = []string{"/"} }, "spec.maskPaths"},
		{"maskPath dotdot", func(m *v1.Module) { m.Spec.MaskPaths = []string{"/opt/../etc"} }, "'.' or '..' segments"},
		{"maskPath /opt/modules", func(m *v1.Module) { m.Spec.MaskPaths = []string{"/opt/modules/x"} }, "may not target /opt, /opt/modules, /proc, /sys or /dev"},
		{"maskPath /proc", func(m *v1.Module) { m.Spec.MaskPaths = []string{"/proc/acpi"} }, "may not target /opt, /opt/modules, /proc, /sys or /dev"},
		{"uppercase family", func(m *v1.Module) { m.Spec.Family = "NCCL"; m.Name = "NCCL-1.0" }, "spec.family"},
		{"version too long", func(m *v1.Module) {
			m.Spec.Version = strings.Repeat("1", 21)
			m.Name = m.Spec.Family + "-" + m.Spec.Version
		}, "spec.version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := ok(newFamily("crd"))
			c.mutate(m)
			if c.want == "" {
				create(t, m)
				return
			}
			expectCreateError(t, m, c.want)
		})
	}
}

func TestCRDSpecImmutable(t *testing.T) {
	m := imageModule(newFamily("immut"), "1.0", withEnv("NCCL_DEBUG", "INFO"))
	create(t, m)
	m.Spec.Env.Set["NCCL_DEBUG"] = "WARN"
	err := k8s.Update(ctx, m)
	if err == nil || !strings.Contains(err.Error(), "spec is immutable") {
		t.Fatalf("update: %v, want spec is immutable", err)
	}
}
