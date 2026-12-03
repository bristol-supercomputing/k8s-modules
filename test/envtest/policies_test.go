package integration

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

const probeNS = "policy-probe"

func installManifests() error {
	out, err := exec.Command("helm", "template", "k8s-modules", chart,
		"--namespace", modulesNamespace,
		"--set", "registryAllowlist[0]="+testRegistry).Output()
	if err != nil {
		return fmt.Errorf("helm template: %w", err)
	}
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		u := &unstructured.Unstructured{}
		if err := dec.Decode(&u.Object); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		if len(u.Object) == 0 {
			continue
		}
		kind := u.GetKind()
		isRBAC := kind == "ServiceAccount" || kind == "ClusterRole" || kind == "ClusterRoleBinding" || kind == "Role" || kind == "RoleBinding"
		if !strings.HasPrefix(u.GetAPIVersion(), "admissionregistration.k8s.io/") && !isRBAC {
			continue
		}
		if err := k8s.Create(ctx, u); err != nil {
			return fmt.Errorf("create %s %s: %w", kind, u.GetName(), err)
		}
	}
	return nil
}

// waitForPolicies blocks until each policy and its param informer is live,
// so tests never race policy start-up.
func waitForPolicies() error {
	if err := k8s.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: probeNS}}); err != nil {
		return err
	}
	probe := imageModule("probe", "1", withDefault())
	if err := k8s.Create(ctx, probe); err != nil {
		return err
	}
	probeACL := imageModule("probe-acl", "1", withAccess(map[string]string{"allow": "yes"}))
	if err := k8s.Create(ctx, probeACL); err != nil {
		return err
	}
	probeDep := imageModule("probe-dep", "1", withDeps("probe-1"))
	if err := k8s.Create(ctx, probeDep); err != nil {
		return err
	}
	probePod := func(anns map[string]string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "probe-", Namespace: probeNS, Annotations: anns},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
		}
	}
	bindPod := probePod(nil)
	if err := k8s.Create(ctx, bindPod); err != nil {
		return err
	}
	defer func() { _ = k8s.Delete(ctx, bindPod) }()

	checks := []struct {
		name string
		try  func() (bool, error)
	}{
		{"mutating policy", func() (bool, error) {
			p := probePod(map[string]string{v1.AnnotationLoad: "probe-1"})
			if err := k8s.Create(ctx, p); err != nil {
				return false, nil
			}
			defer k8s.Delete(ctx, p)
			_, ok := p.Annotations[v1.AnnotationResolvedPrefix+"probe"]
			return ok, nil
		}},
		{"ephemeral-modules policy", func() (bool, error) {
			p := probePod(map[string]string{v1.AnnotationLoad: "probe-1"})
			if err := k8s.Create(ctx, p); err != nil {
				return false, nil
			}
			defer k8s.Delete(ctx, p)
			if _, ok := p.Annotations[v1.AnnotationResolvedPrefix+"probe"]; !ok {
				return false, nil
			}
			p.Spec.EphemeralContainers = []corev1.EphemeralContainer{{
				EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg", Image: "busybox"},
			}}
			if err := k8s.SubResource("ephemeralcontainers").Update(ctx, p); err != nil {
				return false, nil
			}
			return len(p.Spec.EphemeralContainers) == 1 && len(p.Spec.EphemeralContainers[0].VolumeMounts) > 0, nil
		}},
		{"pods policy", func() (bool, error) { return rejected(probePod(map[string]string{v1.AnnotationLoad: "Bad!"})), nil }},
		{"pod-consistency policy", func() (bool, error) {
			p := probePod(map[string]string{v1.AnnotationLoad: "probe-acl-1"})
			err := k8s.Create(ctx, p)
			if err == nil {
				_ = k8s.Delete(ctx, p)
				return false, nil
			}
			return strings.Contains(err.Error(), "not permitted in namespace"), nil
		}},
		{"pod-bindings policy", func() (bool, error) {
			b := &corev1.Binding{
				ObjectMeta: metav1.ObjectMeta{Name: bindPod.Name, Namespace: probeNS, Annotations: map[string]string{v1.AnnotationLoad: "probe-1"}},
				Target:     corev1.ObjectReference{Kind: "Node", Name: "n1"},
			}
			err := k8s.SubResource("binding").Create(ctx, bindPod, b)
			return err != nil && strings.Contains(err.Error(), "pods/binding may not set module or noderesource.dev annotations"), nil
		}},
		{"module-guards policy", func() (bool, error) {
			m := imageModule("probe", "2")
			m.Spec.Source.Image.Reference = "evil.test/x" + digest()
			return rejected(m), nil
		}},
		{"module-default policy", func() (bool, error) { return rejected(imageModule("probe", "3", withDefault())), nil }},
		{"module-in-use policy", func() (bool, error) {
			dep := &v1.Module{}
			if err := k8s.Get(ctx, client.ObjectKey{Name: probeDep.Name}, dep); err != nil {
				return false, nil
			}
			if dep.Status.Resolved == nil {
				return false, nil
			}
			err := k8s.Delete(ctx, probe.DeepCopy())
			if err == nil {
				_ = k8s.Create(ctx, imageModule("probe", "1", withDefault()))
				return false, nil
			}
			return strings.Contains(err.Error(), "cannot delete module"), nil
		}},
	}
	for _, c := range checks {
		deadline := time.Now().Add(60 * time.Second)
		for {
			ok, err := c.try()
			if err != nil {
				return err
			}
			if ok {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s never became active", c.name)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return nil
}

// rejected creates obj and reports whether admission refused it. An accepted
// object is deleted again.
func rejected(obj client.Object) bool {
	if err := k8s.Create(ctx, obj); err != nil {
		return true
	}
	_ = k8s.Delete(ctx, obj)
	return false
}
