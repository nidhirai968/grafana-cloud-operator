// Package dryrun renders CRs into the exact payloads the operator would send
// to Grafana, without making any network calls or needing a cluster.
package dryrun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"
)

// placeholderFolderUID stands in for the folder UID, which is only known
// once the folder has been looked up or created in Grafana.
const placeholderFolderUID = "<resolved-at-sync-time>"

// Result is one rendered resource.
type Result struct {
	Kind    string         `json:"kind"`
	Name    string         `json:"name"`
	Payload map[string]any `json:"payload"`
	// Warnings are problems that do not stop the sync, such as a
	// dashboard's spec.title being overridden by the title in spec.json.
	Warnings []string `json:"warnings,omitempty"`
}

// RunFile renders every resource in a YAML file (several documents separated
// by "---" are allowed) and writes the payloads to out as JSON.
func RunFile(path string, out io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	results, err := Render(data, clusterID())
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(results)
}

// Render renders every resource in data. It never contacts Grafana.
func Render(data []byte, clusterID string) ([]Result, error) {
	var results []Result
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for i := 0; ; i++ {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("document %d: %w", i+1, err)
		}
		if len(bytes.TrimSpace(raw)) == 0 || string(raw) == "null" {
			continue
		}
		r, err := renderOne(raw, clusterID)
		if err != nil {
			return nil, fmt.Errorf("document %d: %w", i+1, err)
		}
		results = append(results, r)
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no resources found")
	}
	return results, nil
}

func renderOne(raw []byte, clusterID string) (Result, error) {
	var meta struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return Result{}, err
	}
	if err := validateAgainstCRD(meta.Kind, raw); err != nil {
		return Result{}, err
	}

	switch meta.Kind {
	case "GrafanaAlertRule":
		var obj v1alpha1.GrafanaAlertRule
		if err := json.Unmarshal(raw, &obj); err != nil {
			return Result{}, err
		}
		defaultNamespace(&obj.ObjectMeta)
		payload, interval, err := controller.BuildAlertRulePayload(&obj, placeholderFolderUID, clusterID)
		if err != nil {
			return Result{}, err
		}
		payload["ruleGroupIntervalSeconds"] = interval
		return Result{Kind: meta.Kind, Name: obj.Namespace + "/" + obj.Name, Payload: payload, Warnings: controller.AlertRuleWarnings(&obj.Spec)}, nil

	case "GrafanaDashboard":
		var obj v1alpha1.GrafanaDashboard
		if err := json.Unmarshal(raw, &obj); err != nil {
			return Result{}, err
		}
		defaultNamespace(&obj.ObjectMeta)
		model, err := controller.BuildDashboardPayload(&obj, clusterID)
		if err != nil {
			return Result{}, err
		}
		payload := map[string]any{"dashboard": model, "folderUid": placeholderFolderUID, "overwrite": true}
		result := Result{Kind: meta.Kind, Name: obj.Namespace + "/" + obj.Name, Payload: payload}
		if warning := controller.DashboardTitleWarning(&obj); warning != "" {
			result.Warnings = []string{warning}
		}
		return result, nil

	case "GrafanaSLO":
		var obj v1alpha1.GrafanaSLO
		if err := json.Unmarshal(raw, &obj); err != nil {
			return Result{}, err
		}
		defaultNamespace(&obj.ObjectMeta)
		payload, err := controller.BuildSLOPayload(&obj, clusterID)
		if err != nil {
			return Result{}, err
		}
		return Result{Kind: meta.Kind, Name: obj.Namespace + "/" + obj.Name, Payload: payload}, nil

	default:
		return Result{}, fmt.Errorf("unsupported kind %q", meta.Kind)
	}
}

// defaultNamespace matches what kubectl does for a manifest with no
// namespace, so the rendered UIDs match the ones used after kubectl apply.
func defaultNamespace(m *metav1.ObjectMeta) {
	if m.Namespace == "" {
		m.Namespace = "default"
	}
}

func clusterID() string {
	if id := os.Getenv("CLUSTER_ID"); id != "" {
		return id
	}
	return "<cluster-id>"
}
