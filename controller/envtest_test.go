//go:build envtest

// Integration test: runs the real controllers in a manager against a real
// Kubernetes API server (envtest) and the fake Grafana API. It covers what
// the fake client cannot: CRD schemas, event filters, finalizers, resync
// scheduling and the background orphan cleanup.
//
// Run with: make test-integration

package controller

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestOperatorEndToEnd(t *testing.T) {
	logOut := io.Discard
	if testing.Verbose() {
		logOut = os.Stderr
	}
	ctrl.SetLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(logOut)))
	g := newFakeGrafana(t)
	t.Setenv("GRAFANA_OPERATOR_RESYNC_INTERVAL", "1s")
	t.Setenv("GRAFANA_OPERATOR_RECONCILE_INTERVAL", "2s")

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("start envtest (set KUBEBUILDER_ASSETS, see make test-integration): %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })

	scheme := runtime.NewScheme()
	_ = v1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, setup := range []func(ctrl.Manager) error{
		(&GrafanaAlertRuleReconciler{Client: mgr.GetClient(), Scheme: scheme}).SetupWithManager,
		(&GrafanaDashboardReconciler{Client: mgr.GetClient(), Scheme: scheme}).SetupWithManager,
		(&GrafanaSLOReconciler{Client: mgr.GetClient(), Scheme: scheme}).SetupWithManager,
	} {
		if err := setup(mgr); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = mgr.Start(ctx) }()

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "payments"}}); err != nil {
		t.Fatal(err)
	}

	// An orphan left behind by this cluster, and one owned by another cluster.
	g.locked(func() {
		g.alerts["orphan"] = map[string]any{"uid": "orphan", "labels": map[string]any{"createdby": "operator", "cluster": testCluster}}
		g.alerts["theirs"] = map[string]any{"uid": "theirs", "labels": map[string]any{"createdby": "operator", "cluster": "other"}}
	})

	alert, dashboard, slo := testAlert(), testDashboard(), testSLO()
	for _, obj := range []client.Object{alert, dashboard, slo} {
		if err := c.Create(ctx, obj); err != nil {
			t.Fatalf("create %s: %v", obj.GetName(), err)
		}
	}
	alertUID := grafanautil.GenerateStableUID(alert.Namespace, alert.Name)

	t.Run("creates everything in Grafana and marks it synced", func(t *testing.T) {
		eventually(t, "alert, dashboard and SLO in Grafana", func() bool {
			ok := false
			g.locked(func() {
				_, a := g.alerts[alertUID]
				_, d := g.dashboards[dashboardUID()]
				_, s := g.slos[sloUID()]
				ok = a && d && s
			})
			return ok
		})
		eventually(t, "status synced with finalizers", func() bool {
			_ = c.Get(ctx, client.ObjectKeyFromObject(alert), alert)
			_ = c.Get(ctx, client.ObjectKeyFromObject(dashboard), dashboard)
			_ = c.Get(ctx, client.ObjectKeyFromObject(slo), slo)
			return alert.Status.Synced && dashboard.Status.Synced && slo.Status.Synced &&
				hasFinalizer(alert) && hasFinalizer(dashboard) && hasFinalizer(slo)
		})
	})

	// The examples are applied as raw YAML, like kubectl does, so they keep
	// fields such as "dryRun: false" that the Go types would drop. The
	// operator must never rewrite a user's spec: that bumps the generation
	// and causes extra writes to Grafana.
	t.Run("examples sync without the operator changing their spec", func(t *testing.T) {
		files, _ := filepath.Glob(filepath.Join("..", "test", "testdata", "*.yaml"))
		var examples []*unstructured.Unstructured
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			u := &unstructured.Unstructured{}
			if err := yaml.Unmarshal(data, &u.Object); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if err := c.Create(ctx, u); err != nil {
				t.Fatalf("create %s: %v", f, err)
			}
			examples = append(examples, u)
		}
		eventually(t, "examples synced", func() bool {
			for _, u := range examples {
				if err := c.Get(ctx, client.ObjectKeyFromObject(u), u); err != nil {
					return false
				}
				if synced, _, _ := unstructured.NestedBool(u.Object, "status", "synced"); !synced {
					return false
				}
			}
			return true
		})
		time.Sleep(2 * time.Second) // let any follow-up reconcile happen
		for _, u := range examples {
			_ = c.Get(ctx, client.ObjectKeyFromObject(u), u)
			if u.GetGeneration() != 1 {
				t.Errorf("%s: generation %d, want 1: the operator rewrote the spec", u.GetName(), u.GetGeneration())
			}
			if v, found, _ := unstructured.NestedBool(u.Object, "spec", "dryRun"); !found || v {
				t.Errorf("%s: spec.dryRun=false was removed or changed", u.GetName())
			}
		}
		for _, u := range examples {
			if err := c.Delete(ctx, u); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("the API server rejects alerts that mix or miss a form", func(t *testing.T) {
		simple := func() map[string]any {
			return map[string]any{
				"title": "x", "folder": "x", "datasourceUid": "prom",
				"query": "up", "threshold": map[string]any{"op": "gt", "value": 1},
			}
		}
		data := []any{map[string]any{"refId": "A"}}
		cases := map[string]struct {
			edit    func(spec map[string]any)
			wantErr string
		}{
			"neither form":             {func(s map[string]any) { delete(s, "query"); delete(s, "threshold") }, "set either query and threshold"},
			"both forms":               {func(s map[string]any) { s["data"], s["condition"] = data, "A" }, "cannot both be set"},
			"query without threshold":  {func(s map[string]any) { delete(s, "threshold") }, "must be set together"},
			"query without datasource": {func(s map[string]any) { delete(s, "datasourceUid") }, "datasourceUid is required"},
			"condition with query":     {func(s map[string]any) { s["condition"] = "C" }, "set automatically"},
			"data without condition":   {func(s map[string]any) { delete(s, "query"); delete(s, "threshold"); s["data"] = data }, "condition is required"},
			"reducer without query": {func(s map[string]any) {
				delete(s, "query")
				delete(s, "threshold")
				s["data"], s["condition"], s["reducer"] = data, "A", "mean"
			}, "only apply to the simple form"},
			"unknown op":      {func(s map[string]any) { s["threshold"] = map[string]any{"op": "gte", "value": 1} }, "Unsupported value"},
			"unknown reducer": {func(s map[string]any) { s["reducer"] = "median" }, "Unsupported value"},
			"sum reducer":     {func(s map[string]any) { s["reducer"] = "sum" }, "Unsupported value"},
		}
		for name, tc := range cases {
			spec := simple()
			tc.edit(spec)
			u := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "monitoring.grafana-operator.io/v1alpha1", "kind": "GrafanaAlertRule",
				"metadata": map[string]any{"name": "invalid", "namespace": "payments"},
				"spec":     spec,
			}}
			err := c.Create(ctx, u)
			if err == nil {
				_ = c.Delete(ctx, u)
				t.Errorf("%s: the API server accepted an invalid alert", name)
				continue
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: error %q does not mention %q", name, err, tc.wantErr)
			}
		}
	})

	t.Run("orphan cleanup removes only this cluster's leftovers", func(t *testing.T) {
		eventually(t, "orphan deleted", func() bool {
			gone := false
			g.locked(func() { _, ok := g.alerts["orphan"]; gone = !ok })
			return gone
		})
		g.locked(func() {
			if _, ok := g.alerts["theirs"]; !ok {
				t.Error("cleanup deleted another cluster's alert")
			}
			if _, ok := g.alerts[alertUID]; !ok {
				t.Error("cleanup deleted an alert whose CR exists")
			}
		})
	})

	t.Run("resync restores a dashboard deleted in Grafana", func(t *testing.T) {
		g.locked(func() { delete(g.dashboards, dashboardUID()) })
		eventually(t, "dashboard recreated", func() bool {
			ok := false
			g.locked(func() { _, ok = g.dashboards[dashboardUID()] })
			return ok
		})
	})

	t.Run("resync reverts a dashboard edited in the UI", func(t *testing.T) {
		g.locked(func() {
			d := g.dashboards[dashboardUID()]
			d["title"] = "edited by hand"
			d["version"] = d["version"].(float64) + 1
		})
		eventually(t, "edit reverted", func() bool {
			title := ""
			g.locked(func() { title, _ = g.dashboards[dashboardUID()]["title"].(string) })
			return title == "Payments Overview"
		})
	})

	t.Run("no write loop when nothing changes", func(t *testing.T) {
		before := g.count("POST") + g.count("PUT")
		time.Sleep(3 * time.Second) // several resync periods
		if after := g.count("POST") + g.count("PUT"); after != before {
			t.Errorf("%d writes to Grafana while nothing changed", after-before)
		}
	})

	t.Run("deleting the CRs deletes them from Grafana", func(t *testing.T) {
		for _, obj := range []client.Object{alert, dashboard, slo} {
			if err := c.Delete(ctx, obj); err != nil {
				t.Fatal(err)
			}
		}
		eventually(t, "CRs gone", func() bool {
			for _, obj := range []client.Object{alert, dashboard, slo} {
				if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
					return false
				}
			}
			return true
		})
		g.locked(func() {
			if _, ok := g.alerts[alertUID]; ok {
				t.Error("alert still in Grafana")
			}
			if len(g.dashboards) != 0 || len(g.slos) != 0 {
				t.Errorf("left behind: dashboards=%d slos=%d", len(g.dashboards), len(g.slos))
			}
		})
	})
}

// locked runs fn while holding the fake's lock, for tests where the
// operator is running concurrently.
func (g *fakeGrafana) locked(fn func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn()
}
