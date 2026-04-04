package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

type GrafanaSLOReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *GrafanaSLOReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("slo-reconciler")

	var slo monitoringv1alpha1.GrafanaSLO
	if err := r.Get(ctx, req.NamespacedName, &slo); err != nil {
		if apierrors.IsNotFound(err) {
			// SLO CR was deleted, check if we need to delete from Grafana
			grafanaURL := os.Getenv("GRAFANA_CLOUD_URL")
			apiKey := os.Getenv("GRAFANA_CLOUD_API_KEY")
			clusterID := os.Getenv("CLUSTER_ID")
			if grafanaURL == "" || apiKey == "" {
				logger.Error(fmt.Errorf("missing config"), "GRAFANA_CLOUD_URL and/or GRAFANA_CLOUD_API_KEY not set")
				return ctrl.Result{}, nil
			}
			if clusterID == "" {
				logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set, refusing to delete SLO")
				return ctrl.Result{}, nil
			}

			// Generate the same UID that would have been used for this SLO
			hash := sha256.Sum256([]byte(req.NamespacedName.String()))
			uid := hex.EncodeToString(hash[:12])[:20]

			// Check if SLO exists in Grafana and belongs to this cluster
			exists, err := checkSLOExists(grafanaURL, apiKey, uid)
			if err != nil {
				logger.Error(err, "failed to check if SLO exists during deletion")
				return ctrl.Result{}, err
			}

			if exists {
				// Get SLO details to check cluster ownership
				getURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s",
					strings.TrimSuffix(grafanaURL, "/"), uid)
				getReq, _ := http.NewRequest("GET", getURL, nil)
				getReq.Header.Set("Authorization", "Bearer "+apiKey)

				getResp, err := http.DefaultClient.Do(getReq)
				if err != nil || getResp.StatusCode != 200 {
					logger.Info("⚠️ SLO not found or failed to fetch, skipping delete", "uid", uid)
					return ctrl.Result{}, nil
				}
				defer getResp.Body.Close()

				// Parse SLO to check labels
				body, _ := io.ReadAll(getResp.Body)
				var sloObj map[string]any
				if err := json.Unmarshal(body, &sloObj); err != nil {
					logger.Error(err, "❌ Failed to parse Grafana SLO response")
					return ctrl.Result{}, nil
				}

				// Check if SLO was created by operator and belongs to this cluster
				labels, ok := sloObj["labels"].([]any)
				if !ok {
					logger.Info("⚠️ Skipping delete: SLO has no labels")
					return ctrl.Result{}, nil
				}

				isOperatorCreated := false
				isSameCluster := false
				for _, label := range labels {
					labelMap, ok := label.(map[string]any)
					if !ok {
						continue
					}
					if key, ok := labelMap["key"].(string); ok && key == "createdby" {
						if value, ok := labelMap["value"].(string); ok && value == "operator" {
							isOperatorCreated = true
						}
					}
					if key, ok := labelMap["key"].(string); ok && key == "cluster" {
						if value, ok := labelMap["value"].(string); ok && value == clusterID {
							isSameCluster = true
						}
					}
				}

				if !isOperatorCreated {
					logger.Info("⚠️ Skipping delete: not created by operator")
					return ctrl.Result{}, nil
				}

				// Check if SLO belongs to this cluster
				if clusterID == "" {
					logger.Error(fmt.Errorf("missing config"), "❌ CLUSTER_ID not set, refusing to delete SLO")
					return ctrl.Result{}, nil
				}
				if !isSameCluster {
					logger.Info("⚠️ Skipping delete: SLO belongs to different cluster",
						"cluster", clusterID)
					return ctrl.Result{}, nil
				}

				// Delete the SLO from Grafana
				deleteURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s",
					strings.TrimSuffix(grafanaURL, "/"), uid)
				req, _ := http.NewRequest("DELETE", deleteURL, nil)
				req.Header.Set("Authorization", "Bearer "+apiKey)

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					logger.Error(err, "failed to delete SLO from Grafana")
					return ctrl.Result{}, err
				}
				defer resp.Body.Close()

				if resp.StatusCode >= 300 {
					body, _ := io.ReadAll(resp.Body)
					logger.Error(fmt.Errorf("DELETE failed: %s", string(body)), "failed to delete SLO from Grafana")
					return ctrl.Result{}, fmt.Errorf("DELETE failed: %s", string(body))
				}

				logger.Info("🗑️ Deleted SLO from Grafana", "uid", uid)
			}

			return ctrl.Result{}, nil
		}
		logger.Error(err, "unable to fetch GrafanaSLO")
		return ctrl.Result{}, err
	}

	if slo.Spec.DryRun {
		logger.Info("🧪 Dry run enabled, skipping SLO creation", "slo", slo.Name)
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
		logger.Error(fmt.Errorf("missing config"), "CLUSTER_ID not set, refusing to create/update SLO")
		return ctrl.Result{}, nil
	}

	// Generate a shorter UID (max 21 chars) using only alphanumeric characters
	hash := sha256.Sum256([]byte(req.NamespacedName.String()))
	// Take first 12 bytes and convert to hex (will give us 24 chars)
	uid := hex.EncodeToString(hash[:12])
	// Truncate to 20 chars to meet the length requirement
	uid = uid[:20]
	logger.Info("🔑 Generated UID", "uid", uid)

	// Convert labels to the format expected by the API
	labels := make([]map[string]string, 0)
	// Add operator label first
	labels = append(labels, map[string]string{"key": "createdby", "value": "operator"})
	// Add cluster label if CLUSTER_ID is set
	if clusterID != "" {
		labels = append(labels, map[string]string{"key": "cluster", "value": clusterID})
	}
	// Add user-defined labels
	for k, v := range slo.Spec.Labels {
		labels = append(labels, map[string]string{"key": k, "value": v})
	}

	// Convert target from percentage to decimal (e.g., 99.9 -> 0.999)
	target := slo.Spec.Target / 100.0

	// Create the SLO payload according to the API schema
	sloPayload := map[string]any{
		"uuid":        uid,
		"name":        slo.Spec.Title,
		"description": slo.Spec.Description,
		"labels":      labels,
		"objectives": []map[string]any{
			{
				"value":  target,
				"window": slo.Spec.TimeWindow,
			},
		},
		"query": map[string]any{
			"type": slo.Spec.Indicator.Type,
			"ratio": map[string]any{
				"successMetric": map[string]any{
					"prometheusMetric": cleanPrometheusQuery(slo.Spec.Indicator.Params["good"]),
					"type":             "query",
				},
				"totalMetric": map[string]any{
					"prometheusMetric": cleanPrometheusQuery(slo.Spec.Indicator.Params["total"]),
					"type":             "query",
				},
			},
		},
		"destinationDatasource": map[string]any{
			"type": "prometheus",
			"uid":  slo.Spec.Indicator.Source,
		},
	}

	// Add alert configuration if enabled
	if slo.Spec.Alert != nil && !slo.Spec.DisableAlert {
		alerting := map[string]any{
			"annotations": []map[string]string{},
			"labels":      []map[string]string{},
		}
		if len(slo.Spec.Alert.BurnRateRules) > 0 {
			alerting["fastBurn"] = map[string]any{
				"annotations": []map[string]string{},
				"labels":      []map[string]string{},
			}
			alerting["slowBurn"] = map[string]any{
				"annotations": []map[string]string{},
				"labels":      []map[string]string{},
			}
		}
		sloPayload["alerting"] = alerting
	}

	payloadBytes, err := json.Marshal(sloPayload)
	if err != nil {
		logger.Error(err, "failed to marshal SLO payload")
		return ctrl.Result{}, err
	}

	payloadHash := sha256.Sum256(payloadBytes)
	payloadHashStr := hex.EncodeToString(payloadHash[:])
	const hashKey = "grafana-operator.io/hash"

	const forceSyncKey = "force-sync"
	forceSync := slo.Annotations[forceSyncKey]
	forceSyncTriggered := forceSync != "" && forceSync != slo.Status.LastForceSyncAnnotation
	if slo.Annotations != nil && slo.Annotations[hashKey] == payloadHashStr && slo.Status.Synced && !forceSyncTriggered {
		logger.Info("♻️ No change in spec or hash, skipping reconcile")
		return ctrl.Result{}, nil
	}
	if forceSyncTriggered {
		logger.Info("🔄 Force-sync annotation detected, re-syncing SLO")
	}

	exists, err := checkSLOExists(grafanaURL, apiKey, uid)
	if err != nil {
		logger.Error(err, "failed to check if SLO exists")
		return ctrl.Result{}, err
	}

	if exists {
		// Ownership check
		getURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s", strings.TrimSuffix(grafanaURL, "/"), uid)
		req, _ := http.NewRequest("GET", getURL, nil)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err == nil && resp.StatusCode == 200 {
			defer resp.Body.Close()
			var obj map[string]any
			if json.NewDecoder(resp.Body).Decode(&obj) == nil {
				if arr, ok := obj["labels"].([]any); ok {
					op := false
					same := false
					for _, it := range arr {
						m, _ := it.(map[string]any)
						if k, _ := m["key"].(string); k == "createdby" && m["value"] == "operator" {
							op = true
						}
						if k, _ := m["key"].(string); k == "cluster" && m["value"] == clusterID {
							same = true
						}
					}
					if op && !same {
						logger.Info("⚠️ Skipping SLO update: belongs to different cluster", "uid", uid)
						return ctrl.Result{}, nil
					}
				}
			}
		}
		if err := updateSLOInGrafana(grafanaURL, apiKey, uid, payloadBytes); err != nil {
			logger.Error(err, "Failed to update SLO in Grafana", "uid", uid)
			return ctrl.Result{}, err
		}
		logger.Info("✏️ Updated SLO in Grafana", "uid", uid)
	} else {
		err = createSLOInGrafana(grafanaURL, apiKey, payloadBytes)
		if err != nil {
			logger.Error(err, "Failed to create SLO in Grafana", "uid", uid)
		} else {
			logger.Info("🆕 Created new SLO in Grafana", "uid", uid)
		}
	}
	if err != nil {
		logger.Error(err, "failed to sync SLO")
		// Update status to reflect the error
		slo.Status.Synced = false
		slo.Status.Message = fmt.Sprintf("Failed to sync: %v", err)
		slo.Status.LastSync = metav1.Now()
		if err := r.Status().Update(ctx, &slo); err != nil {
			logger.Error(err, "failed to update SLO status")
		}
		// Return error without requeue
		return ctrl.Result{}, nil
	}

	slo.Status.Synced = true
	slo.Status.Message = "Successfully synced to Grafana"
	slo.Status.LastSync = metav1.Now()
	if forceSyncTriggered {
		slo.Status.LastForceSyncAnnotation = forceSync
	}

	if err := r.Status().Update(ctx, &slo); err != nil {
		logger.Error(err, "failed to update SLO status")
	}

	if slo.Annotations == nil {
		slo.Annotations = map[string]string{}
	}
	slo.Annotations[hashKey] = payloadHashStr
	if err := r.Update(ctx, &slo); err != nil {
		logger.Error(err, "failed to update hash annotation")
	}

	return ctrl.Result{}, nil
}

// Helper functions without receiver since they don't use it
func checkSLOExists(url, apiKey, uid string) (bool, error) {
	getURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s", strings.TrimSuffix(url, "/"), uid)
	req, _ := http.NewRequest("GET", getURL, nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return resp.StatusCode == 200, nil
}

func createSLOInGrafana(url, apiKey string, payload []byte) error {
	postURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo", strings.TrimSuffix(url, "/"))
	req, _ := http.NewRequest("POST", postURL, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("POST failed: %s", string(body))
	}
	return nil
}

func updateSLOInGrafana(url, apiKey, uid string, payload []byte) error {
	putURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s", strings.TrimSuffix(url, "/"), uid)
	req, _ := http.NewRequest("PUT", putURL, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("PUT failed: %s", string(body))
	}
	return nil
}

func (r *GrafanaSLOReconciler) periodicOrphanedSLOCleanup(ctx context.Context, interval time.Duration) {
	logger := log.FromContext(ctx).WithName("periodic-orphaned-cleanup")
	for {
		r.cleanupOrphanedSLOs(ctx, logger)
		time.Sleep(interval)
	}
}

func (r *GrafanaSLOReconciler) cleanupOrphanedSLOs(ctx context.Context, logger logr.Logger) {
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

	// 1. List all SLOs in Grafana Cloud
	listURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo", strings.TrimSuffix(grafanaURL, "/"))
	httpReq, _ := http.NewRequest("GET", listURL, nil)
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		logger.Error(err, "Failed to list SLOs from Grafana Cloud")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		logger.Error(
			fmt.Errorf("unexpected status code: %d, body: %s", resp.StatusCode, string(body)),
			"Failed to list SLOs from Grafana Cloud")
		return
	}

	body, _ := io.ReadAll(resp.Body)
	logger.Info("Raw API response", "response", string(body))

	var response struct {
		SLOs []map[string]any `json:"slos"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		logger.Error(err, "Failed to parse SLO list from Grafana Cloud")
		return
	}

	logger.Info("Found SLOs in Grafana", "count", len(response.SLOs))

	// 2. Build a set of UIDs for operator-created SLOs in Grafana Cloud (same cluster only)
	operatorSLOUIDs := make(map[string]struct{})
	for _, slo := range response.SLOs {
		logger.Info("Processing SLO", "slo", slo)
		labels, ok := slo["labels"].([]any)
		if !ok {
			logger.Info("SLO has no labels or invalid format", "slo", slo)
			continue
		}

		isOperatorCreated := false
		isSameCluster := false
		for _, label := range labels {
			labelMap, ok := label.(map[string]any)
			if !ok {
				continue
			}
			if key, ok := labelMap["key"].(string); ok && key == "createdby" {
				if value, ok := labelMap["value"].(string); ok && value == "operator" {
					isOperatorCreated = true
				}
			}
			if key, ok := labelMap["key"].(string); ok && key == "cluster" {
				if value, ok := labelMap["value"].(string); ok && value == clusterID {
					isSameCluster = true
				}
			}
		}

		if !isOperatorCreated {
			logger.Info("SLO not created by operator", "slo", slo)
			continue
		}
		// Only consider SLOs from the same cluster
		if !isSameCluster {
			logger.Info("SLO belongs to different cluster", "slo", slo)
			continue
		}

		uid, ok := slo["uuid"].(string)
		if !ok {
			logger.Info("SLO has no uuid or invalid format", "slo", slo)
			continue
		}
		operatorSLOUIDs[uid] = struct{}{}
		logger.Info("Found operator-created SLO", "uid", uid)
	}

	logger.Info("Found operator-created SLOs", "count", len(operatorSLOUIDs))

	// 3. Get all SLOs from the cluster
	var slos monitoringv1alpha1.GrafanaSLOList
	if err := r.List(ctx, &slos); err != nil {
		logger.Error(err, "Failed to list SLOs from cluster")
		return
	}

	logger.Info("Found SLOs in cluster", "count", len(slos.Items))

	// 4. Build a set of UIDs for SLOs in the cluster
	clusterSLOUIDs := make(map[string]struct{})
	for _, slo := range slos.Items {
		// Generate UID using the same method as in Reconcile
		hash := sha256.Sum256(fmt.Appendf(nil, "%s/%s", slo.Namespace, slo.Name))
		uid := hex.EncodeToString(hash[:12])[:20]
		clusterSLOUIDs[uid] = struct{}{}
		logger.Info("Found cluster SLO", "uid", uid, "name", slo.Name, "namespace", slo.Namespace)
	}

	// 5. Delete orphaned SLOs
	for uid := range operatorSLOUIDs {
		if _, exists := clusterSLOUIDs[uid]; !exists {
			logger.Info("Found orphaned SLO, attempting deletion", "uid", uid)
			deleteURL := fmt.Sprintf("%s/api/plugins/grafana-slo-app/resources/v1/slo/%s",
				strings.TrimSuffix(grafanaURL, "/"), uid)
			delReq, _ := http.NewRequest("DELETE", deleteURL, nil)
			delReq.Header.Set("Authorization", "Bearer "+apiKey)

			delResp, err := http.DefaultClient.Do(delReq)
			if err != nil {
				logger.Error(err, "Failed to delete orphaned SLO", "uid", uid)
				continue
			}
			delResp.Body.Close()

			if delResp.StatusCode >= 300 {
				logger.Error(
					fmt.Errorf("unexpected status code: %d", delResp.StatusCode),
					"Failed to delete orphaned SLO",
					"uid", uid)
				continue
			}

			logger.Info("🗑️ Deleted orphaned SLO", "uid", uid)
		}
	}
}

func (r *GrafanaSLOReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Fire on spec changes (generation bump) OR annotation changes (force-sync).
	// Status-only updates are still filtered out because neither condition matches.
	go r.periodicOrphanedSLOCleanup(context.Background(), time.Hour)

	return ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaSLO{}).
		WithEventFilter(predicate.Or(
			predicate.GenerationChangedPredicate{},
			predicate.AnnotationChangedPredicate{},
		)).
		Complete(r)
}

// Helper function to clean Prometheus queries by removing sum and rate functions
func cleanPrometheusQuery(query string) string {
	// Remove sum function
	query = strings.TrimSuffix(strings.TrimPrefix(query, "sum("), ")")
	// Remove rate function
	query = strings.TrimSuffix(strings.TrimPrefix(query, "rate("), ")")
	// Remove time ranges like [5m], [1h], etc.
	query = regexp.MustCompile(`\[\d+[smhdwy]\]`).ReplaceAllString(query, "")
	return query
}
