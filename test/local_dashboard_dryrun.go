package test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	ctrl "sigs.k8s.io/controller-runtime"
)

func RunDashboardDryRunFromFile(filePath string, scheme *runtime.Scheme) {
	log := ctrl.Log.WithName("dashboard-dry-run").WithValues("file", filePath)
	log.Info("🔍 Loading dashboard YAML")

	if err := v1alpha1.AddToScheme(scheme); err != nil {
		log.Error(err, "❌ Failed to register scheme")
		os.Exit(1)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		log.Error(err, "❌ Failed to read file")
		os.Exit(1)
	}

	var dashboard v1alpha1.GrafanaDashboard
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	if err := decoder.Decode(&dashboard); err != nil {
		log.Error(err, "❌ Failed to decode YAML")
		os.Exit(1)
	}

	log.Info("📦 Loaded dashboard", "name", dashboard.Name, "dryRun", dashboard.Spec.DryRun)

	rendered := renderGrafanaDashboardJSON(&dashboard)
	out, err := json.MarshalIndent(rendered, "", "  ")
	if err != nil {
		log.Error(err, "❌ Failed to marshal dashboard JSON")
		os.Exit(1)
	}

	fmt.Println("🧪 Rendered Grafana Dashboard JSON:")
	fmt.Println(string(out))
}

func renderGrafanaDashboardJSON(dashboard *v1alpha1.GrafanaDashboard) map[string]any {
	return map[string]any{
		"title":  dashboard.Spec.Title,
		"folder": dashboard.Spec.Folder,
		"labels": dashboard.Spec.Labels,
		"json":   json.RawMessage(dashboard.Spec.Json),
	}
}
