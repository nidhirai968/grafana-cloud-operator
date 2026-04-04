package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

type GrafanaDashboardReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *GrafanaDashboardReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("dashboard-reconciler")

	var dashboard monitoringv1alpha1.GrafanaDashboard
	err := r.Get(ctx, req.NamespacedName, &dashboard)
	if err != nil {
		if apierrors.IsNotFound(err) {
			// Handle delete logic
			logger.Info("🗑️ CR not found, checking if Grafana dashboard needs deletion")
			return r.handleDashboardDelete(ctx, req)
		}
		logger.Error(err, "unable to fetch GrafanaDashboard")
		return ctrl.Result{}, err
	}

	if dashboard.Spec.DryRun {
		logger.Info("🧪 Dry run enabled, skipping creation", "dashboard", dashboard.Name)
		return ctrl.Result{}, nil
	}

	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return ctrl.Result{}, nil
	}

	folderID, folderUID, err := grafanautil.ResolveOrCreateFolderUID(ctx, grafanaURL, apiKey, dashboard.Spec.Folder)
	if err != nil {
		logger.Error(err, "❌ Failed to resolve/create folder")
		return ctrl.Result{}, nil
	}

	if dashboard.Status.FolderUID != folderUID {
		dashboard.Status.FolderUID = folderUID
		if err := r.Status().Update(ctx, &dashboard); err != nil {
			logger.Error(err, "⚠️ Failed to update FolderUID in status")
			return ctrl.Result{}, nil
		}
		logger.Info("📁 Folder UID updated in status", "folderID", folderID, "folderUID", folderUID)
	}

	var dashboardJSON map[string]any
	if err := json.Unmarshal([]byte(dashboard.Spec.Json), &dashboardJSON); err != nil {
		logger.Error(err, "❌ Failed to decode dashboard JSON")
		return ctrl.Result{}, nil
	}

	uid := grafanautil.GenerateStableUID(dashboard.Namespace, dashboard.Name)
	dashboardJSON["uid"] = uid

	// Add operator tag
	if tags, ok := dashboardJSON["tags"].([]any); ok {
		tags = append(tags, "createdby:operator")
		dashboardJSON["tags"] = tags
	} else {
		dashboardJSON["tags"] = []any{"createdby:operator"}
	}

	// Add cluster tag if CLUSTER_ID is set
	clusterID := os.Getenv("CLUSTER_ID")
	if clusterID != "" {
		if tags, ok := dashboardJSON["tags"].([]any); ok {
			tags = append(tags, "cluster:"+clusterID)
			dashboardJSON["tags"] = tags
		} else {
			dashboardJSON["tags"] = []any{"createdby:operator", "cluster:" + clusterID}
		}
	}

	// Hash-based idempotency: skip if the spec hasn't changed since last sync.
	// To force a re-sync (e.g. to revert manual UI drift), change any annotation:
	//   kubectl annotate grafanadashboard <name> force-sync="$(date)" --overwrite
	specHash := computeDashboardHash(dashboardJSON)
	forceSync := dashboard.Annotations["force-sync"]
	lastForceSync := dashboard.Status.LastForceSyncAnnotation
	forceSyncTriggered := forceSync != "" && forceSync != lastForceSync

	if dashboard.Status.DashboardHash == specHash && !forceSyncTriggered {
		logger.Info("🔁 No change in dashboard spec, skipping sync", "uid", uid)
		return ctrl.Result{}, nil
	}
	if forceSyncTriggered {
		logger.Info("🔄 Force-sync annotation detected, re-uploading dashboard", "uid", uid)
	}

	// Before uploading, check cluster ownership if the dashboard already exists in Grafana
	getURL := fmt.Sprintf("%s/api/dashboards/uid/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
	reqGet, _ := http.NewRequest("GET", getURL, nil)
	reqGet.Header.Set("Authorization", "Bearer "+apiKey)
	if respGet, err := http.DefaultClient.Do(reqGet); err == nil && respGet.StatusCode == 200 {
		defer respGet.Body.Close()
		existingBody, _ := io.ReadAll(respGet.Body)
		var existingDashboard map[string]any
		if err := json.Unmarshal(existingBody, &existingDashboard); err == nil {
			if dashboardData, ok := existingDashboard["dashboard"].(map[string]any); ok {
				if tags, ok := dashboardData["tags"].([]any); ok {
					isOperatorCreated := false
					belongsToCluster := false
					for _, tag := range tags {
						if tag == "createdby:operator" {
							isOperatorCreated = true
						}
						if clusterID != "" && tag == "cluster:"+clusterID {
							belongsToCluster = true
						}
					}
					if isOperatorCreated && clusterID != "" && !belongsToCluster {
						logger.Error(fmt.Errorf("ownership conflict"),
							"❌ Dashboard exists but belongs to different cluster, refusing to overwrite",
							"uid", uid)
						return ctrl.Result{}, nil
					}
				}
			}
		}
	}

	payload := map[string]any{
		"dashboard": dashboardJSON,
		"folderUid": folderUID,
		"overwrite": true,
	}

	body, _ := json.Marshal(payload)
	reqURL := fmt.Sprintf("%s/api/dashboards/db", strings.TrimSuffix(grafanaURL, "/"))
	reqObj, _ := http.NewRequest("POST", reqURL, bytes.NewReader(body))
	reqObj.Header.Set("Authorization", "Bearer "+apiKey)
	reqObj.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(reqObj)
	if err != nil {
		logger.Error(err, "❌ Grafana API call failed")
		return ctrl.Result{}, nil
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		logger.Error(fmt.Errorf("status: %s", resp.Status), "Grafana API call failed", "response", string(respBody))
		return ctrl.Result{}, nil
	}

	// Persist hash and force-sync annotation value so we skip on the next reconcile
	dashboard.Status.DashboardHash = specHash
	if forceSync != "" {
		dashboard.Status.LastForceSyncAnnotation = forceSync
	}
	if err := r.Status().Update(ctx, &dashboard); err != nil {
		logger.Error(err, "⚠️ Failed to update dashboard status hash")
		// Non-fatal: dashboard was synced, just might re-sync next time
	}

	logger.Info("✅ Dashboard successfully synced", "dashboard", dashboard.Name)
	return ctrl.Result{}, nil
}

func (r *GrafanaDashboardReconciler) handleDashboardDelete(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("dashboard-deleter")

	uid := grafanautil.GenerateStableUID(req.Namespace, req.Name)

	// If the CR still exists (e.g. finalizer path), only delete if it was created by the operator
	var existing monitoringv1alpha1.GrafanaDashboard
	if err := r.Get(ctx, req.NamespacedName, &existing); err == nil {
		if existing.Spec.DryRun || existing.Labels["createdby"] != "operator" {
			logger.Info("⚠️ Skipping delete: dashboard not created by operator or dry-run", "name", existing.Name)
			return ctrl.Result{}, nil
		}
	}
	// CR is gone (NotFound) or confirmed operator-owned — proceed with Grafana delete

	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	clusterID := os.Getenv("CLUSTER_ID")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return ctrl.Result{}, nil
	}

	// Check if dashboard exists and belongs to this cluster before deleting
	getURL := fmt.Sprintf("%s/api/dashboards/uid/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
	getReq, _ := http.NewRequest("GET", getURL, nil)
	getReq.Header.Set("Authorization", "Bearer "+apiKey)

	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil || getResp.StatusCode != 200 {
		logger.Info("⚠️ Dashboard not found or failed to fetch, skipping delete", "uid", uid)
		return ctrl.Result{}, nil
	}
	defer getResp.Body.Close()

	// Parse dashboard to check tags
	body, _ := io.ReadAll(getResp.Body)
	var dashboardObj map[string]any
	if err := json.Unmarshal(body, &dashboardObj); err != nil {
		logger.Error(err, "❌ Failed to parse Grafana dashboard response")
		return ctrl.Result{}, nil
	}

	// Check if dashboard was created by operator
	dashboard, ok := dashboardObj["dashboard"].(map[string]any)
	if !ok {
		logger.Info("⚠️ Skipping delete: invalid dashboard format")
		return ctrl.Result{}, nil
	}

	tags, ok := dashboard["tags"].([]any)
	if !ok {
		logger.Info("⚠️ Skipping delete: dashboard has no tags")
		return ctrl.Result{}, nil
	}

	isOperatorCreated := false
	isSameCluster := false
	for _, tag := range tags {
		if tag == "createdby:operator" {
			isOperatorCreated = true
		}
		if clusterID != "" && tag == "cluster:"+clusterID {
			isSameCluster = true
		}
	}

	if !isOperatorCreated {
		logger.Info("⚠️ Skipping delete: not created by operator")
		return ctrl.Result{}, nil
	}

	// Check if dashboard belongs to this cluster
	if clusterID == "" {
		logger.Error(fmt.Errorf("missing config"), "❌ CLUSTER_ID not set, refusing to delete dashboard")
		return ctrl.Result{}, nil
	}
	if !isSameCluster {
		logger.Info("⚠️ Skipping delete: dashboard belongs to different cluster",
			"cluster", clusterID)
		return ctrl.Result{}, nil
	}

	deleteURL := fmt.Sprintf("%s/api/dashboards/uid/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
	reqDelete, _ := http.NewRequest("DELETE", deleteURL, nil)
	reqDelete.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(reqDelete)
	if err != nil {
		logger.Error(err, "❌ Failed to delete dashboard")
		return ctrl.Result{}, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		logger.Info("⚠️ Dashboard not found or already deleted", "uid", uid)
		return ctrl.Result{}, nil
	}

	logger.Info("🗑️ Dashboard deleted from Grafana Cloud", "uid", uid)
	return ctrl.Result{}, nil
}

func (r *GrafanaDashboardReconciler) periodicOrphanedDashboardCleanup(ctx context.Context, interval time.Duration) {
	logger := log.FromContext(ctx).WithName("periodic-orphaned-cleanup")
	for {
		r.cleanupOrphanedDashboards(ctx, logger)
		time.Sleep(interval)
	}
}

func (r *GrafanaDashboardReconciler) cleanupOrphanedDashboards(ctx context.Context, logger logr.Logger) {
	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	clusterID := os.Getenv("CLUSTER_ID")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return
	}
	if clusterID == "" {
		logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set")
		return
	}

	// 1. List all dashboards in Grafana Cloud
	listURL := fmt.Sprintf("%s/api/search?type=dash-db&limit=5000", strings.TrimSuffix(grafanaURL, "/"))
	httpReq, _ := http.NewRequest("GET", listURL, nil)
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		logger.Error(err, "Failed to list dashboards from Grafana Cloud")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		logger.Error(
			fmt.Errorf("unexpected status code: %d", resp.StatusCode),
			"Failed to list dashboards from Grafana Cloud",
		)
		return
	}

	body, _ := io.ReadAll(resp.Body)
	var dashboardList []map[string]any
	if err := json.Unmarshal(body, &dashboardList); err != nil {
		logger.Error(err, "Failed to parse dashboard list from Grafana Cloud")
		return
	}

	// 2. Build a set of UIDs for operator-created dashboards in Grafana Cloud (same cluster only)
	operatorDashboardUIDs := make(map[string]struct{})
	for _, dashboard := range dashboardList {
		// Check if dashboard has the operator label
		if tags, ok := dashboard["tags"].([]any); ok {
			isOperatorCreated := false
			isSameCluster := false
			for _, tag := range tags {
				if tag == "createdby:operator" {
					isOperatorCreated = true
				}
				if tag == "cluster:"+clusterID {
					isSameCluster = true
				}
			}
			if !isOperatorCreated {
				continue
			}
			// Only consider dashboards from the same cluster
			if !isSameCluster {
				continue
			}
		} else {
			continue
		}

		if uid, ok := dashboard["uid"].(string); ok {
			operatorDashboardUIDs[uid] = struct{}{}
		}
	}

	if len(operatorDashboardUIDs) == 0 {
		logger.Info("No operator-created dashboards found in Grafana Cloud")
		return
	}

	// 3. List all GrafanaDashboard resources in the cluster
	var dashboards monitoringv1alpha1.GrafanaDashboardList
	if err := r.List(ctx, &dashboards); err != nil {
		logger.Error(err, "Failed to list GrafanaDashboard resources in cluster")
		return
	}

	// 4. Build a set of UIDs for existing GrafanaDashboard resources
	clusterUIDs := make(map[string]struct{})
	for _, d := range dashboards.Items {
		uid := grafanautil.GenerateStableUID(d.Namespace, d.Name)
		clusterUIDs[uid] = struct{}{}
	}

	// 5. For each operator-created dashboard in Grafana Cloud, delete if not present in cluster
	for uid := range operatorDashboardUIDs {
		if _, exists := clusterUIDs[uid]; exists {
			continue
		}
		// Delete orphaned dashboard
		deleteURL := fmt.Sprintf("%s/api/dashboards/uid/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
		delReq, _ := http.NewRequest("DELETE", deleteURL, nil)
		delReq.Header.Set("Authorization", "Bearer "+apiKey)
		delResp, err := http.DefaultClient.Do(delReq)
		if err != nil {
			logger.Error(err, "Failed to delete orphaned dashboard from Grafana Cloud", "uid", uid)
			continue
		}
		delResp.Body.Close()
		logger.Info("Deleted orphaned dashboard from Grafana Cloud", "uid", uid)
	}
}

// computeDashboardHash returns a SHA256 hash of the dashboard JSON map.
// Used to detect spec changes and skip unnecessary Grafana API calls.
func computeDashboardHash(dashboard map[string]any) string {
	b, _ := json.Marshal(dashboard)
	h := sha256.Sum256(b)
	return fmt.Sprintf("%x", h[:])
}

func (r *GrafanaDashboardReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use AnnotationChangedPredicate OR GenerationChangedPredicate so that both
	// spec changes and annotation changes (e.g. force-sync) trigger a reconcile.
	err := ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaDashboard{}).
		WithEventFilter(predicate.Or(
			predicate.GenerationChangedPredicate{},
			predicate.AnnotationChangedPredicate{},
		)).
		Complete(r)
	if err != nil {
		return err
	}

	// Start periodic orphaned dashboard cleanup
	intervalStr := os.Getenv("GRAFANA_OPERATOR_RECONCILE_INTERVAL")
	interval := time.Hour // default 1h
	if intervalStr != "" {
		if d, err := time.ParseDuration(intervalStr); err == nil {
			interval = d
		} else if mins, err := strconv.Atoi(intervalStr); err == nil {
			interval = time.Duration(mins) * time.Minute
		}
	}
	go r.periodicOrphanedDashboardCleanup(context.Background(), interval)

	return nil
}
