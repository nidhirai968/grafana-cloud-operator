package clitool

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
)

func prompt(reader *bufio.Reader, label string, defaultVal string) string {
	fmt.Printf("%s%s: ", label, optionalDefault(defaultVal))
	input, _ := reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if input == "" {
		return defaultVal
	}
	return input
}

func optionalDefault(defaultVal string) string {
	if defaultVal != "" {
		return fmt.Sprintf(" (default: %s)", defaultVal)
	}
	return ""
}

func askYesNo(reader *bufio.Reader, question string) bool {
	for {
		fmt.Printf("%s (y/n): ", question)
		input, _ := reader.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(input)) {
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
	}
}

func GenerateAlertYAML() {
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("🛠️  Generating a new Grafana Alert YAML...")

	name := prompt(reader, "🔤 Alert name", "")
	folder := prompt(reader, "📂 Folder name", "")
	title := prompt(reader, "📝 Title", "")
	summary := prompt(reader, "🗒️  Alert description or runbook URL", "Auto-generated alert via CLI")
	datasourceUID := prompt(reader, "🔌 Datasource UID", "grafanacloud-logs")

	addB := askYesNo(reader, "➕ Add Step B?")
	addC := askYesNo(reader, "➕ Add Step C?")

	useContactPoint := askYesNo(reader, "📣 Use contact point instead of notification policy?")
	receiverName := prompt(reader, "🔔 Enter name of contact point or notification policy", "")

	exprA := prompt(reader, "🔍 Step A - enter expr (e.g., count_over_time({...}[5m]))", "")
	exprB := ""
	if addB {
		exprB = prompt(reader, "🔍 Step B - enter expr", "")
	}

	// Step A block
	stepA := map[string]any{
		"refId":             "A",
		"queryType":         "instant",
		"relativeTimeRange": map[string]int{"from": 300, "to": 0},
		"datasourceUid":     datasourceUID,
		"model": map[string]any{
			"refId":         "A",
			"queryType":     "instant",
			"expr":          exprA,
			"editorMode":    "code",
			"direction":     "backward",
			"intervalMs":    1000,
			"maxDataPoints": 43200,
			"datasource": map[string]any{
				"uid":  datasourceUID,
				"type": "loki",
			},
		},
	}

	data := []apiextv1.JSON{mustJSON(stepA)}

	// Step B block
	if addB {
		stepB := map[string]any{
			"refId":             "B",
			"queryType":         "instant",
			"relativeTimeRange": map[string]int{"from": 300, "to": 0},
			"datasourceUid":     datasourceUID,
			"model": map[string]any{
				"refId":         "B",
				"queryType":     "instant",
				"expr":          exprB,
				"editorMode":    "code",
				"direction":     "backward",
				"intervalMs":    1000,
				"maxDataPoints": 43200,
				"datasource": map[string]any{
					"uid":  datasourceUID,
					"type": "loki",
				},
			},
		}
		data = append(data, mustJSON(stepB))
	}

	// Step C (classic_conditions block)
	if addC {
		conditions := []map[string]any{
			{
				"type": "query",
				"evaluator": map[string]any{
					"type":   "gt",
					"params": []int{2},
				},
				"operator": map[string]any{
					"type": "and",
				},
				"query": map[string]any{
					"params": []string{"A"},
				},
				"reducer": map[string]any{
					"type": "last",
				},
			},
		}

		if addB {
			conditions = append(conditions, map[string]any{
				"type": "query",
				"evaluator": map[string]any{
					"type":   "gt",
					"params": []int{3},
				},
				"operator": map[string]any{
					"type": "or",
				},
				"query": map[string]any{
					"params": []string{"B"},
				},
				"reducer": map[string]any{
					"type": "last",
				},
			})
		}

		stepC := map[string]any{
			"refId":             "C",
			"queryType":         "instant",
			"relativeTimeRange": map[string]int{"from": 300, "to": 0},
			"datasourceUid":     "__expr__",
			"model": map[string]any{
				"refId":         "C",
				"type":          "classic_conditions",
				"expression":    "",
				"intervalMs":    1000,
				"maxDataPoints": 43200,
				"conditions":    conditions,
				"datasource": map[string]any{
					"uid":  "__expr__",
					"type": "__expr__",
				},
			},
		}
		data = append(data, mustJSON(stepC))
	}

	// The condition must name a query that exists: C when the threshold step
	// was added, otherwise the last query.
	condition := "A"
	switch {
	case addC:
		condition = "C"
	case addB:
		condition = "B"
	}

	// Final spec
	spec := v1alpha1.GrafanaAlertRuleSpec{
		Title:         title,
		Folder:        folder,
		Condition:     condition,
		DatasourceUID: datasourceUID,
		Interval:      "1m",
		For:           "5m",
		NoDataState:   "OK",
		ExecErrState:  "Error",
		Data:          data,
		Labels: map[string]string{
			"team": "sre",
		},
		Annotations: map[string]string{
			"summary": summary,
		},
	}

	if useContactPoint && receiverName != "" {
		spec.NotificationSettings = &v1alpha1.NotificationSettings{
			Receiver: receiverName,
		}
	} else if receiverName != "" {
		spec.Labels["notificationpolicy"] = receiverName
	}

	// Construct CR
	safeName := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	cr := v1alpha1.GrafanaAlertRule{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "monitoring.grafana-operator.io/v1alpha1",
			Kind:       "GrafanaAlertRule",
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

	fileName := fmt.Sprintf("%s-alert.yaml", safeName)
	if err := os.WriteFile(fileName, yamlBytes, 0644); err != nil {
		fmt.Printf("❌ Failed to write file: %v\n", err)
		return
	}

	fmt.Printf("✅ Alert YAML written to %s\n", fileName)
}

func mustJSON(m map[string]any) apiextv1.JSON {
	b, _ := json.Marshal(m)
	return apiextv1.JSON{Raw: b}
}
