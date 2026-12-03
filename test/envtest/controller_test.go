package integration

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
)

func TestControllerResolvesChain(t *testing.T) {
	a, b, c := newFamily("chain-a"), newFamily("chain-b"), newFamily("chain-c")
	create(t, imageModule(c, "1"))
	create(t, imageModule(b, "1", withDeps(c+"-1")))
	create(t, imageModule(a, "1", withDeps(b+"-1")))
	m := waitResolved(t, a+"-1")
	if want := []string{c + "-1", b + "-1", a + "-1"}; !reflect.DeepEqual(m.Status.Resolved.Modules, want) {
		t.Errorf("modules = %v, want %v", m.Status.Resolved.Modules, want)
	}
	if v := m.Status.Resolved.Annotations[v1.AnnotationResolvedPrefix+a]; !strings.Contains(v, ";rank=30;") {
		t.Errorf("annotation %q, want rank=30", v)
	}
	waitCondition(t, a+"-1", v1.ConditionConflictFree, metav1.ConditionTrue, "NoConflicts")
}

func TestControllerLateDependency(t *testing.T) {
	a, dep := newFamily("late"), newFamily("late-dep")
	am := imageModule(a, "1", withDeps(dep+"-1"))
	if err := k8s.Create(ctx, am); err != nil {
		t.Fatal(err)
	}
	dm := imageModule(dep, "1")
	if err := k8s.Create(ctx, dm); err != nil {
		t.Fatal(err)
	}
	// Delete parent before dependency so module-in-use allows cleanup.
	t.Cleanup(func() {
		_ = k8s.Delete(ctx, am)
		_ = k8s.Delete(ctx, dm)
	})
	_ = am
	waitResolved(t, a+"-1")
}

func TestControllerLateDependencyInitiallyMissing(t *testing.T) {
	a, dep := newFamily("latemiss"), newFamily("latemiss-dep")
	am := imageModule(a, "1", withDeps(dep+"-1"))
	if err := k8s.Create(ctx, am); err != nil {
		t.Fatal(err)
	}
	dm := imageModule(dep, "1")
	t.Cleanup(func() {
		_ = k8s.Delete(ctx, am)
		_ = k8s.Delete(ctx, dm)
	})
	m := waitCondition(t, a+"-1", v1.ConditionResolved, metav1.ConditionFalse, "DependencyNotFound")
	if m.Status.Resolved != nil {
		t.Error("unresolved module must have no status.resolved")
	}
	waitCondition(t, a+"-1", v1.ConditionConflictFree, metav1.ConditionUnknown, "NotEvaluated")
	if err := k8s.Create(ctx, dm); err != nil {
		t.Fatal(err)
	}
	waitResolved(t, a+"-1")
}

func TestControllerDeletedUnresolvedDependency(t *testing.T) {
	a, b, c := newFamily("del-a"), newFamily("del-b"), newFamily("del-c")
	bm := imageModule(b, "1", withDeps(c+"-1"))
	create(t, bm)
	create(t, imageModule(a, "1", withDeps(b+"-1")))
	waitCondition(t, a+"-1", v1.ConditionResolved, metav1.ConditionFalse, "DependencyNotFound")
	// b-1 is unresolved, so module-in-use permits deleting it; a-1 updates its missing dependency.
	if err := k8s.Delete(ctx, bm); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() error {
		cur := &v1.Module{}
		if err := k8s.Get(ctx, client.ObjectKey{Name: a + "-1"}, cur); err != nil {
			return err
		}
		cond := findCond(cur, v1.ConditionResolved)
		if !strings.Contains(cond.Message, `"`+b+`-1"`) {
			return fmt.Errorf("message = %q, want missing %s-1", cond.Message, b)
		}
		return nil
	})
}

func TestModuleDeleteBlockedWhenInUse(t *testing.T) {
	dep, parent := newFamily("inuse-dep"), newFamily("inuse-top")
	dm := imageModule(dep, "1")
	pm := imageModule(parent, "1", withDeps(dep+"-1"))
	create(t, dm)
	create(t, pm)
	waitResolved(t, parent+"-1")

	eventually(t, 10*time.Second, func() error {
		err := k8s.Delete(ctx, dm.DeepCopy())
		if err == nil {
			return fmt.Errorf("deleting dependency while parent resolved was allowed")
		}
		if !strings.Contains(err.Error(), "cannot delete module") {
			return err
		}
		return nil
	})

	if err := k8s.Delete(ctx, pm.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() error {
		return client.IgnoreNotFound(k8s.Delete(ctx, dm.DeepCopy()))
	})

	// Unresolved cycle members can still be deleted without deadlocking.
	ca, cb := newFamily("delcyc-a"), newFamily("delcyc-b")
	ma := imageModule(ca, "1", withDeps(cb+"-1"))
	mb := imageModule(cb, "1", withDeps(ca+"-1"))
	create(t, ma)
	create(t, mb)
	waitCondition(t, ca+"-1", v1.ConditionResolved, metav1.ConditionFalse, "DependencyCycle")
	if err := k8s.Delete(ctx, ma.DeepCopy()); err != nil {
		t.Fatalf("delete cycle member a: %v", err)
	}
	if err := k8s.Delete(ctx, mb.DeepCopy()); err != nil {
		t.Fatalf("delete cycle member b: %v", err)
	}
}

func TestControllerCycle(t *testing.T) {
	a, b := newFamily("cyc-a"), newFamily("cyc-b")
	create(t, imageModule(a, "1", withDeps(b+"-1")))
	create(t, imageModule(b, "1", withDeps(a+"-1")))
	m := waitCondition(t, a+"-1", v1.ConditionResolved, metav1.ConditionFalse, "DependencyCycle")
	c := findCond(m, v1.ConditionResolved)
	if !strings.Contains(c.Message, "dependency cycle") {
		t.Errorf("message %q", c.Message)
	}
}

func TestControllerConflicts(t *testing.T) {
	fam := newFamily("cf")
	create(t, imageModule(fam, "1"))
	create(t, imageModule(fam, "2"))
	both := newFamily("cf-both")
	create(t, imageModule(both, "1", withDeps(fam+"-1", fam+"-2")))
	waitCondition(t, both+"-1", v1.ConditionResolved, metav1.ConditionFalse, "Conflict")
	m := waitCondition(t, both+"-1", v1.ConditionConflictFree, metav1.ConditionFalse, "FamilyConflict")
	if msg := findCond(m, v1.ConditionConflictFree).Message; !strings.Contains(msg, fam) {
		t.Errorf("message %q does not name family %s", msg, fam)
	}

	p, q, top := newFamily("ec-p"), newFamily("ec-q"), newFamily("ec-top")
	create(t, imageModule(p, "1", withEnv("NCCL_ALGO", "ring")))
	create(t, imageModule(q, "1", withEnv("NCCL_ALGO", "tree")))
	create(t, imageModule(top, "1", withDeps(p+"-1", q+"-1")))
	m = waitCondition(t, top+"-1", v1.ConditionConflictFree, metav1.ConditionFalse, "EnvConflict")
	if msg := findCond(m, v1.ConditionConflictFree).Message; !strings.Contains(msg, "NCCL_ALGO") {
		t.Errorf("message %q does not name the variable", msg)
	}
}

func findCond(m *v1.Module, typ string) *metav1.Condition {
	for i := range m.Status.Conditions {
		if m.Status.Conditions[i].Type == typ {
			return &m.Status.Conditions[i]
		}
	}
	return &metav1.Condition{}
}
