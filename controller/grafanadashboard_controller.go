package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

// dashboardSearchPageSize is the largest page Grafana's search API returns.
const dashboardSearchPageSize = 5000

// GrafanaDashboardReconciler syncs GrafanaDashboard CRs to Grafana dashboards.
type GrafanaDashboardReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// remoteDashboard is the part of GET /api/dashboards/uid/:uid the operator uses.
type remoteDashboard struct {
	Dashboard struct {
		Tags    []any `json:"tags"`
		Version int64 `json:"version"`
	} `json:"dashboard"`
}

func (r *GrafanaDashboardReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var dashboard monitoringv1alpha1.GrafanaDashboard
	if err := r.Get(ctx, req.NamespacedName, &dashboard); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	uid := grafanautil.GenerateStableUID(dashboard.Namespace, dashboard.Name)

	if !dashboard.DeletionTimestamp.IsZero() {
		return finishDeletion(ctx, r.Client, &dashboard, dashboard.Spec.DryRun, func(cfg grafanautil.Config) error {
			return deleteDashboard(ctx, cfg, uid)
		})
	}

	if dashboard.Spec.DryRun {
		logger.Info("dry run enabled, not syncing to Grafana")
		return ctrl.Result{}, nil
	}

	fail := func(err error) (ctrl.Result, error) {
		return finishWithError(ctx, r.Client, &dashboard, func(msg string) {
			dashboard.Status.Synced = false
			dashboard.Status.Message = msg
			dashboard.Status.LastSync = metav1.Now()
		}, err)
	}

	cfg, err := grafanautil.LoadConfig()
	if err != nil {
		return fail(err)
	}
	dashboardJSON, err := BuildDashboardPayload(&dashboard, cfg.ClusterID)
	if err != nil {
		return fail(err)
	}
	if err := ensureFinalizer(ctx, r.Client, &dashboard); err != nil {
		return ctrl.Result{}, err
	}

	folderUID := ""
	if strings.TrimSpace(dashboard.Spec.Folder) != "" {
		if folderUID, err = grafanautil.ResolveOrCreateFolderUID(ctx, cfg, dashboard.Spec.Folder); err != nil {
			return fail(err)
		}
	}

	// Look the dashboard up first. If the lookup fails for any reason other
	// than "not found", stop: publishing uses overwrite, so skipping the
	// ownership check could replace another cluster's dashboard.
	var remote remoteDashboard
	exists := true
	err = cfg.Do(ctx, "GET", "/api/dashboards/uid/"+url.PathEscape(uid), nil, &remote)
	switch {
	case grafanautil.IsNotFound(err):
		exists = false
	case err != nil:
		return fail(fmt.Errorf("check existing dashboard: %w", err))
	default:
		if o := grafanautil.OwnershipFromTags(remote.Dashboard.Tags, cfg.ClusterID); o != grafanautil.Owned {
			return fail(grafanautil.NotOwnedError("dashboard", uid, o))
		}
	}

	hash := computeHash(map[string]any{"dashboard": dashboardJSON, "folderUid": folderUID})
	forceSync, forced := forceSyncRequested(&dashboard, dashboard.Status.LastForceSyncAnnotation)
	// Every save in Grafana bumps the version, so a version other than the
	// one this operator last wrote means someone edited the dashboard.
	drifted := exists && remote.Dashboard.Version != dashboard.Status.DashboardVersion
	syncedMessage := "Synced to Grafana"
	if warning := DashboardTitleWarning(&dashboard); warning != "" {
		syncedMessage += "; warning: " + warning
	}
	if exists && dashboard.Status.Synced && dashboard.Status.DashboardHash == hash && !forced && !drifted {
		// A change to spec.title alone leaves the payload, and so the hash,
		// unchanged; refresh the message so the title warning stays accurate.
		if dashboard.Status.Message != syncedMessage {
			dashboard.Status.Message = syncedMessage
			if err := r.Status().Update(ctx, &dashboard); err != nil {
				return ctrl.Result{}, err
			}
		}
		logger.V(1).Info("dashboard unchanged")
		return requeueAfterResync(), nil
	}
	if drifted && dashboard.Status.DashboardHash == hash {
		logger.Info("dashboard was changed outside the operator, restoring it", "uid", uid)
	}

	var saved struct {
		Version int64 `json:"version"`
	}
	err = cfg.Do(ctx, "POST", "/api/dashboards/db", map[string]any{
		"dashboard": dashboardJSON,
		"folderUid": folderUID,
		"overwrite": true,
		"message":   "Synced by grafana-cloud-operator",
	}, &saved)
	if err != nil {
		grafanautil.InvalidateFolder(cfg, dashboard.Spec.Folder)
		return fail(fmt.Errorf("write dashboard: %w", err))
	}

	dashboard.Status.Synced = true
	dashboard.Status.Message = syncedMessage
	dashboard.Status.LastSync = metav1.Now()
	dashboard.Status.FolderUID = folderUID
	dashboard.Status.DashboardHash = hash
	dashboard.Status.DashboardVersion = saved.Version
	if forced {
		dashboard.Status.LastForceSyncAnnotation = forceSync
	}
	if err := r.Status().Update(ctx, &dashboard); err != nil {
		return ctrl.Result{}, err
	}

	logger.Info("dashboard synced to Grafana", "uid", uid, "version", saved.Version, "created", !exists)
	return requeueAfterResync(), nil
}

// DashboardTitleWarning explains when spec.title is ignored: Grafana shows
// the title inside spec.json, and spec.title is only used when the JSON has
// none. It returns "" when there is nothing to warn about, including when
// spec.json is invalid, which BuildDashboardPayload reports instead.
func DashboardTitleWarning(dashboard *monitoringv1alpha1.GrafanaDashboard) string {
	var model struct {
		Title any `json:"title"`
	}
	if err := json.Unmarshal([]byte(dashboard.Spec.Json), &model); err != nil {
		return ""
	}
	jsonTitle, _ := model.Title.(string)
	specTitle := strings.TrimSpace(dashboard.Spec.Title)
	if specTitle == "" || strings.TrimSpace(jsonTitle) == "" || strings.TrimSpace(jsonTitle) == specTitle {
		return ""
	}
	return fmt.Sprintf("spec.title %q is ignored because spec.json sets title %q", specTitle, jsonTitle)
}

// BuildDashboardPayload returns the dashboard model sent to Grafana: the
// user's JSON with the operator's UID and ownership tags. It makes no
// network calls, so dry-run uses it to show exactly what would be sent.
func BuildDashboardPayload(dashboard *monitoringv1alpha1.GrafanaDashboard, clusterID string) (map[string]any, error) {
	var model map[string]any
	if err := json.Unmarshal([]byte(dashboard.Spec.Json), &model); err != nil {
		return nil, grafanautil.Permanent(fmt.Errorf("spec.json is not a valid JSON object: %w", err))
	}
	if model == nil {
		return nil, grafanautil.Permanent(fmt.Errorf("spec.json must be a JSON object"))
	}

	model["uid"] = grafanautil.GenerateStableUID(dashboard.Namespace, dashboard.Name)
	// A numeric id from another Grafana instance makes the save fail, and the
	// version is managed by Grafana; the UID alone identifies the dashboard.
	delete(model, "id")
	delete(model, "version")
	if title, _ := model["title"].(string); strings.TrimSpace(title) == "" {
		model["title"] = dashboard.Spec.Title
	}

	userTags, _ := model["tags"].([]any)
	model["tags"] = grafanautil.WithOwnerTags(userTags, clusterID)
	return model, nil
}

// deleteDashboard deletes the dashboard from Grafana if this cluster owns it.
func deleteDashboard(ctx context.Context, cfg grafanautil.Config, uid string) error {
	logger := log.FromContext(ctx)
	path := "/api/dashboards/uid/" + url.PathEscape(uid)

	var remote remoteDashboard
	err := cfg.Do(ctx, "GET", path, nil, &remote)
	if grafanautil.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check dashboard before delete: %w", err)
	}
	if o := grafanautil.OwnershipFromTags(remote.Dashboard.Tags, cfg.ClusterID); o != grafanautil.Owned {
		logger.Info("not deleting dashboard from Grafana", "uid", uid, "reason", o.String())
		return nil
	}

	if err := cfg.Do(ctx, "DELETE", path, nil, nil); err != nil && !grafanautil.IsNotFound(err) {
		return fmt.Errorf("delete dashboard: %w", err)
	}
	logger.Info("dashboard deleted from Grafana", "uid", uid)
	return nil
}

// cleanupOrphanedDashboards deletes dashboards this cluster created whose CR
// no longer exists.
func (r *GrafanaDashboardReconciler) cleanupOrphanedDashboards(ctx context.Context, cfg grafanautil.Config) {
	logger := log.FromContext(ctx)

	type hit struct {
		UID   string `json:"uid"`
		Title string `json:"title"`
		Tags  []any  `json:"tags"`
	}
	var hits []hit
	for page := 1; ; page++ {
		var batch []hit
		path := fmt.Sprintf("/api/search?type=dash-db&tag=%s&limit=%d&page=%d",
			url.QueryEscape(grafanautil.TagCreatedBy), dashboardSearchPageSize, page)
		if err := cfg.Do(ctx, "GET", path, nil, &batch); err != nil {
			logger.Error(err, "failed to list dashboards in Grafana")
			return
		}
		hits = append(hits, batch...)
		if len(batch) < dashboardSearchPageSize {
			break
		}
	}

	var crs monitoringv1alpha1.GrafanaDashboardList
	if err := r.List(ctx, &crs); err != nil {
		logger.Error(err, "failed to list GrafanaDashboard resources")
		return
	}
	wanted := make(map[string]bool, len(crs.Items))
	for _, cr := range crs.Items {
		wanted[grafanautil.GenerateStableUID(cr.Namespace, cr.Name)] = true
	}

	for _, h := range hits {
		if h.UID == "" || wanted[h.UID] || grafanautil.OwnershipFromTags(h.Tags, cfg.ClusterID) != grafanautil.Owned {
			continue
		}
		logger.Info("deleting orphaned dashboard", "uid", h.UID, "title", h.Title)
		if err := deleteDashboard(ctx, cfg, h.UID); err != nil {
			logger.Error(err, "failed to delete orphaned dashboard", "uid", h.UID)
		}
	}
}

func (r *GrafanaDashboardReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaDashboard{}).
		WithEventFilter(eventFilter()).
		Complete(r); err != nil {
		return err
	}
	return addPeriodicCleanup(mgr, "dashboard-orphan-cleanup", r.cleanupOrphanedDashboards)
}
