package controller

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

type GrafanaAlertRuleReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *GrafanaAlertRuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("alert-reconciler")

	var alert monitoringv1alpha1.GrafanaAlertRule
	if err := r.Get(ctx, req.NamespacedName, &alert); err != nil {
		if errors.IsNotFound(err) {
			return handleAlertDelete(ctx, req)
		}
		logger.Error(err, "unable to fetch GrafanaAlertRule")
		return ctrl.Result{}, err
	}

	if alert.Spec.DryRun {
		logger.Info("🧪 Dry run enabled, skipping creation", "GrafanaAlertRule", req.NamespacedName)
		return ctrl.Result{}, nil
	}

	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	clusterID := os.Getenv("CLUSTER_ID")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return ctrl.Result{}, nil
	}
	if clusterID == "" {
		logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set, refusing to create/update alert")
		return ctrl.Result{}, nil
	}

	folderID, folderUID, err := grafanautil.ResolveOrCreateFolderUID(ctx, grafanaURL, apiKey, alert.Spec.Folder)
	if err != nil {
		logger.Error(err, "❌ Failed to resolve or create folder")
		return ctrl.Result{}, nil
	}
	if alert.Status.FolderUID != folderUID {
		alert.Status.FolderUID = folderUID
		if err := r.Status().Update(ctx, &alert); err != nil {
			logger.Error(err, "⚠️ Failed to update FolderUID in status")
			return ctrl.Result{}, nil
		}
		logger.Info("📁 Folder UID updated in status", "folderID", folderID, "folderUID", folderUID)
	}

	uid := grafanautil.GenerateStableUID(req.Namespace, req.Name)
	group := sanitizeGroupName(firstNonEmpty(alert.Spec.Group, alert.Name))

	labels := map[string]string{"createdby": "operator"}
	if clusterID != "" {
		labels["cluster"] = clusterID
	}
	maps.Copy(labels, alert.Spec.Labels)
	annotations := alert.Spec.Annotations

	// Parse interval for use in the rule group API call
	var intervalSeconds int64 = 60 // default 60s
	if alert.Spec.Interval != "" {
		intervalDuration, err := time.ParseDuration(alert.Spec.Interval)
		if err != nil {
			logger.Error(err, "❌ Invalid interval format, must be a Go duration string e.g. 1m, 30s", "interval", alert.Spec.Interval)
			return ctrl.Result{}, nil
		}
		intervalSeconds = int64(intervalDuration.Seconds())
	}

	// Individual rule payload — note: interval is a group-level field, NOT a rule-level field.
	// The Grafana provisioning API uses "ruleGroup" (not "group") for the group name.
	payload := map[string]any{
		"uid":          uid,
		"title":        alert.Spec.Title,
		"ruleGroup":    group,
		"condition":    alert.Spec.Condition,
		"folderUID":    folderUID,
		"noDataState":  alert.Spec.NoDataState,
		"execErrState": alert.Spec.ExecErrState,
		"for":          alert.Spec.For,
		"annotations":  annotations,
		"labels":       labels,
		"data":         alert.Spec.Data,
	}

	if alert.Spec.Pause {
		payload["isPaused"] = true
	}
	if ns := alert.Spec.NotificationSettings; ns != nil && ns.Receiver != "" {
		payload["notificationSettings"] = map[string]string{"receiver": ns.Receiver}
	}

	hash := computeSHA1(payload)
	forceSync := alert.Annotations["force-sync"]
	forceSyncTriggered := forceSync != "" && forceSync != alert.Status.LastForceSyncAnnotation
	if alert.Status.AlertHash == hash && !forceSyncTriggered {
		logger.Info("🔁 No change in alert rule, skipping sync")
		return ctrl.Result{}, nil
	}
	if forceSyncTriggered {
		logger.Info("🔄 Force-sync annotation detected, re-syncing alert rule")
	}

	logger.Info("↗️ Sending alert rule to Grafana", "payload", payload)

	body, _ := json.Marshal(payload)
	baseURL := strings.TrimSuffix(grafanaURL, "/")

	// First try to get the existing alert
	getURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", baseURL, uid)
	getReq, _ := http.NewRequest("GET", getURL, nil)
	getReq.Header.Set("Authorization", "Bearer "+apiKey)

	var httpReq *http.Request
	getResp, err := http.DefaultClient.Do(getReq)
	if err == nil {
		defer getResp.Body.Close()
		if getResp.StatusCode == 200 {
			// Parse existing alert for ownership
			var existing map[string]any
			if err := json.NewDecoder(getResp.Body).Decode(&existing); err == nil {
				if lbls, ok := existing["labels"].(map[string]any); ok {
					if cb, ok := lbls["createdby"].(string); ok && cb == "operator" {
						if cl, ok := lbls["cluster"].(string); ok && cl != clusterID {
							logger.Info("⚠️ Skipping update: remote alert belongs to different cluster",
								"remoteCluster", cl,
								"thisCluster", clusterID)
							return ctrl.Result{}, nil
						}
					}
				}
			}
			// Alert exists and ownership is OK → PUT
			reqURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", baseURL, uid)
			httpReq, _ = http.NewRequest("PUT", reqURL, bytes.NewReader(body))
		} else {
			// Alert doesn't exist, use POST to create
			reqURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules", baseURL)
			httpReq, _ = http.NewRequest("POST", reqURL, bytes.NewReader(body))
		}
	} else {
		// Error occurred, use POST to create
		reqURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules", baseURL)
		httpReq, _ = http.NewRequest("POST", reqURL, bytes.NewReader(body))
	}

	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		logger.Error(err, "❌ Grafana API call failed")
		return ctrl.Result{}, nil
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	logger.Info("📥 Grafana response", "status", resp.Status, "body", string(respBody))

	if resp.StatusCode >= 300 {
		logger.Error(fmt.Errorf("Grafana API error"), "❌ Alert rejected", "payload", string(body))
		return ctrl.Result{}, nil
	}

	// Set the rule group interval — interval is a group-level field in Grafana.
	// After the rule is created/updated, we patch the group's intervalSeconds.
	if err := setRuleGroupInterval(ctx, grafanaURL, apiKey, folderUID, group, intervalSeconds, logger); err != nil {
		logger.Error(err, "⚠️ Alert created but failed to set rule group interval")
		// Don't fail the whole reconcile — the alert was created successfully.
	}

	alert.Status.AlertHash = hash
	if forceSyncTriggered {
		alert.Status.LastForceSyncAnnotation = forceSync
	}
	if err := r.Status().Update(ctx, &alert); err != nil {
		logger.Error(err, "⚠️ Failed to update alert status")
		return ctrl.Result{}, nil
	}

	logger.Info("✅ Alert rule synced", "GrafanaAlertRule", req.NamespacedName)
	return ctrl.Result{}, nil
}

func handleAlertDelete(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("alert-deleter")

	if os.Getenv("TEST_LOCAL_ALERT_FILE") != "" {
		logger.Info("🧪 Dry run enabled, skipping delete")
		return ctrl.Result{}, nil
	}

	uid := grafanautil.GenerateStableUID(req.Namespace, req.Name)
	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	clusterID := os.Getenv("CLUSTER_ID")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return ctrl.Result{}, nil
	}
	if clusterID == "" {
		logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set, refusing to delete alert")
		return ctrl.Result{}, nil
	}

	// Get alert details to check ownership
	getURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
	getReq, _ := http.NewRequest("GET", getURL, nil)
	getReq.Header.Set("Authorization", "Bearer "+apiKey)

	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil || getResp.StatusCode != 200 {
		logger.Info("⚠️ Alert not found or failed to fetch, skipping delete", "uid", uid)
		return ctrl.Result{}, nil
	}
	defer getResp.Body.Close()

	var existingAlert map[string]any
	body, _ := io.ReadAll(getResp.Body)
	if err := json.Unmarshal(body, &existingAlert); err != nil {
		logger.Error(err, "❌ Failed to parse alert response")
		return ctrl.Result{}, nil
	}

	labels, ok := existingAlert["labels"].(map[string]any)
	if !ok {
		logger.Info("⚠️ Skipping delete: alert has no labels", "uid", uid)
		return ctrl.Result{}, nil
	}

	// Check if alert was created by operator
	isOperatorCreated := labels["createdby"] == "operator"
	if !isOperatorCreated {
		logger.Info("⚠️ Skipping delete: not created by operator", "uid", uid)
		return ctrl.Result{}, nil
	}

	// Check if alert belongs to this cluster
	if clusterLabel, exists := labels["cluster"]; !exists || clusterLabel != clusterID {
		logger.Info("⚠️ Skipping delete: alert belongs to different cluster or has no cluster label",
			"uid", uid,
			"cluster", clusterLabel)
		return ctrl.Result{}, nil
	}

	// Delete the alert
	deleteURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
	delReq, _ := http.NewRequest("DELETE", deleteURL, nil)
	delReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		logger.Error(err, "❌ Failed to delete alert")
		return ctrl.Result{}, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		logger.Info("⚠️ Alert not found or already deleted", "uid", uid)
		return ctrl.Result{}, nil
	}

	logger.Info("🗑️ Alert deleted from Grafana Cloud", "uid", uid)
	return ctrl.Result{}, nil
}

func (r *GrafanaAlertRuleReconciler) periodicOrphanedAlertCleanup(ctx context.Context, interval time.Duration) {
	logger := log.FromContext(ctx).WithName("periodic-orphaned-cleanup")
	for {
		r.cleanupOrphanedAlerts(ctx, logger)
		time.Sleep(interval)
	}
}

func (r *GrafanaAlertRuleReconciler) cleanupOrphanedAlerts(ctx context.Context, logger logr.Logger) {
	grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
	apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
	clusterID := os.Getenv("CLUSTER_ID")
	if grafanaURL == "" || apiKey == "" {
		logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
		return
	}
	if clusterID == "" {
		logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set, refusing alerts cleanup")
		return
	}

	// 1. List all alerts in Grafana Cloud
	listURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules", strings.TrimSuffix(grafanaURL, "/"))
	httpReq, _ := http.NewRequest("GET", listURL, nil)
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		logger.Error(err, "Failed to list alerts from Grafana Cloud")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		logger.Error(fmt.Errorf("unexpected status code: %d", resp.StatusCode), "Failed to list alerts from Grafana Cloud")
		return
	}

	body, _ := io.ReadAll(resp.Body)
	var alertList []map[string]any
	if err := json.Unmarshal(body, &alertList); err != nil {
		logger.Error(err, "Failed to parse alert list from Grafana Cloud")
		return
	}

	// 2. Build a set of UIDs for operator-created alerts in Grafana Cloud (same cluster only)
	operatorAlertUIDs := make(map[string]struct{})
	for _, alert := range alertList {
		labels, ok := alert["labels"].(map[string]any)
		if !ok {
			continue
		}

		// Check if alert was created by operator
		isOperatorCreated := false
		if createdBy, ok := labels["createdby"].(string); ok && createdBy == "operator" {
			isOperatorCreated = true
		}
		if !isOperatorCreated {
			continue
		}

		// Check if alert belongs to this cluster
		if clusterLabel, ok := labels["cluster"].(string); !ok || clusterLabel != clusterID {
			logger.Info("⚠️ Skipping cleanup: alert belongs to different cluster or has no cluster label",
				"alert", alert["title"],
				"cluster", clusterLabel)
			continue
		}

		if uid, ok := alert["uid"].(string); ok {
			operatorAlertUIDs[uid] = struct{}{}
		}
	}

	if len(operatorAlertUIDs) == 0 {
		logger.Info("No operator-created alerts found in Grafana Cloud")
		return
	}

	// 3. List all GrafanaAlertRule resources in the cluster
	var alertRules monitoringv1alpha1.GrafanaAlertRuleList
	if err := r.List(ctx, &alertRules); err != nil {
		logger.Error(err, "Failed to list GrafanaAlertRule resources in cluster")
		return
	}

	// 4. Build a set of UIDs for existing GrafanaAlertRule resources
	clusterUIDs := make(map[string]struct{})
	for _, ar := range alertRules.Items {
		uid := grafanautil.GenerateStableUID(ar.Namespace, ar.Name)
		clusterUIDs[uid] = struct{}{}
	}

	// 5. For each operator-created alert in Grafana Cloud, delete if not present in cluster
	for uid := range operatorAlertUIDs {
		if _, exists := clusterUIDs[uid]; exists {
			continue
		}

		// Get alert details one more time before deletion to verify ownership
		getURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
		getReq, _ := http.NewRequest("GET", getURL, nil)
		getReq.Header.Set("Authorization", "Bearer "+apiKey)

		getResp, err := http.DefaultClient.Do(getReq)
		if err != nil || getResp.StatusCode != 200 {
			logger.Info("⚠️ Alert not found or failed to fetch, skipping delete", "uid", uid)
			continue
		}

		var alertDetails map[string]any
		body, _ := io.ReadAll(getResp.Body)
		if err := json.Unmarshal(body, &alertDetails); err != nil {
			logger.Error(err, "Failed to parse alert details", "uid", uid)
			continue
		}
		getResp.Body.Close()

		labels, ok := alertDetails["labels"].(map[string]any)
		if !ok {
			logger.Info("⚠️ Skipping delete: alert has no labels", "uid", uid)
			continue
		}

		// Double check ownership before deletion
		isOperatorCreated := labels["createdby"] == "operator"
		if !isOperatorCreated {
			logger.Info("⚠️ Skipping delete: not created by operator", "uid", uid)
			continue
		}

		if clusterLabel, exists := labels["cluster"]; !exists || clusterLabel != clusterID {
			logger.Info("⚠️ Skipping delete: alert belongs to different cluster or has no cluster label",
				"uid", uid,
				"cluster", clusterLabel)
			continue
		}

		// Delete orphaned alert
		deleteURL := fmt.Sprintf("%s/api/v1/provisioning/alert-rules/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
		delReq, _ := http.NewRequest("DELETE", deleteURL, nil)
		delReq.Header.Set("Authorization", "Bearer "+apiKey)
		delResp, err := http.DefaultClient.Do(delReq)
		if err != nil {
			logger.Error(err, "Failed to delete orphaned alert from Grafana Cloud", "uid", uid)
			continue
		}
		delResp.Body.Close()
		logger.Info("Deleted orphaned alert from Grafana Cloud", "uid", uid)
	}
}

// setRuleGroupInterval updates the intervalSeconds of the named rule group under folderUID.
// Grafana's provisioning API: PUT /api/v1/provisioning/folder/{folderUID}/rule-groups/{group}
// requires the full group body including existing rules, so we GET first then PATCH the interval.
func setRuleGroupInterval(ctx context.Context, grafanaURL, apiKey, folderUID, group string, intervalSeconds int64, logger logr.Logger) error {
	baseURL := strings.TrimSuffix(grafanaURL, "/")
	groupURL := fmt.Sprintf("%s/api/v1/provisioning/folder/%s/rule-groups/%s", baseURL, folderUID, group)

	// GET the current group
	getReq, _ := http.NewRequestWithContext(ctx, "GET", groupURL, nil)
	getReq.Header.Set("Authorization", "Bearer "+apiKey)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		return fmt.Errorf("GET rule group failed: %w", err)
	}
	defer getResp.Body.Close()

	if getResp.StatusCode == 404 {
		// Group not created yet (rule POST may not have committed) — will be retried next reconcile
		logger.Info("⚠️ Rule group not found yet, interval will be set on next reconcile", "group", group)
		return nil
	}
	if getResp.StatusCode != 200 {
		body, _ := io.ReadAll(getResp.Body)
		return fmt.Errorf("GET rule group returned %d: %s", getResp.StatusCode, string(body))
	}

	var groupBody map[string]any
	if err := json.NewDecoder(getResp.Body).Decode(&groupBody); err != nil {
		return fmt.Errorf("failed to decode rule group: %w", err)
	}

	// Only update if interval is different
	if existing, ok := groupBody["intervalSeconds"].(float64); ok && int64(existing) == intervalSeconds {
		return nil // already correct
	}

	groupBody["intervalSeconds"] = intervalSeconds

	putBody, _ := json.Marshal(groupBody)
	putReq, _ := http.NewRequestWithContext(ctx, "PUT", groupURL, bytes.NewReader(putBody))
	putReq.Header.Set("Authorization", "Bearer "+apiKey)
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		return fmt.Errorf("PUT rule group failed: %w", err)
	}
	defer putResp.Body.Close()

	if putResp.StatusCode >= 300 {
		body, _ := io.ReadAll(putResp.Body)
		return fmt.Errorf("PUT rule group returned %d: %s", putResp.StatusCode, string(body))
	}

	logger.Info("⏱️ Rule group interval updated", "group", group, "intervalSeconds", intervalSeconds)
	return nil
}

func (r *GrafanaAlertRuleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	err := ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaAlertRule{}).
		WithEventFilter(predicate.Or(
			predicate.GenerationChangedPredicate{},
			predicate.AnnotationChangedPredicate{},
		)).
		Complete(r)
	if err != nil {
		return err
	}

	// Start periodic orphaned alert cleanup
	intervalStr := os.Getenv("GRAFANA_OPERATOR_RECONCILE_INTERVAL")
	interval := time.Hour // default 1h
	if intervalStr != "" {
		if d, err := time.ParseDuration(intervalStr); err == nil {
			interval = d
		} else if mins, err := strconv.Atoi(intervalStr); err == nil {
			interval = time.Duration(mins) * time.Minute
		}
	}
	go r.periodicOrphanedAlertCleanup(context.Background(), interval)

	return nil
}

func computeSHA1(data any) string {
	b, _ := json.Marshal(data)
	h := sha1.Sum(b)
	return fmt.Sprintf("%x", h[:])
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func sanitizeGroupName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, " ", "-")
	name = strings.ReplaceAll(name, "/", "-")
	name = strings.ReplaceAll(name, "\\", "-")
	name = strings.ReplaceAll(name, "_", "-")
	name = strings.ReplaceAll(name, ".", "-")
	if len(name) > 100 {
		name = name[:100]
	}
	if name == "" {
		return "default-group"
	}
	return name
}
