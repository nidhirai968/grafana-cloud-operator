package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strconv"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/nidhirai968/grafana-cloud-operator/internal/grafanautil"
)

const (
	// finalizerName makes Kubernetes wait for the operator to delete the
	// Grafana resource before the CR disappears, even if the operator was
	// down when the CR was deleted.
	finalizerName = "monitoring.grafana-operator.io/cleanup"

	// forceSyncAnnotation re-pushes a resource when its value changes.
	forceSyncAnnotation = "force-sync"

	defaultResyncInterval  = 10 * time.Minute
	defaultCleanupInterval = time.Hour
)

// resyncInterval is how often each resource is checked against Grafana, so
// that resources deleted or edited outside the operator are restored.
// Set with GRAFANA_OPERATOR_RESYNC_INTERVAL.
func resyncInterval() time.Duration {
	return durationFromEnv("GRAFANA_OPERATOR_RESYNC_INTERVAL", defaultResyncInterval)
}

// cleanupInterval is how often Grafana is scanned for resources whose CR no
// longer exists. Set with GRAFANA_OPERATOR_RECONCILE_INTERVAL.
func cleanupInterval() time.Duration {
	return durationFromEnv("GRAFANA_OPERATOR_RECONCILE_INTERVAL", defaultCleanupInterval)
}

// durationFromEnv parses a Go duration ("10m") or a whole number of minutes.
func durationFromEnv(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if mins, err := strconv.Atoi(v); err == nil && mins > 0 {
		return time.Duration(mins) * time.Minute
	}
	return def
}

// requeueAfterResync schedules the next drift check, with up to 10% jitter
// so that many resources do not all hit Grafana at the same moment.
func requeueAfterResync() ctrl.Result {
	d := resyncInterval()
	return ctrl.Result{RequeueAfter: d + time.Duration(rand.Int64N(int64(d)/10+1))}
}

// eventFilter lets through spec changes, annotation changes (force-sync) and
// the start of deletion, and drops status-only updates.
func eventFilter() predicate.Predicate {
	deleting := predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			return !e.ObjectNew.GetDeletionTimestamp().IsZero()
		},
	}
	return predicate.Or(predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}, deleting)
}

// ensureFinalizer adds the operator's finalizer if it is missing.
//
// It patches only the finalizer list. A full Update would send the whole
// object back, and the Go types drop zero values such as "dryRun: false"
// that the user wrote; that rewrites the spec, bumps the generation and
// triggers an extra reconcile that writes to Grafana again.
func ensureFinalizer(ctx context.Context, c client.Client, obj client.Object) error {
	if controllerutil.ContainsFinalizer(obj, finalizerName) {
		return nil
	}
	patch := client.MergeFrom(obj.DeepCopyObject().(client.Object))
	controllerutil.AddFinalizer(obj, finalizerName)
	return c.Patch(ctx, obj, patch)
}

// removeFinalizer removes the operator's finalizer, letting Kubernetes
// delete the CR. Like ensureFinalizer, it patches only the finalizer list.
func removeFinalizer(ctx context.Context, c client.Client, obj client.Object) error {
	if !controllerutil.ContainsFinalizer(obj, finalizerName) {
		return nil
	}
	patch := client.MergeFrom(obj.DeepCopyObject().(client.Object))
	controllerutil.RemoveFinalizer(obj, finalizerName)
	return c.Patch(ctx, obj, patch)
}

// forceSyncRequested reports whether the force-sync annotation changed since
// the last successful sync.
func forceSyncRequested(obj client.Object, lastSeen string) (string, bool) {
	v := obj.GetAnnotations()[forceSyncAnnotation]
	return v, v != "" && v != lastSeen
}

// finishWithError records err in the CR's status and decides how to retry.
// Temporary failures (network, 429, 5xx) are returned so controller-runtime
// retries with backoff. Permanent ones (invalid spec, 4xx, not owned) are
// retried at the slower resync interval, in case something outside the CR,
// such as a missing contact point, gets fixed.
func finishWithError(ctx context.Context, c client.Client, obj client.Object, setStatus func(msg string), err error) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.Error(err, "sync to Grafana failed")

	setStatus(err.Error())
	if uerr := c.Status().Update(ctx, obj); uerr != nil {
		logger.Error(uerr, "failed to record error in status")
	}

	if grafanautil.IsRetryable(err) {
		return ctrl.Result{}, err
	}
	return requeueAfterResync(), nil
}

// finishDeletion runs the Grafana delete for a CR that is being deleted, then
// removes the finalizer. A temporary failure is retried; a permanent one is
// logged and the finalizer removed anyway, so a bad API key cannot leave CRs
// stuck forever. The periodic cleanup removes anything left behind.
func finishDeletion(ctx context.Context, c client.Client, obj client.Object, dryRun bool, del func(grafanautil.Config) error) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if !controllerutil.ContainsFinalizer(obj, finalizerName) {
		return ctrl.Result{}, nil
	}

	if dryRun {
		logger.Info("dry run enabled, not deleting from Grafana")
	} else if cfg, err := grafanautil.LoadConfig(); err != nil {
		logger.Error(err, "cannot delete from Grafana; removing finalizer anyway")
	} else if err := del(cfg); err != nil {
		if grafanautil.IsRetryable(err) {
			return ctrl.Result{}, err
		}
		logger.Error(err, "delete from Grafana failed permanently; removing finalizer anyway")
	}

	return ctrl.Result{}, removeFinalizer(ctx, c, obj)
}

// addPeriodicCleanup registers fn to run once the manager's caches have
// synced, and then every cleanupInterval. Runnables added this way only run
// on the elected leader, so two replicas never clean up at the same time.
func addPeriodicCleanup(mgr manager.Manager, name string, fn func(ctx context.Context, cfg grafanautil.Config)) error {
	return mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		logger := log.FromContext(ctx).WithName(name)
		ctx = log.IntoContext(ctx, logger)
		ticker := time.NewTicker(cleanupInterval())
		defer ticker.Stop()
		for {
			if cfg, err := grafanautil.LoadConfig(); err != nil {
				logger.Error(err, "skipping orphan cleanup")
			} else {
				fn(ctx, cfg)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
		}
	}))
}

// computeHash returns a stable hash of v's JSON encoding. encoding/json sorts
// map keys, so equal maps always hash the same.
func computeHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
