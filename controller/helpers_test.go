package controller

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
)

const testCluster = "test-cluster"

func newTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.GrafanaAlertRule{}, &v1alpha1.GrafanaDashboard{}, &v1alpha1.GrafanaSLO{}).
		Build()
}

type reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}

func reconcileOnce(t *testing.T, r reconciler, obj client.Object) (ctrl.Result, error) {
	t.Helper()
	return r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
}

// mustReconcile reconciles and fails the test on error.
func mustReconcile(t *testing.T, r reconciler, obj client.Object) ctrl.Result {
	t.Helper()
	res, err := reconcileOnce(t, r, obj)
	if err != nil {
		t.Fatalf("reconcile returned error: %v", err)
	}
	return res
}

// refresh reloads obj from the client.
func refresh(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj); err != nil {
		t.Fatalf("get %s: %v", obj.GetName(), err)
	}
}

// deleteAndReconcile deletes obj and runs the reconcile that handles the
// finalizer, then checks that the CR is gone.
func deleteAndReconcile(t *testing.T, c client.Client, r reconciler, obj client.Object) {
	t.Helper()
	ctx := context.Background()
	if err := c.Delete(ctx, obj); err != nil {
		t.Fatalf("delete: %v", err)
	}
	mustReconcile(t, r, obj)
	err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("CR still exists after its finalizer ran (err=%v, finalizers=%v)", err, obj.GetFinalizers())
	}
}

func hasFinalizer(obj client.Object) bool {
	return controllerutil.ContainsFinalizer(obj, finalizerName)
}
