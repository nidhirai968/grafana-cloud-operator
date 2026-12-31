package controller

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

func simpleAlert() *v1alpha1.GrafanaAlertRule {
	return &v1alpha1.GrafanaAlertRule{
		ObjectMeta: metav1.ObjectMeta{Name: "high-error-rate", Namespace: "default"},
		Spec: v1alpha1.GrafanaAlertRuleSpec{
			Title:         "High Error Rate",
			Folder:        "my-service",
			DatasourceUID: "grafanacloud-prom",
			Query:         `sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m]))`,
			Threshold:     &v1alpha1.AlertThreshold{Op: "gt", Value: 0.05},
		},
	}
}

// asJSON normalises a payload so maps built in Go compare equal to the same
// data decoded from YAML.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The simple form must send Grafana exactly what the same alert written by
// hand in the full form sends (testdata/full-form-alert.yaml).
func TestSimpleAlertMatchesHandWrittenSample(t *testing.T) {
	raw, err := os.ReadFile("testdata/full-form-alert.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var full v1alpha1.GrafanaAlertRule
	if err := yaml.Unmarshal(raw, &full); err != nil {
		t.Fatal(err)
	}
	simple := simpleAlert()
	simple.ObjectMeta = full.ObjectMeta // the rule UID comes from namespace and name
	simple.Spec.Labels, simple.Spec.Annotations = full.Spec.Labels, full.Spec.Annotations

	want, _, err := BuildAlertRulePayload(&full, "folder", testCluster)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := BuildAlertRulePayload(simple, "folder", testCluster)
	if err != nil {
		t.Fatal(err)
	}
	if w, g := asJSON(t, want), asJSON(t, got); !reflect.DeepEqual(w, g) {
		wb, _ := json.MarshalIndent(w, "", "  ")
		gb, _ := json.MarshalIndent(g, "", "  ")
		t.Errorf("simple form differs from the hand-written sample\nwant: %s\ngot:  %s", wb, gb)
	}
}

func TestSimpleAlertOptions(t *testing.T) {
	a := simpleAlert()
	a.Spec.Threshold = &v1alpha1.AlertThreshold{Op: "lt", Value: 1}
	a.Spec.Reducer = "mean"
	a.Spec.QueryRange = "30m"
	p, _, err := BuildAlertRulePayload(a, "folder", testCluster)
	if err != nil {
		t.Fatal(err)
	}
	data := asJSON(t, p["data"]).([]any)
	if r := data[0].(map[string]any)["relativeTimeRange"].(map[string]any)["from"]; r != 1800.0 {
		t.Errorf("queryRange 30m sent as from=%v, want 1800", r)
	}
	if r := data[1].(map[string]any)["model"].(map[string]any)["reducer"]; r != "mean" {
		t.Errorf("reducer = %v, want mean", r)
	}
	ev := data[2].(map[string]any)["model"].(map[string]any)["conditions"].([]any)[0].(map[string]any)["evaluator"].(map[string]any)
	if ev["type"] != "lt" || !reflect.DeepEqual(ev["params"], []any{1.0}) {
		t.Errorf("threshold evaluator = %v, want lt [1]", ev)
	}
	if p["condition"] != "C" {
		t.Errorf("condition = %v, want C", p["condition"])
	}
}

func TestAlertDefaults(t *testing.T) {
	p, interval, err := BuildAlertRulePayload(simpleAlert(), "folder", testCluster)
	if err != nil {
		t.Fatal(err)
	}
	if p["for"] != "5m" || p["noDataState"] != "NoData" || p["execErrState"] != "Error" || interval != 60 {
		t.Errorf("unexpected defaults: for=%v noDataState=%v execErrState=%v interval=%d", p["for"], p["noDataState"], p["execErrState"], interval)
	}
	// Defaults never replace values the user set.
	a := simpleAlert()
	a.Spec.For, a.Spec.NoDataState, a.Spec.ExecErrState, a.Spec.Interval = "15m", "Alerting", "OK", "5m"
	p, interval, err = BuildAlertRulePayload(a, "folder", testCluster)
	if err != nil {
		t.Fatal(err)
	}
	if p["for"] != "15m" || p["noDataState"] != "Alerting" || p["execErrState"] != "OK" || interval != 300 {
		t.Errorf("user values overridden: for=%v noDataState=%v execErrState=%v interval=%d", p["for"], p["noDataState"], p["execErrState"], interval)
	}
}

func TestAlertValidationOfBothForms(t *testing.T) {
	data := []apiv1.JSON{{Raw: []byte(`{"refId":"A"}`)}}
	cases := map[string]struct {
		edit    func(s *v1alpha1.GrafanaAlertRuleSpec)
		wantErr string
	}{
		"simple form is valid":        {func(s *v1alpha1.GrafanaAlertRuleSpec) {}, ""},
		"neither form":                {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Query, s.Threshold = "", nil }, "set either"},
		"both forms":                  {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Data = data }, "cannot both be set"},
		"query without threshold":     {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Threshold = nil }, "threshold is required"},
		"bad op":                      {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Threshold.Op = "gte" }, "must be gt"},
		"no datasource":               {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.DatasourceUID = " " }, "datasourceUid is required"},
		"condition with query":        {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Condition = "C" }, "set automatically"},
		"bad reducer":                 {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Reducer = "median" }, "spec.reducer"},
		"sum reducer":                 {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Reducer = "sum" }, "sum is not supported"},
		"bad queryRange":              {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.QueryRange = "1d" }, "spec.queryRange"},
		"threshold without query":     {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Query, s.Data, s.Condition = "", data, "A" }, "need spec.query"},
		"full form is valid":          {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Query, s.Threshold, s.Data, s.Condition = "", nil, data, "A" }, ""},
		"full form without condition": {func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Query, s.Threshold, s.Data = "", nil, data }, "does not match"},
	}
	for name, tc := range cases {
		a := simpleAlert()
		tc.edit(&a.Spec)
		err := ValidateAlertRule(&a.Spec)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error: %v", name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: error = %v, want one containing %q", name, err, tc.wantErr)
		case err != nil && grafanautil.IsRetryable(err):
			t.Errorf("%s: validation error would be retried: %v", name, err)
		}
	}
}

func TestSimpleAlertSyncsToGrafana(t *testing.T) {
	g := newFakeGrafana(t)
	a := simpleAlert()
	c := newTestClient(t, a)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, a)

	rule, ok := g.alerts[grafanautil.GenerateStableUID(a.Namespace, a.Name)]
	if !ok {
		t.Fatalf("rule not created; calls: %v", g.calls)
	}
	if rule["condition"] != "C" || len(rule["data"].([]any)) != 3 {
		t.Errorf("unexpected rule sent: condition=%v data=%v", rule["condition"], rule["data"])
	}
	refresh(t, c, a)
	if !a.Status.Synced || a.Status.Message != "Synced to Grafana" {
		t.Errorf("unexpected status: %+v", a.Status)
	}
}

func TestAlertWarnsAboutIgnoredPolicyName(t *testing.T) {
	g := newFakeGrafana(t)
	a := simpleAlert()
	a.Spec.NotificationSettings = &v1alpha1.NotificationSettings{PolicyName: "team-a"}
	c := newTestClient(t, a)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, a)
	refresh(t, c, a)
	if !a.Status.Synced || !strings.Contains(a.Status.Message, `policyName "team-a" is ignored`) {
		t.Errorf("status does not warn about policyName: %+v", a.Status)
	}

	// Removing it changes nothing Grafana sees, but clears the warning.
	a.Spec.NotificationSettings = nil
	if err := c.Update(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	g.resetCalls()
	mustReconcile(t, r, a)
	if g.count("PUT "+alertRulesPath) != 0 {
		t.Errorf("unchanged rule re-uploaded; calls: %v", g.calls)
	}
	refresh(t, c, a)
	if a.Status.Message != "Synced to Grafana" {
		t.Errorf("warning not cleared: %q", a.Status.Message)
	}
}
