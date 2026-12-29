package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

func testSLO() *v1alpha1.GrafanaSLO {
	return &v1alpha1.GrafanaSLO{
		ObjectMeta: metav1.ObjectMeta{Name: "availability", Namespace: "payments"},
		Spec: v1alpha1.GrafanaSLOSpec{
			Title:      "Availability",
			Target:     99.9,
			TimeWindow: "30d",
			// Several labels, so random map order would show up as a changing hash.
			Labels:   map[string]string{"a": "1", "b": "2", "c": "3", "d": "4", "e": "5", "cluster": "spoofed"},
			Grouping: []string{"namespace"},
			Indicator: v1alpha1.GrafanaSLOIndicator{
				Type:   "ratio",
				Source: "grafanacloud-prom",
				Params: map[string]string{
					"good":  `sum(rate(http_requests_total{code!~"5.."}[5m]))`,
					"total": `sum(rate(http_requests_total[5m]))`,
				},
			},
			Alert: &v1alpha1.SLOAlertConfig{Enabled: true},
		},
	}
}

func sloUID() string { return grafanautil.GenerateSLOUID("payments", "availability") }

func TestSLOCreatesAndSkipsWhenUnchanged(t *testing.T) {
	g := newFakeGrafana(t)
	s := testSLO()
	c := newTestClient(t, s)
	r := &GrafanaSLOReconciler{Client: c}

	mustReconcile(t, r, s)
	if _, ok := g.slos[sloUID()]; !ok {
		t.Fatalf("SLO not created; calls: %v", g.calls)
	}

	for i := 0; i < 5; i++ {
		refresh(t, c, s)
		mustReconcile(t, r, s)
	}
	if n := g.count("PUT " + sloPath); n != 0 {
		t.Errorf("unchanged SLO was re-sent %d times (unstable hash?)", n)
	}

	refresh(t, c, s)
	if !s.Status.Synced || s.Status.SLOID != sloUID() || !hasFinalizer(s) {
		t.Errorf("unexpected state: status=%+v finalizers=%v", s.Status, s.Finalizers)
	}
}

func TestSLORefusesAnotherClustersSLO(t *testing.T) {
	g := newFakeGrafana(t)
	g.slos[sloUID()] = map[string]any{"uuid": sloUID(), "name": "theirs", "labels": []any{
		map[string]any{"key": "createdby", "value": "operator"},
		map[string]any{"key": "cluster", "value": "other"},
	}}

	s := testSLO()
	c := newTestClient(t, s)
	if _, err := reconcileOnce(t, &GrafanaSLOReconciler{Client: c}, s); err != nil {
		t.Fatal(err)
	}
	if g.slos[sloUID()]["name"] != "theirs" {
		t.Error("another cluster's SLO was overwritten")
	}
}

func TestSLODeleteAndCleanup(t *testing.T) {
	g := newFakeGrafana(t)
	s := testSLO()
	c := newTestClient(t, s)
	r := &GrafanaSLOReconciler{Client: c}
	mustReconcile(t, r, s)
	refresh(t, c, s)
	deleteAndReconcile(t, c, r, s)
	if len(g.slos) != 0 {
		t.Fatal("SLO still in Grafana after CR deletion")
	}

	mine := []any{map[string]any{"key": "createdby", "value": "operator"}, map[string]any{"key": "cluster", "value": testCluster}}
	g.slos["orphan"] = map[string]any{"uuid": "orphan", "labels": mine}
	g.slos["handmade"] = map[string]any{"uuid": "handmade", "labels": []any{}}
	cfg, _ := grafanautil.LoadConfig()
	r.cleanupOrphanedSLOs(context.Background(), cfg)
	if _, ok := g.slos["orphan"]; ok {
		t.Error("orphaned SLO not deleted")
	}
	if _, ok := g.slos["handmade"]; !ok {
		t.Error("cleanup deleted an SLO it does not own")
	}
}

func TestBuildSLOPayload(t *testing.T) {
	p, err := BuildSLOPayload(testSLO(), testCluster)
	if err != nil {
		t.Fatal(err)
	}
	ratio := p["query"].(map[string]any)["ratio"].(map[string]any)
	if got := ratio["successMetric"].(map[string]any)["prometheusMetric"]; got != `http_requests_total{code!~"5.."}` {
		t.Errorf("success metric = %q", got)
	}
	if _, ok := p["alerting"]; !ok {
		t.Error("alerting missing although alert.enabled is true")
	}
	var cluster string
	for _, l := range p["labels"].([]map[string]string) {
		if l["key"] == "cluster" {
			cluster = l["value"]
		}
	}
	if cluster != testCluster {
		t.Errorf("cluster label = %q, want %q", cluster, testCluster)
	}

	disabled := testSLO()
	disabled.Spec.Alert.Enabled = false
	if p, _ := BuildSLOPayload(disabled, testCluster); p["alerting"] != nil {
		t.Error("alerting sent although alert.enabled is false")
	}

	for name, mutate := range map[string]func(*v1alpha1.GrafanaSLOSpec){
		"unsupported type": func(s *v1alpha1.GrafanaSLOSpec) { s.Indicator.Type = "threshold" },
		"missing total":    func(s *v1alpha1.GrafanaSLOSpec) { delete(s.Indicator.Params, "total") },
		"target too high":  func(s *v1alpha1.GrafanaSLOSpec) { s.Target = 100 },
		"no time window":   func(s *v1alpha1.GrafanaSLOSpec) { s.TimeWindow = "" },
	} {
		bad := testSLO()
		mutate(&bad.Spec)
		if _, err := BuildSLOPayload(bad, testCluster); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestCleanPrometheusQuery(t *testing.T) {
	cases := map[string]string{
		`http_requests_total`:                                 `http_requests_total`,
		`sum(rate(http_requests_total{code=~"2.."}[5m]))`:     `http_requests_total{code=~"2.."}`,
		`rate(http_requests_total[1h])`:                       `http_requests_total`,
		`sum(http_requests_total)`:                            `http_requests_total`,
		`sum(rate(x{path="/a(b)"}[5m]))`:                      `x{path="/a(b)"}`,
		`sum by (job) (rate(x[5m]))`:                          `sum by (job) (rate(x[5m]))`,
		`sum(rate(a[5m])) / sum(rate(b[5m]))`:                 `sum(rate(a[5m])) / sum(rate(b[5m]))`,
		`rate(a[5m]) + rate(b[5m])`:                           `rate(a[5m]) + rate(b[5m])`,
		`  sum(rate(http_requests_total{code!~"5.."}[5m]))  `: `http_requests_total{code!~"5.."}`,
	}
	for in, want := range cases {
		if got := cleanPrometheusQuery(in); got != want {
			t.Errorf("cleanPrometheusQuery(%q) = %q, want %q", in, got, want)
		}
	}
}
