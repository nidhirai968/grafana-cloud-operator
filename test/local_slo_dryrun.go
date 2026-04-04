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

func RunSLODryRunFromFile(filePath string, scheme *runtime.Scheme) {
	log := ctrl.Log.WithName("slo-dry-run").WithValues("file", filePath)
	log.Info("🔍 Loading SLO YAML")

	if err := v1alpha1.AddToScheme(scheme); err != nil {
		log.Error(err, "❌ Failed to register scheme")
		os.Exit(1)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		log.Error(err, "❌ Failed to read file")
		os.Exit(1)
	}

	var slo v1alpha1.GrafanaSLO
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	if err := decoder.Decode(&slo); err != nil {
		log.Error(err, "❌ Failed to decode YAML")
		os.Exit(1)
	}

	log.Info("📦 Loaded SLO", "name", slo.Name, "dryRun", slo.Spec.DryRun)

	rendered := renderGrafanaSLOJSON(&slo)
	out, err := json.MarshalIndent(rendered, "", "  ")
	if err != nil {
		log.Error(err, "❌ Failed to marshal SLO JSON")
		os.Exit(1)
	}

	fmt.Println("🧪 Rendered Grafana SLO JSON:")
	fmt.Println(string(out))
}

func renderGrafanaSLOJSON(slo *v1alpha1.GrafanaSLO) map[string]any {
	return map[string]any{
		"title":       slo.Spec.Title,
		"description": slo.Spec.Description,
		"target":      slo.Spec.Target,
		"timeWindow":  slo.Spec.TimeWindow,
		"labels":      slo.Spec.Labels,
		"grouping":    slo.Spec.Grouping,
		"indicator": map[string]any{
			"type":   slo.Spec.Indicator.Type,
			"source": slo.Spec.Indicator.Source,
			"params": slo.Spec.Indicator.Params,
		},
		"alert": map[string]any{
			"enabled":       slo.Spec.Alert.Enabled,
			"burnRateRules": slo.Spec.Alert.BurnRateRules,
			"disableAlert":  slo.Spec.DisableAlert,
			"dryRun":        slo.Spec.DryRun,
		},
	}
}
