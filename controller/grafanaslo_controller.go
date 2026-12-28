package controller

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	monitoringv1alpha1 "github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

const sloPath = "/api/plugins/grafana-slo-app/resources/v1/slo"

// GrafanaSLOReconciler syncs GrafanaSLO CRs to the Grafana Cloud SLO plugin.
type GrafanaSLOReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// remoteSLO is the part of an SLO from the SLO API the operator uses.
type remoteSLO struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Labels []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"labels"`
}

func (s remoteSLO) ownership(clusterID string) grafanautil.Ownership {
	labels := make(map[string]any, len(s.Labels))
	for _, l := range s.Labels {
		labels[l.Key] = l.Value
	}
	return grafanautil.OwnershipFromLabels(labels, clusterID)
}

func (r *GrafanaSLOReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var slo monitoringv1alpha1.GrafanaSLO
	if err := r.Get(ctx, req.NamespacedName, &slo); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	uid := grafanautil.GenerateSLOUID(slo.Namespace, slo.Name)

	if !slo.DeletionTimestamp.IsZero() {
		return finishDeletion(ctx, r.Client, &slo, slo.Spec.DryRun, func(cfg grafanautil.Config) error {
			return deleteSLO(ctx, cfg, uid)
		})
	}

	if slo.Spec.DryRun {
		logger.Info("dry run enabled, not syncing to Grafana")
		return ctrl.Result{}, nil
	}

	fail := func(err error) (ctrl.Result, error) {
		return finishWithError(ctx, r.Client, &slo, func(msg string) {
			slo.Status.Synced = false
			slo.Status.Message = msg
			slo.Status.LastSync = metav1.Now()
		}, err)
	}

	cfg, err := grafanautil.LoadConfig()
	if err != nil {
		return fail(err)
	}
	payload, err := BuildSLOPayload(&slo, cfg.ClusterID)
	if err != nil {
		return fail(err)
	}
	if err := ensureFinalizer(ctx, r.Client, &slo); err != nil {
		return ctrl.Result{}, err
	}

	var remote remoteSLO
	exists := true
	err = cfg.Do(ctx, "GET", sloPath+"/"+url.PathEscape(uid), nil, &remote)
	switch {
	case grafanautil.IsNotFound(err):
		exists = false
	case err != nil:
		return fail(fmt.Errorf("check existing SLO: %w", err))
	default:
		if o := remote.ownership(cfg.ClusterID); o != grafanautil.Owned {
			return fail(grafanautil.NotOwnedError("SLO", uid, o))
		}
	}

	hash := computeHash(payload)
	forceSync, forced := forceSyncRequested(&slo, slo.Status.LastForceSyncAnnotation)
	if exists && slo.Status.Synced && slo.Status.SLOHash == hash && !forced {
		logger.V(1).Info("SLO unchanged")
		return requeueAfterResync(), nil
	}

	if exists {
		err = cfg.Do(ctx, "PUT", sloPath+"/"+url.PathEscape(uid), payload, nil)
	} else {
		err = cfg.Do(ctx, "POST", sloPath, payload, nil)
	}
	if err != nil {
		return fail(fmt.Errorf("write SLO: %w", err))
	}

	slo.Status.Synced = true
	slo.Status.Message = "Synced to Grafana"
	slo.Status.LastSync = metav1.Now()
	slo.Status.SLOID = uid
	slo.Status.SLOHash = hash
	if forced {
		slo.Status.LastForceSyncAnnotation = forceSync
	}
	if err := r.Status().Update(ctx, &slo); err != nil {
		return ctrl.Result{}, err
	}

	logger.Info("SLO synced to Grafana", "uid", uid, "created", !exists)
	return requeueAfterResync(), nil
}

// BuildSLOPayload returns the body sent to the SLO API. It makes no network
// calls, so dry-run uses it to show exactly what would be sent.
func BuildSLOPayload(slo *monitoringv1alpha1.GrafanaSLO, clusterID string) (map[string]any, error) {
	spec := &slo.Spec
	if spec.Indicator.Type != "ratio" {
		return nil, grafanautil.Permanent(fmt.Errorf(
			"spec.indicator.type %q is not supported; only \"ratio\" is", spec.Indicator.Type))
	}
	good := strings.TrimSpace(spec.Indicator.Params["good"])
	total := strings.TrimSpace(spec.Indicator.Params["total"])
	if good == "" || total == "" {
		return nil, grafanautil.Permanent(fmt.Errorf("spec.indicator.params must set both good and total"))
	}
	if spec.Target <= 0 || spec.Target >= 100 {
		return nil, grafanautil.Permanent(fmt.Errorf("spec.target %v must be a percentage between 0 and 100, e.g. 99.9", spec.Target))
	}
	if strings.TrimSpace(spec.TimeWindow) == "" {
		return nil, grafanautil.Permanent(fmt.Errorf("spec.timeWindow must be set, e.g. 30d"))
	}

	// Labels are sent as a list. Sort it so the payload, and so its hash,
	// is the same every time; map order in Go is random.
	merged := grafanautil.WithOwnerLabels(spec.Labels, clusterID)
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	labels := make([]map[string]string, 0, len(keys))
	for _, k := range keys {
		labels = append(labels, map[string]string{"key": k, "value": merged[k]})
	}

	ratio := map[string]any{
		"successMetric": map[string]any{"prometheusMetric": cleanPrometheusQuery(good), "type": "query"},
		"totalMetric":   map[string]any{"prometheusMetric": cleanPrometheusQuery(total), "type": "query"},
	}
	if len(spec.Grouping) > 0 {
		ratio["groupByLabels"] = spec.Grouping
	}

	payload := map[string]any{
		"uuid":        grafanautil.GenerateSLOUID(slo.Namespace, slo.Name),
		"name":        spec.Title,
		"description": spec.Description,
		"labels":      labels,
		"objectives":  []map[string]any{{"value": spec.Target / 100.0, "window": spec.TimeWindow}},
		"query":       map[string]any{"type": "ratio", "ratio": ratio},
		"destinationDatasource": map[string]any{
			"type": "prometheus",
			"uid":  spec.Indicator.Source,
		},
	}

	// Grafana generates fast- and slow-burn alert rules itself; their windows
	// and thresholds are fixed by Grafana and cannot be set through the API.
	if spec.Alert != nil && spec.Alert.Enabled && !spec.DisableAlert {
		empty := func() map[string]any {
			return map[string]any{"annotations": []map[string]string{}, "labels": []map[string]string{}}
		}
		alerting := empty()
		alerting["fastBurn"] = empty()
		alerting["slowBurn"] = empty()
		payload["alerting"] = alerting
	}
	return payload, nil
}

// deleteSLO deletes the SLO from Grafana if this cluster owns it.
func deleteSLO(ctx context.Context, cfg grafanautil.Config, uid string) error {
	logger := log.FromContext(ctx)
	path := sloPath + "/" + url.PathEscape(uid)

	var remote remoteSLO
	err := cfg.Do(ctx, "GET", path, nil, &remote)
	if grafanautil.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check SLO before delete: %w", err)
	}
	if o := remote.ownership(cfg.ClusterID); o != grafanautil.Owned {
		logger.Info("not deleting SLO from Grafana", "uid", uid, "reason", o.String())
		return nil
	}

	if err := cfg.Do(ctx, "DELETE", path, nil, nil); err != nil && !grafanautil.IsNotFound(err) {
		return fmt.Errorf("delete SLO: %w", err)
	}
	logger.Info("SLO deleted from Grafana", "uid", uid)
	return nil
}

// cleanupOrphanedSLOs deletes SLOs this cluster created whose CR no longer exists.
func (r *GrafanaSLOReconciler) cleanupOrphanedSLOs(ctx context.Context, cfg grafanautil.Config) {
	logger := log.FromContext(ctx)

	var list struct {
		SLOs []remoteSLO `json:"slos"`
	}
	if err := cfg.Do(ctx, "GET", sloPath, nil, &list); err != nil {
		logger.Error(err, "failed to list SLOs in Grafana")
		return
	}

	var crs monitoringv1alpha1.GrafanaSLOList
	if err := r.List(ctx, &crs); err != nil {
		logger.Error(err, "failed to list GrafanaSLO resources")
		return
	}
	wanted := make(map[string]bool, len(crs.Items))
	for _, cr := range crs.Items {
		wanted[grafanautil.GenerateSLOUID(cr.Namespace, cr.Name)] = true
	}

	for _, s := range list.SLOs {
		if s.UUID == "" || wanted[s.UUID] || s.ownership(cfg.ClusterID) != grafanautil.Owned {
			continue
		}
		logger.Info("deleting orphaned SLO", "uid", s.UUID, "name", s.Name)
		if err := deleteSLO(ctx, cfg, s.UUID); err != nil {
			logger.Error(err, "failed to delete orphaned SLO", "uid", s.UUID)
		}
	}
}

func (r *GrafanaSLOReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.GrafanaSLO{}).
		WithEventFilter(eventFilter()).
		Complete(r); err != nil {
		return err
	}
	return addPeriodicCleanup(mgr, "slo-orphan-cleanup", r.cleanupOrphanedSLOs)
}

// trailingRange matches a range selector at the end of a query, like [5m].
var trailingRange = regexp.MustCompile(`\[\s*\d+[smhdwy]\s*\]\s*$`)

// cleanPrometheusQuery turns "sum(rate(metric{...}[5m]))" into "metric{...}".
// The SLO API expects a plain metric selector and adds rate and sum itself.
// Only a sum(...) or rate(...) wrapping the whole query is removed; anything
// else, such as "sum by (job) (...)", is sent unchanged.
func cleanPrometheusQuery(q string) string {
	q = strings.TrimSpace(q)
	if inner, ok := unwrapCall(q, "sum"); ok {
		q = inner
	}
	if inner, ok := unwrapCall(q, "rate"); ok {
		q = strings.TrimSpace(trailingRange.ReplaceAllString(inner, ""))
	}
	return q
}

// unwrapCall returns the argument of fn(...) if that call wraps the whole of
// q, with balanced parentheses. Parentheses inside quoted label values are
// ignored.
func unwrapCall(q, fn string) (string, bool) {
	prefix := fn + "("
	if !strings.HasPrefix(q, prefix) || !strings.HasSuffix(q, ")") {
		return q, false
	}
	depth := 0
	var quote byte
	for i := len(fn); i < len(q); i++ {
		c := q[i]
		switch {
		case quote != 0 && c == '\\':
			i++ // skip the escaped character
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 && i != len(q)-1 {
				return q, false // the call closes before the end of the query
			}
		}
	}
	if depth != 0 {
		return q, false
	}
	return strings.TrimSpace(q[len(prefix) : len(q)-1]), true
}
