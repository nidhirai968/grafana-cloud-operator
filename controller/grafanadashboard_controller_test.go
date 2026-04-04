package controller_test

import (
	"context"
	"testing"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime" // ✅ needed for ctrl.Request
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGrafanaDashboardReconcile(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("❌ Failed to register scheme: %v", err)
	}

	dashboard := &v1alpha1.GrafanaDashboard{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dashboard",
			Namespace: "default",
		},
		Spec: v1alpha1.GrafanaDashboardSpec{
			Title:  "Test Dashboard",
			Folder: "Test Folder",
			Json:   `{"title": "Test Dashboard", "panels": []}`,
			Labels: map[string]string{"env": "ci"},
			DryRun: true,
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(dashboard).
		Build()

	reconciler := &controller.GrafanaDashboardReconciler{
		Client: fakeClient,
		Scheme: scheme,
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(dashboard),
	})
	if err != nil {
		t.Fatalf("❌ Reconcile failed: %v", err)
	}
}
