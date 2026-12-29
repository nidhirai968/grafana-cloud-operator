package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

const alertRulesPath = "/api/v1/provisioning/alert-rules"

// GrafanaAlertRuleReconciler syncs GrafanaAlertRule CRs to Grafana alert rules.
type GrafanaAlertRuleReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *GrafanaAlertRuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var alert monitoringv1alpha1.GrafanaAlertRule
	if err := r.Get(ctx, req.NamespacedName, &alert); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	uid := grafanautil.GenerateStableUID(alert.Namespace, alert.Name)

	if !alert.DeletionTimestamp.IsZero() {
		return finishDeletion(ctx, r.Client, &alert, alert.Spec.DryRun, func(cfg grafanautil.Config) error {
			return deleteAlertRule(ctx, cfg, uid)
		})
	}

	if alert.Spec.DryRun {
		logger.Info("dry run enabled, not syncing to Grafana")
		return ctrl.Result{}, nil
	}

	fail := func(err error) (ctrl.Result, error) {
		return finishWithError(ctx, r.Client, &alert, func(msg string) {
			alert.Status.Synced = false
			alert.Status.Message = msg
			alert.Status.LastSync = metav1.Now()
		}, err)
	}

	cfg, err := grafanautil.LoadConfig()
	if err != nil {
		return fail(err)
	}
	if err := ValidateAlertRule(&alert.Spec); err != nil {
		return fail(err)
	}
	if err := ensureFinalizer(ctx, r.Client, &alert); err != nil {
		return ctrl.Result{}, err
	}

	folderUID, err := grafanautil.ResolveOrCreateFolderUID(ctx, cfg, alert.Spec.Folder)
	if err != nil {
		return fail(err)
	}
	payload, intervalSeconds, err := BuildAlertRulePayload(&alert, folderUID, cfg.ClusterID)
	if err != nil {
		return fail(err)
	}

	// Look the rule up first: to check that it is ours before touching it,
	// and to notice if it was deleted in Grafana so it can be recreated.
	var existing map[string]any
	exists := true
	err = cfg.Do(ctx, "GET", alertRulesPath+"/"+uid, nil, &existing)
	switch {
	case grafanautil.IsNotFound(err):
		exists = false
	case err != nil:
		return fail(fmt.Errorf("check existing alert rule: %w", err))
	default:
		labels, _ := existing["labels"].(map[string]any)
		if o := grafanautil.OwnershipFromLabels(labels, cfg.ClusterID); o != grafanautil.Owned {
			return fail(grafanautil.NotOwnedError("alert rule", uid, o))
		}
	}

	hash := computeHash(map[string]any{"rule": payload, "interval": intervalSeconds})
	forceSync, forced := forceSyncRequested(&alert, alert.Status.LastForceSyncAnnotation)
	if exists && alert.Status.Synced && alert.Status.AlertHash == hash && !forced {
		logger.V(1).Info("alert rule unchanged")
		return requeueAfterResync(), nil
	}

	if exists {
		err = cfg.Do(ctx, "PUT", alertRulesPath+"/"+uid, payload, nil)
	} else {
		err = cfg.Do(ctx, "POST", alertRulesPath, payload, nil)
	}
	if err != nil {
		grafanautil.InvalidateFolder(cfg, alert.Spec.Folder)
		return fail(fmt.Errorf("write alert rule: %w", err))
	}

	group, _ := payload["ruleGroup"].(string)
	if err := setRuleGroupInterval(ctx, cfg, folderUID, group, intervalSeconds); err != nil {
		return fail(fmt.Errorf("alert rule written, but setting the group interval failed: %w", err))
	}

	alert.Status.Synced = true
	alert.Status.Message = "Synced to Grafana"
	alert.Status.LastSync = metav1.Now()
	alert.Status.FolderUID = folderUID
	alert.Status.AlertHash = hash
	if forced {
		alert.Status.LastForceSyncAnnotation = forceSync
	}
	if err := r.Status().Update(ctx, &alert); err != nil {
		return ctrl.Result{}, err
	}

	logger.Info("alert rule synced to Grafana", "uid", uid, "created", !exists)
	return requeueAfterResync(), nil
}

// ValidateAlertRule checks a spec for mistakes that Grafana would reject.
func ValidateAlertRule(spec *monitoringv1alpha1.GrafanaAlertRuleSpec) error {
	if strings.TrimSpace(spec.Folder) == "" {
		return grafanautil.Permanent(fmt.Errorf("spec.folder must not be empty"))
	}
	if spec.Interval != "" {
		d, err := time.ParseDuration(spec.Interval)
		if err != nil || d < time.Second {
			return grafanautil.Permanent(fmt.Errorf("spec.interval %q must be a duration of at least 1s, e.g. 1m", spec.Interval))
		}
	}
	if len(spec.Data) == 0 {
		return grafanautil.Permanent(fmt.Errorf("spec.data must contain at least one query"))
	}

	refIDs := make([]string, 0, len(spec.Data))
	for i, d := range spec.Data {
		var q struct {
			RefID string `json:"refId"`
		}
		if err := json.Unmarshal(d.Raw, &q); err != nil || q.RefID == "" {
			return grafanautil.Permanent(fmt.Errorf("spec.data[%d] must be an object with a refId", i))
		}
		refIDs = append(refIDs, q.RefID)
	}
	if !slices.Contains(refIDs, spec.Condition) {
		return grafanautil.Permanent(fmt.Errorf(
			"spec.condition %q does not match any refId in spec.data (have %s)",
			spec.Condition, strings.Join(refIDs, ", ")))
	}
	return nil
}

// BuildAlertRulePayload returns the body sent to Grafana's provisioning API
// and the rule group's evaluation interval in seconds. It makes no network
// calls, so dry-run uses it to show exactly what would be sent.
func BuildAlertRulePayload(alert *monitoringv1alpha1.GrafanaAlertRule, folderUID, clusterID string) (map[string]any, int64, error) {
	if err := ValidateAlertRule(&alert.Spec); err != nil {
		return nil, 0, err
	}

	var intervalSeconds int64 = 60
	if alert.Spec.Interval != "" {
		d, _ := time.ParseDuration(alert.Spec.Interval) // validated above
		intervalSeconds = int64(d.Seconds())
	}

	// interval is a group-level setting in Grafana, so it is not part of the
	// rule; the provisioning API calls the group field "ruleGroup".
	payload := map[string]any{
		"uid":          grafanautil.GenerateStableUID(alert.Namespace, alert.Name),
		"title":        alert.Spec.Title,
		"ruleGroup":    sanitizeGroupName(firstNonEmpty(alert.Spec.Group, alert.Name)),
		"condition":    alert.Spec.Condition,
		"folderUID":    folderUID,
		"noDataState":  alert.Spec.NoDataState,
		"execErrState": alert.Spec.ExecErrState,
		"for":          alert.Spec.For,
		"annotations":  alert.Spec.Annotations,
		"labels":       grafanautil.WithOwnerLabels(alert.Spec.Labels, clusterID),
		"data":         alert.Spec.Data,
		"isPaused":     alert.Spec.Pause,
	}
	if ns := alert.Spec.NotificationSettings; ns != nil && ns.Receiver != "" {
		payload["notification_settings"] = map[string]string{"receiver": ns.Receiver}
	}
	return payload, intervalSeconds, nil
}

// deleteAlertRule deletes the rule from Grafana if this cluster owns it.
func deleteAlertRule(ctx context.Context, cfg grafanautil.Config, uid string) error {
	logger := log.FromContext(ctx)

	var existing map[string]any
	err := cfg.Do(ctx, "GET", alertRulesPath+"/"+uid, nil, &existing)
	if grafanautil.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check alert rule before delete: %w", err)
	}
	labels, _ := existing["labels"].(map[string]any)
	if o := grafanautil.OwnershipFromLabels(labels, cfg.ClusterID); o != grafanautil.Owned {
		logger.Info("not deleting alert rule from Grafana", "uid", uid, "reason", o.String())
		return nil
	}

	if err := cfg.Do(ctx, "DELETE", alertRulesPath+"/"+uid, nil, nil); err != nil && !grafanautil.IsNotFound(err) {
		return fmt.Errorf("delete alert rule: %w", err)
	}
	logger.Info("alert rule deleted from Grafana", "uid", uid)
	return nil
}

// cleanupOrphanedAlerts deletes alert rules this cluster created whose CR no
// longer exists, for example because it was deleted while the operator was down.
func (r *GrafanaAlertRuleReconciler) cleanupOrphanedAlerts(ctx context.Context, cfg grafanautil.Config) {
	logger := log.FromContext(ctx)

	var rules []map[string]any
	if err := cfg.Do(ctx, "GET", alertRulesPath, nil, &rules); err != nil {
		logger.Error(err, "failed to list alert rules in Grafana")
		return
	}

	var crs monitoringv1alpha1.GrafanaAlertRuleList
	if err := r.List(ctx, &crs); err != nil {
		logger.Error(err, "failed to list GrafanaAlertRule resources")
		return
	}
	wanted := make(map[string]bool, len(crs.Items))
	for _, cr := range crs.Items {
		wanted[grafanautil.GenerateStableUID(cr.Namespace, cr.Name)] = true
	}

	for _, rule := range rules {
		uid, _ := rule["uid"].(string)
		labels, _ := rule["labels"].(map[string]any)
		if uid == "" || wanted[uid] || grafanautil.OwnershipFromLabels(labels, cfg.ClusterID) != grafanautil.Owned {
			continue
		}
		logger.Info("deleting orphaned alert rule", "uid", uid, "title", rule["title"])
		if err := deleteAlertRule(ctx, cfg, uid); err != nil {
			logger.Error(err, "failed to delete orphaned alert rule", "uid", uid)
		}
	}
}

// setRuleGroupInterval sets the evaluation interval of a rule group. The
// group API needs the whole group, so it reads the group and writes it back.
func setRuleGroupInterval(ctx context.Context, cfg grafanautil.Config, folderUID, group string, intervalSeconds int64) error {
	path := fmt.Sprintf("/api/v1/provisioning/folder/%s/rule-groups/%s", url.PathEscape(folderUID), url.PathEscape(group))

	var body map[string]any
	if err := cfg.Do(ctx, "GET", path, nil, &body); err != nil {
		return err
	}
	if current, ok := body["interval"].(float64); ok && int64(current) == intervalSeconds {
		return nil
	}
	body["interval"] = intervalSeconds
	return cfg.Do(ctx, "PUT", path, body, nil)
}

func (r *GrafanaAlertRuleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaAlertRule{}).
		WithEventFilter(eventFilter()).
		Complete(r); err != nil {
		return err
	}
	return addPeriodicCleanup(mgr, "alert-orphan-cleanup", r.cleanupOrphanedAlerts)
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
	name = strings.NewReplacer(" ", "-", "/", "-", "\\", "-", "_", "-", ".", "-").Replace(name)
	if len(name) > 100 {
		name = name[:100]
	}
	if name == "" {
		return "default-group"
	}
	return name
}
