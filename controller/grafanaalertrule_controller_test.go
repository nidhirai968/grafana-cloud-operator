package controller_test

import (
	"context"
	"testing"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"

	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGrafanaAlertRuleReconcile(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)

	alert := &v1alpha1.GrafanaAlertRule{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-alert",
			Namespace: "default",
		},
		Spec: v1alpha1.GrafanaAlertRuleSpec{
			Title:         "Test Alert",
			Folder:        "My Folder",
			Group:         "my-group",
			Condition:     "C",
			DatasourceUID: "grafanacloud-prom",
			Interval:      "1m",
			NoDataState:   "OK",
			ExecErrState:  "Error",
			For:           "5m",
			Annotations: map[string]string{
				"summary": "Test alert summary",
			},
			Labels: map[string]string{
				"team": "sre",
			},
			DryRun: true,
			Data: []apiv1.JSON{
				{Raw: []byte(`{"refId":"A","datasourceUid":"prom","model":{"expr":"up"}}`)},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(alert).Build()

	reconciler := &controller.GrafanaAlertRuleReconciler{
		Client: fakeClient,
		Scheme: scheme,
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKey{
			Name:      alert.Name,
			Namespace: alert.Namespace,
		},
	})

	if err != nil {
		t.Fatalf("Reconcile failed: %v", err)
	}
}
