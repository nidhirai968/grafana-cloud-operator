package controller

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

func testDashboard() *v1alpha1.GrafanaDashboard {
	return &v1alpha1.GrafanaDashboard{
		ObjectMeta: metav1.ObjectMeta{Name: "overview", Namespace: "payments"},
		Spec: v1alpha1.GrafanaDashboardSpec{
			Title:  "Payments Overview",
			Folder: "payments",
			Json:   `{"id": 42, "uid": "ignored", "version": 7, "title": "Payments Overview", "tags": ["payments", "cluster:spoofed"], "panels": []}`,
		},
	}
}

func dashboardUID() string { return grafanautil.GenerateStableUID("payments", "overview") }

func TestDashboardCreatesAndSkipsWhenUnchanged(t *testing.T) {
	g := newFakeGrafana(t)
	d := testDashboard()
	c := newTestClient(t, d)
	r := &GrafanaDashboardReconciler{Client: c}

	mustReconcile(t, r, d)
	model, ok := g.dashboards[dashboardUID()]
	if !ok {
		t.Fatalf("dashboard not created; calls: %v", g.calls)
	}
	if _, hasID := model["id"]; hasID {
		t.Error("numeric id from the user's JSON was sent to Grafana")
	}
	tags := model["tags"].([]any)
	if grafanautil.OwnershipFromTags(tags, testCluster) != grafanautil.Owned {
		t.Errorf("dashboard not tagged as owned by this cluster: %v", tags)
	}
	for _, tag := range tags {
		if tag == "cluster:spoofed" {
			t.Errorf("user-supplied ownership tag was kept: %v", tags)
		}
	}

	refresh(t, c, d)
	if !d.Status.Synced || d.Status.DashboardVersion != 1 || !hasFinalizer(d) {
		t.Errorf("unexpected state after sync: status=%+v finalizers=%v", d.Status, d.Finalizers)
	}

	g.resetCalls()
	mustReconcile(t, r, d)
	if g.count("POST /api/dashboards/db") != 0 {
		t.Errorf("unchanged dashboard re-uploaded; calls: %v", g.calls)
	}
}

func TestDashboardEditedInUIIsRestored(t *testing.T) {
	g := newFakeGrafana(t)
	d := testDashboard()
	c := newTestClient(t, d)
	r := &GrafanaDashboardReconciler{Client: c}
	mustReconcile(t, r, d)

	// Simulate someone saving an edit in the Grafana UI.
	g.dashboards[dashboardUID()]["title"] = "edited by hand"
	g.dashboards[dashboardUID()]["version"] = 2.0

	refresh(t, c, d)
	g.resetCalls()
	mustReconcile(t, r, d)
	if g.count("POST /api/dashboards/db") != 1 || g.dashboards[dashboardUID()]["title"] != "Payments Overview" {
		t.Errorf("manual edit was not reverted; calls: %v", g.calls)
	}
	refresh(t, c, d)
	if d.Status.DashboardVersion != 3 {
		t.Errorf("status version = %d, want 3", d.Status.DashboardVersion)
	}
}

func TestDashboardLookupFailureDoesNotOverwrite(t *testing.T) {
	for _, status := range []int{403, 500} {
		g := newFakeGrafana(t)
		g.failOn("GET /api/dashboards/uid/", status)

		d := testDashboard()
		c := newTestClient(t, d)
		_, err := reconcileOnce(t, &GrafanaDashboardReconciler{Client: c}, d)
		if status >= 500 && err == nil {
			t.Errorf("status %d: expected an error so the reconcile is retried", status)
		}
		if g.count("POST /api/dashboards/db") != 0 {
			t.Errorf("status %d: dashboard was published even though ownership could not be checked", status)
		}
	}
}

func TestDashboardRefusesOthersDashboards(t *testing.T) {
	for name, tags := range map[string][]any{
		"other cluster": {"createdby:operator", "cluster:other"},
		"made by hand":  {"payments"},
		"no tags":       nil,
	} {
		g := newFakeGrafana(t)
		g.dashboards[dashboardUID()] = map[string]any{"uid": dashboardUID(), "title": "theirs", "tags": tags, "version": 5.0}

		d := testDashboard()
		c := newTestClient(t, d)
		if _, err := reconcileOnce(t, &GrafanaDashboardReconciler{Client: c}, d); err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
		if g.dashboards[dashboardUID()]["title"] != "theirs" {
			t.Errorf("%s: dashboard was overwritten", name)
		}
		refresh(t, c, d)
		if d.Status.Synced || !strings.Contains(d.Status.Message, "refusing") {
			t.Errorf("%s: status does not explain the refusal: %+v", name, d.Status)
		}
	}
}

func TestDashboardInvalidJSON(t *testing.T) {
	g := newFakeGrafana(t)
	d := testDashboard()
	d.Spec.Json = `{"title": `
	c := newTestClient(t, d)
	if _, err := reconcileOnce(t, &GrafanaDashboardReconciler{Client: c}, d); err != nil {
		t.Fatalf("invalid JSON should not be retried quickly: %v", err)
	}
	if g.totalCalls() != 0 {
		t.Errorf("invalid dashboard reached Grafana: %v", g.calls)
	}
}

func TestDashboardDelete(t *testing.T) {
	g := newFakeGrafana(t)
	d := testDashboard()
	c := newTestClient(t, d)
	r := &GrafanaDashboardReconciler{Client: c}
	mustReconcile(t, r, d)
	refresh(t, c, d)

	deleteAndReconcile(t, c, r, d)
	if len(g.dashboards) != 0 {
		t.Error("dashboard still in Grafana after CR deletion")
	}
}

func TestDashboardCleanupDeletesOnlyOwnOrphans(t *testing.T) {
	g := newFakeGrafana(t)
	kept := testDashboard()
	mine := []any{"createdby:operator", "cluster:" + testCluster}
	g.dashboards[dashboardUID()] = map[string]any{"tags": mine, "version": 1.0}
	g.dashboards["orphan"] = map[string]any{"tags": mine, "version": 1.0}
	g.dashboards["other-cluster"] = map[string]any{"tags": []any{"createdby:operator", "cluster:other"}, "version": 1.0}
	g.dashboards["handmade"] = map[string]any{"tags": []any{"payments"}, "version": 1.0}

	c := newTestClient(t, kept)
	cfg, _ := grafanautil.LoadConfig()
	(&GrafanaDashboardReconciler{Client: c}).cleanupOrphanedDashboards(context.Background(), cfg)

	if _, ok := g.dashboards["orphan"]; ok {
		t.Error("orphan was not deleted")
	}
	for _, uid := range []string{dashboardUID(), "other-cluster", "handmade"} {
		if _, ok := g.dashboards[uid]; !ok {
			t.Errorf("cleanup deleted %s", uid)
		}
	}
}

func TestDashboardTitleWarning(t *testing.T) {
	cases := []struct {
		name, specTitle, json string
		warn                  bool
	}{
		{"titles match", "Overview", `{"title": "Overview"}`, false},
		{"match after trimming", " Overview ", `{"title": "Overview "}`, false},
		{"no title in JSON", "Overview", `{"panels": []}`, false},
		{"empty title in JSON", "Overview", `{"title": ""}`, false},
		{"no spec title", "", `{"title": "Overview"}`, false},
		{"invalid JSON", "Overview", `{`, false},
		{"titles differ", "Overview", `{"title": "Other"}`, true},
	}
	for _, tc := range cases {
		d := &v1alpha1.GrafanaDashboard{Spec: v1alpha1.GrafanaDashboardSpec{Title: tc.specTitle, Json: tc.json}}
		got := DashboardTitleWarning(d)
		if (got != "") != tc.warn {
			t.Errorf("%s: warning = %q, want warning: %v", tc.name, got, tc.warn)
		}
	}
}

func TestDashboardStatusWarnsWhenSpecTitleIsIgnored(t *testing.T) {
	g := newFakeGrafana(t)
	d := testDashboard()
	c := newTestClient(t, d)
	r := &GrafanaDashboardReconciler{Client: c}
	mustReconcile(t, r, d)
	refresh(t, c, d)
	if d.Status.Message != "Synced to Grafana" {
		t.Fatalf("unexpected message with matching titles: %q", d.Status.Message)
	}

	// Changing only spec.title leaves the payload unchanged, so nothing is
	// re-uploaded, but the status must say the new title is ignored.
	d.Spec.Title = "Renamed"
	if err := c.Update(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	g.resetCalls()
	mustReconcile(t, r, d)
	if g.count("POST /api/dashboards/db") != 0 {
		t.Errorf("payload unchanged but dashboard re-uploaded; calls: %v", g.calls)
	}
	refresh(t, c, d)
	if !d.Status.Synced || !strings.Contains(d.Status.Message, `spec.title "Renamed" is ignored`) {
		t.Errorf("status does not warn about the ignored title: %+v", d.Status)
	}
	if g.dashboards[dashboardUID()]["title"] != "Payments Overview" {
		t.Errorf("Grafana title changed: %v", g.dashboards[dashboardUID()]["title"])
	}

	// Fixing the mismatch clears the warning.
	d.Spec.Title = "Payments Overview"
	if err := c.Update(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, r, d)
	refresh(t, c, d)
	if d.Status.Message != "Synced to Grafana" {
		t.Errorf("warning not cleared after titles match: %q", d.Status.Message)
	}
}
