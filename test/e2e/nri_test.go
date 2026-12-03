//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

func createModule(t *testing.T, c client.Client, m *v1.Module) {
	t.Helper()
	_ = c.Delete(ctx, m.DeepCopy())
	waitFor(t, 30*time.Second, func() error { return c.Create(ctx, m.DeepCopy()) })
	t.Cleanup(func() { _ = c.Delete(ctx, m) })
	waitReason(t, c, m.Name, "Resolved")
}

// waitContainerError waits until the pod's container fails to start with a
// message containing substr.
func waitContainerError(t *testing.T, c client.Client, p *corev1.Pod, substr string) {
	t.Helper()
	waitFor(t, 3*time.Minute, func() error {
		if err := c.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		for _, s := range p.Status.ContainerStatuses {
			for _, msg := range []string{waitingMsg(s.State), terminatedMsg(s.State), terminatedMsg(s.LastTerminationState)} {
				if strings.Contains(msg, substr) {
					return nil
				}
			}
		}
		return fmt.Errorf("pod %s: no container error containing %q yet: %+v", p.Name, substr, p.Status.ContainerStatuses)
	})
}

func waitingMsg(s corev1.ContainerState) string {
	if s.Waiting != nil {
		return s.Waiting.Message
	}
	return ""
}

func terminatedMsg(s corev1.ContainerState) string {
	if s.Terminated != nil {
		return s.Terminated.Message
	}
	return ""
}

func TestNRIImageModuleEnv(t *testing.T) {
	c := newClient(t)
	createModule(t, c, &v1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: "e2e-path-1"},
		Spec: v1.ModuleSpec{
			Family:  "e2e-path",
			Version: "1",
			Source:  v1.ModuleSource{Image: v1.ImageSource{Reference: ncclImage(t, c)}},
			Env: &v1.ModuleEnv{PrependPath: map[string]v1.PathList{
				v1.EnvLDLibraryPath: {"lib"},
				v1.EnvPath:          {"bin"},
			}},
		},
	})
	ns := namespace(t, c, "e2e-nri-env")
	runPodSpec(t, c, shellPod(ns, "env", "docker.io/library/busybox:1.37", "e2e-path-1", `
case "$LD_LIBRARY_PATH" in /opt/modules/e2e-path/1/lib*) ;; *) echo "LD_LIBRARY_PATH=$LD_LIBRARY_PATH"; exit 1;; esac
case "$PATH" in /opt/modules/e2e-path/1/bin:*) ;; *) echo "PATH=$PATH"; exit 1;; esac
command -v true >/dev/null
test "$ISAMBARD_MODULES" = e2e-path-1`))
}

func TestNRIMaskPaths(t *testing.T) {
	c := newClient(t)
	img := ncclImage(t, c)
	createModule(t, c, &v1.Module{ObjectMeta: metav1.ObjectMeta{Name: "e2e-maska-1"},
		Spec: v1.ModuleSpec{Family: "e2e-maska", Version: "1", MaskPaths: []string{"/var/spool"},
			Source: v1.ModuleSource{Image: v1.ImageSource{Reference: img}}}})
	createModule(t, c, &v1.Module{ObjectMeta: metav1.ObjectMeta{Name: "e2e-maskb-1"},
		Spec: v1.ModuleSpec{Family: "e2e-maskb", Version: "1", MaskPaths: []string{"/var/spool"},
			Source: v1.ModuleSource{Image: v1.ImageSource{Reference: img}}}})
	ns := namespace(t, c, "e2e-nri-mask")
	runPodSpec(t, c, shellPod(ns, "mask", "docker.io/library/busybox:1.37", "e2e-maska-1,e2e-maskb-1", `test -z "$(ls -A /var/spool)"`))
}

func TestNRIFailClosed(t *testing.T) {
	c := newClient(t)
	ds := types.NamespacedName{Namespace: "module-system", Name: "module-nri"}
	setSelector := func(sel map[string]string) {
		patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"nodeSelector": sel}}}})
		if err := c.Patch(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: ds.Namespace, Name: ds.Name}}, client.RawPatch(types.StrategicMergePatchType, patch)); err != nil {
			t.Fatal(err)
		}
	}
	dsReady := func(want int32) func() error {
		return func() error {
			d := &appsv1.DaemonSet{}
			if err := c.Get(ctx, ds, d); err != nil {
				return err
			}
			if d.Status.NumberReady != want || d.Status.DesiredNumberScheduled != want || d.Status.UpdatedNumberScheduled != want {
				return fmt.Errorf("daemonset ready=%d desired=%d, want %d", d.Status.NumberReady, d.Status.DesiredNumberScheduled, want)
			}
			return nil
		}
	}
	nodes := &corev1.NodeList{}
	if err := c.List(ctx, nodes); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		setSelector(nil)
		waitFor(t, 3*time.Minute, dsReady(int32(len(nodes.Items))))
	})
	setSelector(map[string]string{"isambard-test/nowhere": "true"})
	waitFor(t, 2*time.Minute, func() error {
		pods := &corev1.PodList{}
		if err := c.List(ctx, pods, client.InNamespace(ds.Namespace), client.MatchingLabels{"app.kubernetes.io/name": "module-nri"}); err != nil {
			return err
		}
		if len(pods.Items) != 0 {
			return fmt.Errorf("%d module-nri pods still present", len(pods.Items))
		}
		return nil
	})

	ns := namespace(t, c, "e2e-nri-closed")
	p := shellPod(ns, "needs-plugin", "docker.io/library/busybox:1.37", "nccl-2.29.2", "true")
	waitFor(t, 30*time.Second, func() error { return c.Create(ctx, p) })
	t.Cleanup(func() { _ = c.Delete(ctx, p) })
	waitContainerError(t, c, p, `required plugin "modules" not present`)

	plain := shellPod(ns, "plain", "docker.io/library/busybox:1.37", "", "true")
	delete(plain.Annotations, v1.AnnotationLoad)
	runPodSpec(t, c, plain)
}

func TestNRIEphemeralContainer(t *testing.T) {
	c := newClient(t)
	_ = ncclImage(t, c)
	ns := namespace(t, c, "e2e-nri-ephemeral")
	p := shellPod(ns, "target", "docker.io/library/busybox:1.37", "nccl-2.29.2", "sleep 300")
	waitFor(t, 30*time.Second, func() error { return c.Create(ctx, p.DeepCopy()) })
	t.Cleanup(func() { _ = c.Delete(ctx, p) })
	waitFor(t, 2*time.Minute, func() error {
		if err := c.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if p.Status.Phase != corev1.PodRunning {
			return fmt.Errorf("pod phase = %s", p.Status.Phase)
		}
		return nil
	})
	p.Spec.EphemeralContainers = []corev1.EphemeralContainer{{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:    "debug",
			Image:   "docker.io/library/busybox:1.37",
			Command: []string{"sh", "-ec", `test -r /opt/modules/nccl/2.29.2/lib/libnccl.so.2 && case "$LD_LIBRARY_PATH" in */opt/modules/nccl/2.29.2/lib*) ;; *) exit 1;; esac && test "$ISAMBARD_MODULES" = nccl-2.29.2`},
		},
	}}
	if err := c.SubResource("ephemeralcontainers").Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Minute, func() error {
		if err := c.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if len(p.Status.EphemeralContainerStatuses) == 0 || p.Status.EphemeralContainerStatuses[0].State.Terminated == nil {
			return fmt.Errorf("ephemeral status = %+v", p.Status.EphemeralContainerStatuses)
		}
		if code := p.Status.EphemeralContainerStatuses[0].State.Terminated.ExitCode; code != 0 {
			t.Fatalf("ephemeral container exit code = %d: %+v", code, p.Status.EphemeralContainerStatuses[0].State.Terminated)
		}
		return nil
	})
}
