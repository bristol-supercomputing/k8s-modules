// Package controller reconciles Modules into status.resolved.
package controller

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
	"github.com/isambard-sc/k8s-modules/internal/resolve"
)

type ModuleReconciler struct {
	client.Client
}

func (r *ModuleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("module").
		For(&v1.Module{}).
		// Any create, delete or spec change can alter another module's closure;
		// status writes don't bump generation and are filtered out.
		Watches(&v1.Module{}, handler.EnqueueRequestsFromMapFunc(r.enqueueOthers),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

func (r *ModuleReconciler) enqueueOthers(ctx context.Context, obj client.Object) []reconcile.Request {
	var list v1.ModuleList
	if err := r.List(ctx, &list); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "listing modules")
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Name != obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].Name}})
		}
	}
	return reqs
}

func (r *ModuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var list v1.ModuleList
	if err := r.List(ctx, &list); err != nil {
		return ctrl.Result{}, err
	}
	catalogue := make(map[string]*v1.Module, len(list.Items))
	for i := range list.Items {
		catalogue[list.Items[i].Name] = &list.Items[i]
	}
	m, ok := catalogue[req.Name]
	if !ok {
		return ctrl.Result{}, nil
	}

	resolved, err := resolve.Resolve(m.Name, catalogue)

	desired := m.DeepCopy()
	setStatus(&desired.Status, m.Generation, resolved, err)
	if equality.Semantic.DeepEqual(m.Status, desired.Status) {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{}, r.Status().Patch(ctx, desired, client.MergeFrom(m))
}

func setStatus(st *v1.ModuleStatus, gen int64, resolved *v1.Resolved, err error) {
	res := metav1.Condition{Type: v1.ConditionResolved, ObservedGeneration: gen}
	cf := metav1.Condition{Type: v1.ConditionConflictFree, ObservedGeneration: gen,
		Status: metav1.ConditionUnknown, Reason: "NotEvaluated",
		Message: "conflicts are checked once dependencies resolve"}

	switch {
	case err == nil:
		res.Status, res.Reason = metav1.ConditionTrue, "Resolved"
		res.Message = fmt.Sprintf("resolved %d modules", len(resolved.Modules))
		cf.Status, cf.Reason, cf.Message = metav1.ConditionTrue, "NoConflicts", "no family or env conflicts"
	case errors.As(err, new(resolve.ErrDependencyNotFound)):
		res.Status, res.Reason = metav1.ConditionFalse, "DependencyNotFound"
	case errors.As(err, new(resolve.ErrDependencyCycle)):
		res.Status, res.Reason = metav1.ConditionFalse, "DependencyCycle"
	case errors.As(err, new(resolve.ErrFamilyConflict)):
		res.Status, res.Reason = metav1.ConditionFalse, "Conflict"
		cf.Status, cf.Reason, cf.Message = metav1.ConditionFalse, "FamilyConflict", err.Error()
	case errors.As(err, new(resolve.ErrEnvConflict)):
		res.Status, res.Reason = metav1.ConditionFalse, "Conflict"
		cf.Status, cf.Reason, cf.Message = metav1.ConditionFalse, "EnvConflict", err.Error()
	default:
		res.Status, res.Reason = metav1.ConditionFalse, "Error"
	}
	if err != nil {
		res.Message = err.Error()
		resolved = nil
	}
	st.Resolved = resolved
	meta.SetStatusCondition(&st.Conditions, res)
	meta.SetStatusCondition(&st.Conditions, cf)
}
