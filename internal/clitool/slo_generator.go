package clitool

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
)

func GenerateSLOYAML() {
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("🛠️  Generating a new Grafana SLO YAML...")

	name := prompt(reader, "🔤 SLO name", "")
	title := prompt(reader, "📝 Title", "")
	description := prompt(reader, "🗒️  Description", "")
	target := prompt(reader, "🎯 Target percentage (e.g., 99.9)", "99.9")

	// Get time window with validation
	var timeWindow string
	for {
		timeWindow = prompt(reader, "⏱️  Time window (7d to 32d, e.g., 30d)", "30d")
		days := parseTimeWindow(timeWindow)
		if days >= 7 && days <= 32 {
			break
		}
		fmt.Println("❌ Time window must be between 7 and 32 days")
	}

	datasourceUID := prompt(reader, "🔌 Datasource UID", "grafanacloud-prom")

	// Get good metric
	fmt.Println("\n📊 Good Metric (successful requests)")
	goodMetric := prompt(reader, "🔍 Enter Prometheus query for good requests", "")

	// Get total metric
	fmt.Println("\n📊 Total Metric (all requests)")
	totalMetric := prompt(reader, "🔍 Enter Prometheus query for total requests", "")

	// Get labels
	fmt.Println("\n🏷️  Labels")
	teamName := prompt(reader, "👥 Team name", "")
	serviceName := prompt(reader, "🔧 Service name", "")
	app := prompt(reader, "📱 App name", "")
	environment := prompt(reader, "🌍 Environment", "prod")

	// Ask about burn rate alerts
	enableBurnRate := askYesNo(reader, "🔥 Enable burn rate alerts?")
	var burnRateRules []v1alpha1.BurnRateRule
	if enableBurnRate {
		fmt.Println("\n⚡ Burn Rate Rules")
		fastBurnWindow := prompt(reader, "⏱️  Fast burn window (e.g., 1h)", "1h")
		fastBurnThreshold := prompt(reader, "📊 Fast burn threshold (e.g., 10)", "10")
		slowBurnWindow := prompt(reader, "⏱️  Slow burn window (e.g., 6h)", "6h")
		slowBurnThreshold := prompt(reader, "📊 Slow burn threshold (e.g., 2)", "2")

		burnRateRules = []v1alpha1.BurnRateRule{
			{
				ShortWindow: fastBurnWindow,
				LongWindow:  "24h",
				Threshold:   parseFloat(fastBurnThreshold),
			},
			{
				ShortWindow: slowBurnWindow,
				LongWindow:  "24h",
				Threshold:   parseFloat(slowBurnThreshold),
			},
		}
	}

	// Construct labels
	labels := map[string]string{
		"team_name":    teamName,
		"service_name": serviceName,
		"app":          app,
		"environment":  environment,
	}

	// Construct SLO spec
	spec := v1alpha1.GrafanaSLOSpec{
		Title:       title,
		Description: description,
		Target:      parseFloat(target),
		TimeWindow:  timeWindow,
		Labels:      labels,
		Indicator: v1alpha1.GrafanaSLOIndicator{
			Type:   "ratio",
			Source: datasourceUID,
			Params: map[string]string{
				"good":  goodMetric,
				"total": totalMetric,
			},
		},
	}

	if enableBurnRate {
		spec.Alert = &v1alpha1.SLOAlertConfig{
			Enabled:       true,
			BurnRateRules: burnRateRules,
		}
	}

	// Construct CR
	safeName := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	cr := v1alpha1.GrafanaSLO{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "monitoring.grafana-operator.io/v1alpha1",
			Kind:       "GrafanaSLO",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      safeName,
			Namespace: "default",
		},
		Spec: spec,
	}

	yamlBytes, err := yaml.Marshal(cr)
	if err != nil {
		fmt.Printf("❌ Failed to marshal YAML: %v\n", err)
		return
	}

	fileName := fmt.Sprintf("%s-slo.yaml", safeName)
	if err := os.WriteFile(fileName, yamlBytes, 0644); err != nil {
		fmt.Printf("❌ Failed to write file: %v\n", err)
		return
	}

	fmt.Printf("✅ SLO YAML written to %s\n", fileName)
}

func parseFloat(s string) float64 {
	var f float64
	_, err := fmt.Sscanf(s, "%f", &f)
	if err != nil {
		// If parsing fails, return 0
		return 0
	}
	return f
}

func parseTimeWindow(window string) int {
	// Remove any non-numeric characters except 'd'
	days := strings.TrimSuffix(window, "d")
	days = strings.TrimSuffix(days, "D")
	num, err := strconv.Atoi(days)
	if err != nil {
		return 0
	}
	return num
}
