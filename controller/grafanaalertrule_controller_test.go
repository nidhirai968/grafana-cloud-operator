package controller

import (
	"context"
	"strings"
	"testing"

	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

func testAlert() *v1alpha1.GrafanaAlertRule {
	return &v1alpha1.GrafanaAlertRule{
		ObjectMeta: metav1.ObjectMeta{Name: "high-errors", Namespace: "payments"},
		Spec: v1alpha1.GrafanaAlertRuleSpec{
			Title:        "High Errors",
			Folder:       "payments",
			Group:        "Payments Alerts",
			Condition:    "B",
			Interval:     "2m",
			NoDataState:  "NoData",
			ExecErrState: "Error",
			For:          "5m",
			Labels:       map[string]string{"team": "payments", "cluster": "someone-else", "createdby": "me"},
			NotificationSettings: &v1alpha1.NotificationSettings{
				Receiver: "payments-pager",
			},
			Data: []apiv1.JSON{
				{Raw: []byte(`{"refId":"A","datasourceUid":"prom","model":{"expr":"up"}}`)},
				{Raw: []byte(`{"refId":"B","datasourceUid":"__expr__","model":{"type":"threshold","expression":"A"}}`)},
			},
		},
	}
}

func TestAlertCreatesRuleAndSkipsWhenUnchanged(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}

	res := mustReconcile(t, r, alert)
	if res.RequeueAfter <= 0 {
		t.Errorf("expected a resync to be scheduled, got %+v", res)
	}

	uid := grafanautil.GenerateStableUID("payments", "high-errors")
	rule, ok := g.alerts[uid]
	if !ok {
		t.Fatalf("alert rule %s was not created; calls: %v", uid, g.calls)
	}
	labels := rule["labels"].(map[string]any)
	if labels["cluster"] != testCluster || labels["createdby"] != "operator" {
		t.Errorf("ownership labels were overridden by user labels: %v", labels)
	}
	if labels["team"] != "payments" {
		t.Errorf("user label missing: %v", labels)
	}
	if ns, _ := rule["notification_settings"].(map[string]any); ns["receiver"] != "payments-pager" {
		t.Errorf("notification_settings not sent: %v", rule)
	}
	if rule["ruleGroup"] != "payments-alerts" {
		t.Errorf("ruleGroup = %v, want payments-alerts", rule["ruleGroup"])
	}
	if got := g.groups["folder-1/payments-alerts"]; got != 120 {
		t.Errorf("group interval = %v, want 120", got)
	}

	refresh(t, c, alert)
	if !alert.Status.Synced || alert.Status.Message != "Synced to Grafana" {
		t.Errorf("status not marked synced: %+v", alert.Status)
	}
	if !hasFinalizer(alert) {
		t.Error("finalizer was not added")
	}

	g.resetCalls()
	mustReconcile(t, r, alert)
	if n := g.count("POST") + g.count("PUT"); n != 0 {
		t.Errorf("unchanged alert was written again (%d writes): %v", n, g.calls)
	}
}

func TestAlertRecreatedWhenDeletedInGrafana(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, alert)

	uid := grafanautil.GenerateStableUID("payments", "high-errors")
	delete(g.alerts, uid)

	refresh(t, c, alert)
	mustReconcile(t, r, alert)
	if _, ok := g.alerts[uid]; !ok {
		t.Fatal("alert deleted in Grafana was not recreated on resync")
	}
}

func TestAlertSpecChangeIsPushed(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, alert)

	refresh(t, c, alert)
	alert.Spec.Title = "Renamed"
	if err := c.Update(context.Background(), alert); err != nil {
		t.Fatal(err)
	}
	g.resetCalls()
	mustReconcile(t, r, alert)

	uid := grafanautil.GenerateStableUID("payments", "high-errors")
	if g.count("PUT "+alertRulesPath+"/"+uid) != 1 || g.alerts[uid]["title"] != "Renamed" {
		t.Errorf("changed spec was not pushed with PUT; calls: %v", g.calls)
	}
}

func TestAlertForceSyncPushesAgain(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, alert)

	refresh(t, c, alert)
	alert.Annotations = map[string]string{forceSyncAnnotation: "now"}
	if err := c.Update(context.Background(), alert); err != nil {
		t.Fatal(err)
	}
	g.resetCalls()
	mustReconcile(t, r, alert)
	if g.count("PUT "+alertRulesPath) != 1 {
		t.Errorf("force-sync did not re-push the rule; calls: %v", g.calls)
	}

	refresh(t, c, alert)
	g.resetCalls()
	mustReconcile(t, r, alert)
	if g.count("PUT "+alertRulesPath) != 0 {
		t.Errorf("same force-sync value pushed twice; calls: %v", g.calls)
	}
}

func TestAlertRefusesRuleOwnedByAnotherCluster(t *testing.T) {
	g := newFakeGrafana(t)
	uid := grafanautil.GenerateStableUID("payments", "high-errors")
	g.alerts[uid] = map[string]any{"uid": uid, "title": "theirs", "labels": map[string]any{"createdby": "operator", "cluster": "other"}}

	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	if _, err := reconcileOnce(t, r, alert); err != nil {
		t.Fatalf("ownership refusal should not be retried quickly, got error %v", err)
	}

	if g.alerts[uid]["title"] != "theirs" || g.count("PUT") != 0 {
		t.Errorf("another cluster's rule was modified; calls: %v", g.calls)
	}
	refresh(t, c, alert)
	if alert.Status.Synced || !strings.Contains(alert.Status.Message, "another cluster") {
		t.Errorf("status does not explain the refusal: %+v", alert.Status)
	}
}

func TestAlertLookupFailureIsRetriedAndWritesNothing(t *testing.T) {
	g := newFakeGrafana(t)
	g.failOn("GET "+alertRulesPath, 503)

	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	if _, err := reconcileOnce(t, r, alert); err == nil {
		t.Fatal("a 503 from Grafana should return an error so the reconcile is retried")
	}
	if g.count("POST "+alertRulesPath)+g.count("PUT "+alertRulesPath) != 0 {
		t.Errorf("wrote to Grafana after the lookup failed; calls: %v", g.calls)
	}

	g.clearFailures()
	refresh(t, c, alert)
	mustReconcile(t, r, alert)
	if len(g.alerts) != 1 {
		t.Error("alert was not created once Grafana recovered")
	}
}

func TestAlertInvalidConditionMakesNoCalls(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	alert.Spec.Condition = "C"
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}

	res, err := reconcileOnce(t, r, alert)
	if err != nil {
		t.Fatalf("invalid spec should not be retried quickly, got %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Error("invalid spec should still be rechecked at the resync interval")
	}
	if g.totalCalls() != 0 {
		t.Errorf("invalid spec reached Grafana: %v", g.calls)
	}
	refresh(t, c, alert)
	if !strings.Contains(alert.Status.Message, `condition "C"`) {
		t.Errorf("status does not explain the problem: %q", alert.Status.Message)
	}
}

func TestAlertDryRunAndMissingConfigMakeNoCalls(t *testing.T) {
	g := newFakeGrafana(t)

	dry := testAlert()
	dry.Spec.DryRun = true
	c := newTestClient(t, dry)
	mustReconcile(t, &GrafanaAlertRuleReconciler{Client: c}, dry)
	refresh(t, c, dry)
	if g.totalCalls() != 0 || hasFinalizer(dry) {
		t.Errorf("dry run touched Grafana or added a finalizer: calls=%v finalizers=%v", g.calls, dry.Finalizers)
	}

	t.Setenv("CLUSTER_ID", "")
	alert := testAlert()
	c = newTestClient(t, alert)
	if _, err := reconcileOnce(t, &GrafanaAlertRuleReconciler{Client: c}, alert); err != nil {
		t.Fatalf("missing config should not be retried quickly, got %v", err)
	}
	if g.totalCalls() != 0 {
		t.Errorf("called Grafana without CLUSTER_ID: %v", g.calls)
	}
	refresh(t, c, alert)
	if !strings.Contains(alert.Status.Message, "CLUSTER_ID") {
		t.Errorf("status does not mention the missing setting: %q", alert.Status.Message)
	}
}

func TestAlertDeleteRemovesRuleFromGrafana(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, alert)
	refresh(t, c, alert)

	deleteAndReconcile(t, c, r, alert)
	if len(g.alerts) != 0 {
		t.Errorf("alert rule still in Grafana after CR deletion: %v", g.alerts)
	}
}

func TestAlertDeleteLeavesOtherClustersRule(t *testing.T) {
	g := newFakeGrafana(t)
	uid := grafanautil.GenerateStableUID("payments", "high-errors")
	g.alerts[uid] = map[string]any{"uid": uid, "labels": map[string]any{"createdby": "operator", "cluster": "other"}}

	alert := testAlert()
	alert.Finalizers = []string{finalizerName}
	c := newTestClient(t, alert)
	deleteAndReconcile(t, c, &GrafanaAlertRuleReconciler{Client: c}, alert)

	if _, ok := g.alerts[uid]; !ok || g.count("DELETE") != 0 {
		t.Errorf("deleted another cluster's rule; calls: %v", g.calls)
	}
}

func TestAlertDeleteRetriesWhenGrafanaIsDown(t *testing.T) {
	g := newFakeGrafana(t)
	alert := testAlert()
	c := newTestClient(t, alert)
	r := &GrafanaAlertRuleReconciler{Client: c}
	mustReconcile(t, r, alert)
	refresh(t, c, alert)

	g.failOn("GET "+alertRulesPath, 502)
	if err := c.Delete(context.Background(), alert); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileOnce(t, r, alert); err == nil {
		t.Fatal("delete during a Grafana outage should be retried")
	}
	refresh(t, c, alert)
	if !hasFinalizer(alert) {
		t.Fatal("finalizer removed before the Grafana rule was deleted")
	}

	g.clearFailures()
	mustReconcile(t, r, alert)
	if len(g.alerts) != 0 {
		t.Error("rule not deleted once Grafana recovered")
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(alert), alert); !apierrors.IsNotFound(err) {
		t.Errorf("CR not released after the retry succeeded: %v", err)
	}
}

func TestAlertCleanupDeletesOnlyOwnOrphans(t *testing.T) {
	g := newFakeGrafana(t)
	kept := testAlert()
	keptUID := grafanautil.GenerateStableUID(kept.Namespace, kept.Name)

	owned := map[string]any{"createdby": "operator", "cluster": testCluster}
	g.alerts[keptUID] = map[string]any{"uid": keptUID, "labels": owned}
	g.alerts["orphan"] = map[string]any{"uid": "orphan", "labels": owned}
	g.alerts["other-cluster"] = map[string]any{"uid": "other-cluster", "labels": map[string]any{"createdby": "operator", "cluster": "other"}}
	g.alerts["handmade"] = map[string]any{"uid": "handmade", "labels": map[string]any{"team": "x"}}
	g.alerts["no-labels"] = map[string]any{"uid": "no-labels"}

	c := newTestClient(t, kept)
	r := &GrafanaAlertRuleReconciler{Client: c}
	cfg, err := grafanautil.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	r.cleanupOrphanedAlerts(context.Background(), cfg)

	if _, ok := g.alerts["orphan"]; ok {
		t.Error("orphan owned by this cluster was not deleted")
	}
	for _, uid := range []string{keptUID, "other-cluster", "handmade", "no-labels"} {
		if _, ok := g.alerts[uid]; !ok {
			t.Errorf("cleanup deleted %s, which it must not touch", uid)
		}
	}
}

func TestSanitizeGroupName(t *testing.T) {
	cases := map[string]string{
		"Payments Alerts":        "payments-alerts",
		"a/b\\c_d.e":             "a-b-c-d-e",
		"   ":                    "default-group",
		strings.Repeat("x", 150): strings.Repeat("x", 100),
	}
	for in, want := range cases {
		if got := sanitizeGroupName(in); got != want {
			t.Errorf("sanitizeGroupName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateAlertRule(t *testing.T) {
	ok := testAlert().Spec
	if err := ValidateAlertRule(&ok); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}

	for name, mutate := range map[string]func(*v1alpha1.GrafanaAlertRuleSpec){
		"empty folder":      func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Folder = " " },
		"bad interval":      func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Interval = "every minute" },
		"no data":           func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Data = nil },
		"missing refId":     func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Data = []apiv1.JSON{{Raw: []byte(`{"model":{}}`)}} },
		"unknown condition": func(s *v1alpha1.GrafanaAlertRuleSpec) { s.Condition = "Z" },
	} {
		s := testAlert().Spec
		mutate(&s)
		err := ValidateAlertRule(&s)
		if err == nil {
			t.Errorf("%s: expected an error", name)
		} else if grafanautil.IsRetryable(err) {
			t.Errorf("%s: validation errors must not be retryable", name)
		}
	}
}
