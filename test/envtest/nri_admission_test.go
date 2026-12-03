package integration

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
	"github.com/isambard-sc/k8s-modules/internal/resolve"
)

func TestAdmissionNRIAnnotations(t *testing.T) {
	m := imageModule(newFamily("nriann"), "1")
	create(t, m)
	m = waitResolved(t, m.Name)
	ns := newNamespace(t, nil)
	p := admit(t, func() *corev1.Pod {
		return newPod(ns, m.Name, corev1.Container{Name: "a", Image: "busybox"}, corev1.Container{Name: "b", Image: "busybox"})
	}, hasAnnotations(map[string]string{v1.AnnotationContainers: "a,b", v1.AnnotationRequiredPlugins: v1.RequiredPluginsValue}))

	for key, value := range map[string]string{v1.AnnotationContainers: "a", v1.AnnotationLoadContainers: "a", v1.AnnotationRequiredPlugins: "[]"} {
		cur := &corev1.Pod{}
		if err := k8s.Get(ctx, client.ObjectKeyFromObject(p), cur); err != nil {
			t.Fatal(err)
		}
		cur.Annotations[key] = value
		if err := k8s.Update(ctx, cur); err == nil || !strings.Contains(err.Error(), "cannot be changed after the pod is created") {
			t.Errorf("changing %s: err = %v", key, err)
		}
	}

	plain := newPod(ns, "")
	create(t, plain)
	if _, ok := plain.Annotations[v1.AnnotationContainers]; ok {
		t.Error("a pod loading no modules must not get NRI annotations")
	}
}

func TestAdmissionNRIAnnotationsRequired(t *testing.T) {
	fam := newFamily("nrireq")
	m := imageModule(fam, "1")
	create(t, m)
	m = waitResolved(t, m.Name)
	ns := newNamespace(t, nil)
	key := v1.AnnotationResolvedPrefix + fam

	// Direct internal annotations without modules.isambard.ac.uk/load are rejected.
	reject(t, func() *corev1.Pod {
		p := newPod(ns, "")
		p.Annotations[key] = m.Status.Resolved.Annotations[key]
		p.Annotations[v1.AnnotationContainers] = "main"
		p.Annotations[v1.AnnotationRequiredPlugins] = v1.RequiredPluginsValue
		return p
	}, "require modules.isambard.ac.uk/load")

	reject(t, func() *corev1.Pod {
		p := newPod(ns, "")
		p.Annotations[v1.AnnotationContainers] = "main"
		return p
	}, "require modules.isambard.ac.uk/load")

	// Empty load annotations are rejected.
	for _, empty := range []string{"", " , "} {
		reject(t, func() *corev1.Pod {
			p := newPod(ns, "")
			p.Annotations[v1.AnnotationLoad] = empty
			return p
		}, "modules.isambard.ac.uk/load selects no modules")
	}

	// Pre-existing required-plugins.noderesource.dev/pod preserves other NRI plugins.
	admit(t, func() *corev1.Pod {
		p := newPod(ns, m.Name)
		p.Annotations[v1.AnnotationRequiredPlugins] = `["cxi"]`
		return p
	}, hasAnnotations(map[string]string{v1.AnnotationRequiredPlugins: `["cxi","modules"]`}))
}

func TestAdmissionLoadContainers(t *testing.T) {
	fam := newFamily("sel")
	m := imageModule(fam, "1", withEnv("NCCL_DEBUG", "INFO"))
	create(t, m)
	m = waitResolved(t, m.Name)
	ns := newNamespace(t, nil)
	pod := func(sel string) func() *corev1.Pod {
		return func() *corev1.Pod {
			p := newPod(ns, m.Name, corev1.Container{Name: "a", Image: "busybox"}, corev1.Container{Name: "b", Image: "busybox"},
				corev1.Container{Name: "c", Image: "busybox"})
			p.Annotations[v1.AnnotationLoadContainers] = sel
			return p
		}
	}

	p := admit(t, pod("c, a"), hasAnnotations(map[string]string{v1.AnnotationContainers: "a,c"}))
	for _, c := range p.Spec.Containers {
		_, hasEnv := envValue(c, "NCCL_DEBUG")
		selected := c.Name != "b"
		if (len(c.VolumeMounts) == 1) != selected || hasEnv != selected {
			t.Errorf("container %s (selected=%v): mounts = %+v, NCCL_DEBUG set = %v", c.Name, selected, c.VolumeMounts, hasEnv)
		}
	}
	if len(p.Spec.Volumes) != 1 {
		t.Errorf("volumes = %+v, want the one image volume", p.Spec.Volumes)
	}

	reject(t, pod("a,sidecar"), `modules.isambard.ac.uk/load-containers names "sidecar", which is not a container in spec.containers`)
	reject(t, pod(" , "), "modules.isambard.ac.uk/load-containers selects no containers")
	reject(t, pod(""), "modules.isambard.ac.uk/load-containers selects no containers")
}

// NRI's validator gives required-plugins.noderesource.dev/container.<name>
// precedence over /pod, and tolerate-missing-plugins could opt out, so any
// other *.noderesource.dev key on a module pod is rejected.
func TestAdmissionRejectsOtherNodeResourceKeys(t *testing.T) {
	fam := newFamily("nrikey")
	m := imageModule(fam, "1")
	create(t, m)
	m = waitResolved(t, m.Name)
	ns := newNamespace(t, nil)
	for _, key := range []string{
		"required-plugins.noderesource.dev/container.main",
		"required-plugins.noderesource.dev",
		"tolerate-missing-plugins.noderesource.dev/pod",
		"tolerate-missing-plugins.noderesource.dev",
	} {
		reject(t, func() *corev1.Pod {
			p := newPod(ns, m.Name)
			p.Annotations[key] = "[]"
			return p
		}, "may not set other *.noderesource.dev annotations")
	}
	p := admit(t, func() *corev1.Pod { return newPod(ns, m.Name) }, hasAnnotations(m.Status.Resolved.Annotations))
	for _, key := range []string{
		"required-plugins.noderesource.dev/container.main",
		"tolerate-missing-plugins.noderesource.dev/pod",
	} {
		cur := &corev1.Pod{}
		if err := k8s.Get(ctx, client.ObjectKeyFromObject(p), cur); err != nil {
			t.Fatal(err)
		}
		cur.Annotations[key] = "[]"
		if err := k8s.Update(ctx, cur); err == nil || !strings.Contains(err.Error(), "cannot be changed after the pod is created") {
			t.Errorf("adding %s on UPDATE: err = %v", key, err)
		}
	}

	// pods/binding cannot inject module or noderesource.dev annotations either.
	for _, key := range []string{
		v1.AnnotationResolvedPrefix + fam,
		"required-plugins.noderesource.dev/container.main",
	} {
		b := &corev1.Binding{
			ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: ns, Annotations: map[string]string{key: "x"}},
			Target:     corev1.ObjectReference{Kind: "Node", Name: "n1"},
		}
		if err := k8s.SubResource("binding").Create(ctx, p, b); err == nil || !strings.Contains(err.Error(), "pods/binding may not set module or noderesource.dev annotations") {
			t.Errorf("pods/binding with %s: err = %v", key, err)
		}
	}

	// A normal Binding without module/noderesource.dev annotations succeeds.
	plain := newPod(ns, "")
	create(t, plain)
	okBinding := &corev1.Binding{
		ObjectMeta: metav1.ObjectMeta{Name: plain.Name, Namespace: ns, Annotations: map[string]string{"other": "ok"}},
		Target:     corev1.ObjectReference{Kind: "Node", Name: "n1"},
	}
	if err := k8s.SubResource("binding").Create(ctx, plain, okBinding); err != nil {
		t.Errorf("plain pods/binding failed: %v", err)
	}
}

func ephemEnvValue(ec corev1.EphemeralContainer, name string) (string, bool) {
	for _, e := range ec.Env {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

func TestAdmissionEphemeralContainersInheritModules(t *testing.T) {
	famA, famB := newFamily("eph-a"), newFamily("eph-b")
	modA := imageModule(famA, "1", withEnv("NCCL_DEBUG", "INFO"))
	modB := imageModule(famB, "1", withDeps(modA.Name))
	create(t, modA)
	create(t, modB)
	waitResolved(t, modA.Name)
	waitResolved(t, modB.Name)

	ns := newNamespace(t, nil)
	p := admit(t, func() *corev1.Pod {
		pod := newPod(ns, modB.Name,
			corev1.Container{Name: "trainer", Image: "busybox"},
			corev1.Container{Name: "sidecar", Image: "busybox"},
		)
		pod.Annotations[v1.AnnotationLoadContainers] = "trainer"
		return pod
	}, hasAnnotations(map[string]string{v1.AnnotationContainers: "trainer"}))

	hasMounts := func(ec corev1.EphemeralContainer, mods ...*v1.Module) bool {
		if len(ec.VolumeMounts) != len(mods) {
			return false
		}
		for _, m := range mods {
			wantName := resolve.VolumeName(m.Name)
			wantPath := "/opt/modules/" + m.Spec.Family + "/" + m.Spec.Version
			found := false
			for _, vm := range ec.VolumeMounts {
				if vm.Name == wantName && vm.MountPath == wantPath && vm.ReadOnly {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}

	// (a) Un-targeted ephemeral container inherits both module mounts and module env.
	p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg-pod", Image: "busybox"},
	})
	if err := k8s.SubResource("ephemeralcontainers").Update(ctx, p); err != nil {
		t.Fatalf("add dbg-pod: %v", err)
	}
	dbgPod := p.Spec.EphemeralContainers[0]
	if !hasMounts(dbgPod, modA, modB) {
		t.Errorf("dbg-pod mounts = %+v, want mounts for %s and %s", dbgPod.VolumeMounts, modA.Name, modB.Name)
	}
	if got, ok := ephemEnvValue(dbgPod, "NCCL_DEBUG"); !ok || got != "INFO" {
		t.Errorf("dbg-pod NCCL_DEBUG = (%q, %v), want (INFO, true)", got, ok)
	}

	// (b) Targeted selected container inherits mounts, preserves explicit user env override,
	// and does not disturb the already-existing dbg-pod ephemeral container.
	p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:  "dbg-trainer",
			Image: "busybox",
			Env:   []corev1.EnvVar{{Name: "NCCL_DEBUG", Value: "TRACE"}},
		},
		TargetContainerName: "trainer",
	})
	if err := k8s.SubResource("ephemeralcontainers").Update(ctx, p); err != nil {
		t.Fatalf("add dbg-trainer: %v", err)
	}
	if !hasMounts(p.Spec.EphemeralContainers[0], modA, modB) {
		t.Errorf("existing dbg-pod mounts changed: %+v", p.Spec.EphemeralContainers[0].VolumeMounts)
	}
	dbgTrainer := p.Spec.EphemeralContainers[1]
	if !hasMounts(dbgTrainer, modA, modB) {
		t.Errorf("dbg-trainer mounts = %+v, want mounts for %s and %s", dbgTrainer.VolumeMounts, modA.Name, modB.Name)
	}
	if got, ok := ephemEnvValue(dbgTrainer, "NCCL_DEBUG"); !ok || got != "TRACE" || len(dbgTrainer.Env) != 1 {
		t.Errorf("dbg-trainer env = %+v, want single NCCL_DEBUG=TRACE", dbgTrainer.Env)
	}

	// (c) Ephemeral container targeting an excluded container receives neither module mounts nor env.
	p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg-sidecar", Image: "busybox"},
		TargetContainerName:      "sidecar",
	})
	if err := k8s.SubResource("ephemeralcontainers").Update(ctx, p); err != nil {
		t.Fatalf("add dbg-sidecar: %v", err)
	}
	dbgSidecar := p.Spec.EphemeralContainers[2]
	if len(dbgSidecar.VolumeMounts) != 0 || len(dbgSidecar.Env) != 0 {
		t.Errorf("dbg-sidecar must receive no module mounts or env, got mounts=%+v env=%+v", dbgSidecar.VolumeMounts, dbgSidecar.Env)
	}

	// (d) Module annotations cannot be altered via pods/ephemeralcontainers updates
	// (apiserver strips metadata edits on this subresource before persistence, and VAP backs it up).
	tamper := p.DeepCopy()
	tamper.Annotations[v1.AnnotationLoad] = modA.Name
	err := k8s.SubResource("ephemeralcontainers").Update(ctx, tamper)
	if err != nil {
		if !strings.Contains(err.Error(), "cannot be changed after the pod is created") {
			t.Errorf("tampering annotations via pods/ephemeralcontainers: unexpected err = %v", err)
		}
	} else if got := tamper.Annotations[v1.AnnotationLoad]; got != modB.Name {
		t.Errorf("tampering annotations via pods/ephemeralcontainers persisted %q, want %q", got, modB.Name)
	}

	// (e) Deleting standalone Module after pod admission still lets ephemeral containers inherit from oldObject.
	gone := imageModule(newFamily("gone"), "1", withEnv("NCCL_ALGO", "ring"))
	create(t, gone)
	waitResolved(t, gone.Name)
	pGone := admit(t, func() *corev1.Pod {
		return newPod(ns, gone.Name)
	}, hasAnnotations(map[string]string{v1.AnnotationResolvedPrefix + gone.Spec.Family: resolve.AnnotationValue(gone, 10)}))
	if err := k8s.Delete(ctx, gone); err != nil {
		t.Fatalf("delete standalone module gone-1: %v", err)
	}
	pGone.Spec.EphemeralContainers = append(pGone.Spec.EphemeralContainers, corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg-after-delete", Image: "busybox"},
	})
	if err := k8s.SubResource("ephemeralcontainers").Update(ctx, pGone); err != nil {
		t.Fatalf("add ephemeral container after module deletion: %v", err)
	}
	dbgGone := pGone.Spec.EphemeralContainers[0]
	if !hasMounts(dbgGone, gone) {
		t.Errorf("dbg-after-delete mounts = %+v, want mount for %s", dbgGone.VolumeMounts, gone.Name)
	}
	if got, ok := ephemEnvValue(dbgGone, "NCCL_ALGO"); !ok || got != "ring" {
		t.Errorf("dbg-after-delete NCCL_ALGO = (%q, %v), want (ring, true)", got, ok)
	}
}
