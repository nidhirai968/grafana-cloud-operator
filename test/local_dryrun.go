package test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func RunDryRunFromFile(filePath string, scheme *runtime.Scheme) {
	log := ctrl.Log.WithName("dry-run").WithValues("file", filePath)
	log.Info("🔍 Loading alert YAML")

	// ✅ Register the CRD to the scheme
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		log.Error(err, "❌ Failed to register scheme")
		os.Exit(1)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		log.Error(err, "❌ Failed to read file")
		os.Exit(1)
	}

	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)

	var alert v1alpha1.GrafanaAlertRule
	if err := decoder.Decode(&alert); err != nil {
		log.Error(err, "❌ Failed to decode YAML")
		os.Exit(1)
	}

	log.Info("📦 Loaded alert", "name", alert.Name, "dryRun", alert.Spec.DryRun)

	// ✅ Build fake client
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(&alert).
		Build()

	r := &controller.GrafanaAlertRuleReconciler{
		Client: fakeClient,
		Scheme: scheme,
	}

	// ✅ Reconcile using ObjectKey
	_, err = r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(&alert),
	})
	if err != nil {
		log.Error(err, "❌ Reconcile failed")
		os.Exit(1)
	}

	log.Info("✅ Dry run successful")

	// ✅ Render Grafana-compatible JSON
	rendered := renderGrafanaJSON(&alert)
	out, err := json.MarshalIndent(rendered, "", "  ")
	if err != nil {
		log.Error(err, "❌ Failed to marshal rendered Grafana alert")
		os.Exit(1)
	}

	fmt.Println("🧪 Rendered Grafana Alert JSON:")
	fmt.Println(string(out))
}

// renderGrafanaJSON simulates the alert rule as it might be posted to Grafana's API.
func renderGrafanaJSON(alert *v1alpha1.GrafanaAlertRule) map[string]any {
	output := map[string]any{
		"title":         alert.Spec.Title,
		"condition":     alert.Spec.Condition,
		"datasourceUid": alert.Spec.DatasourceUID,
		"data":          alert.Spec.Data,
		"for":           alert.Spec.For,
		"folder":        alert.Spec.Folder,
		"labels":        alert.Spec.Labels,
		"annotations":   alert.Spec.Annotations,
	}

	ns := alert.Spec.NotificationSettings

	if ns.PolicyName != "" {
		if output["labels"] == nil {
			output["labels"] = map[string]string{}
		}
		output["labels"].(map[string]string)["notificationpolicy"] = ns.PolicyName
	}

	if ns.Receiver != "" {
		output["notification_settings"] = map[string]string{
			"receiver": ns.Receiver,
		}
	}

	return output
}
