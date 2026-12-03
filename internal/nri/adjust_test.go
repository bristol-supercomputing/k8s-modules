package nri

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	api "github.com/containerd/nri/pkg/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
	"github.com/isambard-sc/k8s-modules/internal/resolve"
)

func mod(family, version string, opts ...func(*v1.Module)) *v1.Module {
	m := &v1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: family + "-" + version},
		Spec: v1.ModuleSpec{
			Family:  family,
			Version: version,
			Source:  v1.ModuleSource{Image: v1.ImageSource{Reference: "r/x@sha256:" + strings.Repeat("a", 64)}},
		},
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

func withDeps(d ...string) func(*v1.Module) { return func(m *v1.Module) { m.Spec.DependsOn = d } }

func withLib(paths ...string) func(*v1.Module) {
	return func(m *v1.Module) {
		if m.Spec.Env == nil {
			m.Spec.Env = &v1.ModuleEnv{}
		}
		if m.Spec.Env.PrependPath == nil {
			m.Spec.Env.PrependPath = map[string]v1.PathList{}
		}
		m.Spec.Env.PrependPath[v1.EnvLDLibraryPath] = paths
	}
}

func withBin(paths ...string) func(*v1.Module) {
	return func(m *v1.Module) {
		if m.Spec.Env == nil {
			m.Spec.Env = &v1.ModuleEnv{}
		}
		if m.Spec.Env.PrependPath == nil {
			m.Spec.Env.PrependPath = map[string]v1.PathList{}
		}
		m.Spec.Env.PrependPath[v1.EnvPath] = paths
	}
}

func withMask(paths ...string) func(*v1.Module) {
	return func(m *v1.Module) { m.Spec.MaskPaths = paths }
}

func catalogue(t *testing.T, ms ...*v1.Module) map[string]*v1.Module {
	t.Helper()
	c := map[string]*v1.Module{}
	for _, m := range ms {
		c[m.Name] = m
	}
	for _, m := range ms {
		r, err := resolve.Resolve(m.Name, c)
		if err != nil {
			t.Fatal(err)
		}
		m.Status.Resolved = r
	}
	return c
}

func podFor(c map[string]*v1.Module, load, containers string, names ...string) *api.PodSandbox {
	anns := map[string]string{
		v1.AnnotationLoad:            load,
		v1.AnnotationContainers:      containers,
		v1.AnnotationRequiredPlugins: v1.RequiredPluginsValue,
	}
	for _, n := range names {
		for k, v := range c[n].Status.Resolved.Annotations {
			anns[k] = v
		}
	}
	return &api.PodSandbox{Name: "p", Namespace: "ns", Annotations: anns}
}

func ctr(name string, env ...string) *api.Container { return &api.Container{Name: name, Env: env} }

func envOf(t *testing.T, adj *api.ContainerAdjustment) map[string]string {
	t.Helper()
	m := map[string]string{}
	removed := map[string]bool{}
	for _, kv := range adj.GetEnv() {
		if k, isRem := api.IsMarkedForRemoval(kv.Key); isRem {
			delete(m, k)
			removed[k] = true
			continue
		}
		if !removed[kv.Key] {
			t.Errorf("env %s added without prior RemoveEnv", kv.Key)
		}
		m[kv.Key] = kv.Value
	}
	return m
}

func TestAdjustImageChainAndMask(t *testing.T) {
	nccl := mod("nccl", "2", withLib("lib"))
	fab := mod("fab", "1", withLib("lib"), withBin("bin"))
	ofi := mod("ofi", "1", withDeps("nccl-2", "fab-1"), withLib("lib"), withBin("bin"), withMask("/opt/amazon"))
	c := catalogue(t, nccl, fab, ofi)

	adj, err := (&Adjuster{}).Adjust(
		podFor(c, "ofi-1", "main", "ofi-1"),
		ctr("main", "LD_LIBRARY_PATH=/usr/local/cuda/lib64:/opt/modules/nccl/2/lib", "PATH=/usr/local/bin:/usr/bin:/bin"),
	)
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(t, adj)
	if want := "/opt/modules/ofi/1/lib:/opt/modules/fab/1/lib:/opt/modules/nccl/2/lib:/usr/local/cuda/lib64"; env[v1.EnvLDLibraryPath] != want {
		t.Errorf("LD_LIBRARY_PATH = %q\nwant %q", env[v1.EnvLDLibraryPath], want)
	}
	if want := "/opt/modules/ofi/1/bin:/opt/modules/fab/1/bin:/usr/local/bin:/usr/bin:/bin"; env[v1.EnvPath] != want {
		t.Errorf("PATH = %q\nwant %q", env[v1.EnvPath], want)
	}
	if want := "fab-1:nccl-2:ofi-1"; env[v1.EnvLoadedModules] != want {
		t.Errorf("%s = %q, want %q", v1.EnvLoadedModules, env[v1.EnvLoadedModules], want)
	}
	mounts := adj.GetMounts()
	if len(mounts) != 1 || mounts[0].Destination != "/opt/amazon" || mounts[0].Type != "tmpfs" ||
		!reflect.DeepEqual(mounts[0].Options, []string{"ro", "nosuid", "nodev", "noexec", "size=0"}) {
		t.Errorf("mounts = %+v", mounts)
	}
}

func TestAdjustPathFallbackWhenContainerHasNoPath(t *testing.T) {
	tools := mod("tools", "1", withBin("bin"))
	c := catalogue(t, tools)
	adj, err := (&Adjuster{}).Adjust(podFor(c, "tools-1", "main", "tools-1"), ctr("main"))
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(t, adj)
	if want := "/opt/modules/tools/1/bin:" + DefaultPath; env[v1.EnvPath] != want {
		t.Errorf("PATH = %q\nwant %q", env[v1.EnvPath], want)
	}
	if _, ok := env[v1.EnvLDLibraryPath]; ok {
		t.Error("no lib field: LD_LIBRARY_PATH must not be set")
	}
}

func TestAdjustPreservesUserLoadOrderOnEqualRank(t *testing.T) {
	z := mod("zeta", "1", withLib("lib"))
	a := mod("alpha", "2", withLib("lib"))
	c := catalogue(t, z, a)

	// Explicit module name and family-default name both preserve load order over alphabetical order.
	adj, err := (&Adjuster{}).Adjust(podFor(c, "zeta-1, alpha", "main", "zeta-1", "alpha-2"), ctr("main"))
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(t, adj)
	if want := "/opt/modules/zeta/1/lib:/opt/modules/alpha/2/lib"; env[v1.EnvLDLibraryPath] != want {
		t.Errorf("LD_LIBRARY_PATH = %q, want %q", env[v1.EnvLDLibraryPath], want)
	}
	if want := "zeta-1:alpha-2"; env[v1.EnvLoadedModules] != want {
		t.Errorf("%s = %q, want %q", v1.EnvLoadedModules, env[v1.EnvLoadedModules], want)
	}
}

func TestAdjustDeduplicatesMaskPaths(t *testing.T) {
	a := mod("a", "1", withMask("/opt/amazon", "/opt/dup"))
	b := mod("b", "1", withMask("/opt/dup", "/opt/other"))
	c := catalogue(t, a, b)

	adj, err := (&Adjuster{}).Adjust(podFor(c, "a-1,b-1", "main", "a-1", "b-1"), ctr("main"))
	if err != nil {
		t.Fatal(err)
	}
	mounts := adj.GetMounts()
	var dests []string
	for _, mt := range mounts {
		dests = append(dests, mt.Destination)
	}
	slices.Sort(dests)
	if want := []string{"/opt/amazon", "/opt/dup", "/opt/other"}; !reflect.DeepEqual(dests, want) {
		t.Errorf("mask destinations = %v, want %v", dests, want)
	}
	if _, ok := envOf(t, adj)[v1.EnvLDLibraryPath]; ok {
		t.Error("no lib field: LD_LIBRARY_PATH must not be set")
	}
}

func TestAdjustIgnoresPlainPodsAndUnlistedContainers(t *testing.T) {
	c := catalogue(t, mod("x", "1"))
	a := &Adjuster{}
	if adj, err := a.Adjust(&api.PodSandbox{}, ctr("main")); adj != nil || err != nil {
		t.Errorf("empty pod: %v %v", adj, err)
	}
	if adj, err := a.Adjust(&api.PodSandbox{Annotations: map[string]string{"other": "1"}}, ctr("main")); adj != nil || err != nil {
		t.Errorf("plain pod: %v %v", adj, err)
	}
	if adj, err := a.Adjust(podFor(c, "x-1", "main", "x-1"), ctr("init-setup")); adj != nil || err != nil {
		t.Errorf("unlisted container: %v %v", adj, err)
	}
}

func TestAdjustRejectsMisfiledFamilyAnnotation(t *testing.T) {
	p := &api.PodSandbox{
		Name:      "p",
		Namespace: "ns",
		Annotations: map[string]string{
			v1.AnnotationContainers:           "main",
			v1.AnnotationResolvedPrefix + "x": "y-1;rank=10;mount=/opt/modules/y/1",
		},
	}
	if _, err := (&Adjuster{}).Adjust(p, ctr("main")); err == nil || !strings.Contains(err.Error(), "does not name a module of family") {
		t.Errorf("err = %v", err)
	}
}

func TestAdjustDeterministic(t *testing.T) {
	c := catalogue(t, mod("a", "1", withLib("lib")), mod("b", "1", withLib("lib")), mod("top", "1", withDeps("a-1", "b-1"), withLib("lib")))
	a := &Adjuster{}
	first, err := a.Adjust(podFor(c, "top-1", "main", "top-1"), ctr("main"))
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		again, err := a.Adjust(podFor(c, "top-1", "main", "top-1"), ctr("main"))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatal("Adjust is not deterministic")
		}
	}
}

func TestParseValue(t *testing.T) {
	v, err := ParseValue("aws-1.0;rank=20;mount=/opt/modules/aws/1.0;lib=/opt/modules/aws/1.0/lib:/opt/modules/aws/1.0/deps;bin=/opt/modules/aws/1.0/bin;mask=/opt/amazon:/usr/lib/m")
	if err != nil {
		t.Fatal(err)
	}
	want := ModuleValue{
		Name:  "aws-1.0",
		Rank:  20,
		Mount: "/opt/modules/aws/1.0",
		Lib:   []string{"/opt/modules/aws/1.0/lib", "/opt/modules/aws/1.0/deps"},
		Bin:   []string{"/opt/modules/aws/1.0/bin"},
		Mask:  []string{"/opt/amazon", "/usr/lib/m"},
	}
	if !reflect.DeepEqual(v, want) {
		t.Errorf("got %+v", v)
	}
	for _, bad := range []string{
		"",
		"x;rank=a;mount=/opt/modules/x/1",
		"x;mount=/opt/modules/x/1",
		"x;rank=10;junk;mount=/opt/modules/x/1",
		"x;rank=10;unknown=1;mount=/opt/modules/x/1",
		"x;rank=10;rank=20;mount=/opt/modules/x/1",
		"x;rank=10;mount=/etc/x",
		"x;rank=10;mount=/opt/modules/../etc",
		"x;rank=10;mount=/opt/modules/x/1;lib=/etc",
		"x;rank=10;mount=/opt/modules/x/1;lib=/opt/modules/x/1/../y",
		"x;rank=10;mount=/opt/modules/x/1;lib=",
		"x;rank=10;mount=/opt/modules/x/1;bin=/usr/bin",
		"x;rank=10;mount=/opt/modules/x/1;bin=/opt/modules/x/1/../bin",
		"x;rank=10;mount=/opt/modules/x/1;bin=",
		"x;rank=10;mount=/opt/modules/x/1;mask=/",
		"x;rank=10;mount=/opt/modules/x/1;mask=/opt",
		"x;rank=10;mount=/opt/modules/x/1;mask=/opt/modules/x/1",
		"x;rank=10;mount=/opt/modules/x/1;mask=/proc/acpi",
		"x;rank=10;mount=/opt/modules/x/1;mask=/etc/../opt",
		"x;rank=10;mount=/opt/modules/x/1;mask=",
	} {
		if _, err := ParseValue(bad); err == nil {
			t.Errorf("ParseValue(%q) must fail", bad)
		}
	}
}

func TestPrependLibraryPath(t *testing.T) {
	cases := []struct {
		env  []string
		dirs []string
		want string
	}{
		{nil, []string{"/m/lib"}, "/m/lib"},
		{[]string{"LD_LIBRARY_PATH=/a:/m/lib:/b"}, []string{"/m/lib", "/n/lib"}, "/m/lib:/n/lib:/a:/b"},
		{[]string{"LD_LIBRARY_PATH=/first", "LD_LIBRARY_PATH=/second"}, []string{"/m"}, "/m:/first"},
		{[]string{"LD_LIBRARY_PATH=::/a:"}, []string{"/m", "/m", ""}, "/m:/a"},
	}
	for _, c := range cases {
		if got := PrependLibraryPath(c.env, c.dirs); got != c.want {
			t.Errorf("PrependLibraryPath(%v, %v) = %q, want %q", c.env, c.dirs, got, c.want)
		}
	}
}

func TestAdjustEphemeralContainerWithModuleMounts(t *testing.T) {
	a := mod("a", "1", withLib("lib"))
	b := mod("b", "1", withDeps("a-1"), withLib("lib"), withBin("bin"), withMask("/opt/mask"))
	c := catalogue(t, a, b)
	p := podFor(c, "b-1", "trainer", "b-1")

	dbg := &api.Container{
		Name:   "debug-abc",
		Env:    []string{"PATH=/usr/local/bin:/usr/bin"},
		Mounts: []*api.Mount{{Destination: "/opt/modules/a/1"}, {Destination: "/opt/modules/b/1"}},
	}
	adj, err := (&Adjuster{}).Adjust(p, dbg)
	if err != nil {
		t.Fatal(err)
	}
	if adj == nil {
		t.Fatal("expected adjustment for ephemeral container with all module mounts")
	}
	env := envOf(t, adj)
	if want := "/opt/modules/b/1/lib:/opt/modules/a/1/lib"; env[v1.EnvLDLibraryPath] != want {
		t.Errorf("LD_LIBRARY_PATH = %q, want %q", env[v1.EnvLDLibraryPath], want)
	}
	if want := "/opt/modules/b/1/bin:/usr/local/bin:/usr/bin"; env[v1.EnvPath] != want {
		t.Errorf("PATH = %q, want %q", env[v1.EnvPath], want)
	}
	if want := "a-1:b-1"; env[v1.EnvLoadedModules] != want {
		t.Errorf("%s = %q, want %q", v1.EnvLoadedModules, env[v1.EnvLoadedModules], want)
	}
	if len(adj.GetMounts()) != 1 || adj.GetMounts()[0].Destination != "/opt/mask" {
		t.Errorf("mounts = %+v", adj.GetMounts())
	}

	missing := &api.Container{
		Name:   "debug-xyz",
		Mounts: []*api.Mount{{Destination: "/opt/modules/a/1"}},
	}
	if adj, err := (&Adjuster{}).Adjust(p, missing); adj != nil || err != nil {
		t.Errorf("container missing a module mount must return nil, nil; got %v, %v", adj, err)
	}
	if adj, err := (&Adjuster{}).Adjust(p, ctr("debug-none")); adj != nil || err != nil {
		t.Errorf("container with no module mounts must return nil, nil; got %v, %v", adj, err)
	}
}
