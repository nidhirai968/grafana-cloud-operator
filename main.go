package main

import (
	"flag"
	"fmt"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"
	"github.com/nidhirai968/grafana-cloud-operator/internal/clitool"
	"github.com/nidhirai968/grafana-cloud-operator/internal/dryrun"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
}

func main() {
	var (
		genAlert      = flag.Bool("generate-alert", false, "Generate a GrafanaAlertRule YAML file interactively")
		genSLO        = flag.Bool("generate-slo", false, "Generate a GrafanaSLO YAML file interactively")
		dryRunFile    = flag.String("dry-run-file", "", "Print the Grafana payloads for the resources in this YAML file, without contacting Grafana or a cluster")
		leaderElect   = flag.Bool("leader-elect", false, "Use leader election, so that only one replica syncs at a time")
		metricsAddr   = flag.String("metrics-bind-address", ":8080", "Address for the Prometheus metrics endpoint; \"0\" disables it")
		probeAddr     = flag.String("health-probe-bind-address", ":8081", "Address for the /healthz and /readyz probes")
		leaderElectNS = flag.String("leader-election-namespace", "", "Namespace for the leader election lease; defaults to the operator's own namespace")
	)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseDevMode(os.Getenv("ZAP_DEV_MODE") == "true")))

	switch {
	case *genAlert:
		clitool.GenerateAlertYAML()
		return
	case *genSLO:
		clitool.GenerateSLOYAML()
		return
	}

	// TEST_LOCAL_ALERT_FILE is the older name for --dry-run-file.
	if *dryRunFile == "" {
		*dryRunFile = os.Getenv("TEST_LOCAL_ALERT_FILE")
	}
	if *dryRunFile != "" {
		if err := dryrun.RunFile(*dryRunFile, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "dry run failed:", err)
			os.Exit(1)
		}
		return
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                  scheme,
		HealthProbeBindAddress:  *probeAddr,
		LeaderElection:          *leaderElect,
		LeaderElectionID:        "grafana-cloud-operator.monitoring.grafana-operator.io",
		LeaderElectionNamespace: *leaderElectNS,
		// Release the lease on shutdown so a new pod takes over at once
		// during a rolling update instead of waiting for it to expire.
		LeaderElectionReleaseOnCancel: true,
		Metrics:                       metricsServerOptions(*metricsAddr),
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setups := []struct {
		name  string
		setup func(ctrl.Manager) error
	}{
		{"GrafanaAlertRule", (&controller.GrafanaAlertRuleReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme()}).SetupWithManager},
		{"GrafanaDashboard", (&controller.GrafanaDashboardReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme()}).SetupWithManager},
		{"GrafanaSLO", (&controller.GrafanaSLOReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme()}).SetupWithManager},
	}
	for _, s := range setups {
		if err := s.setup(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "kind", s.name)
			os.Exit(1)
		}
	}

	setupLog.Info("starting manager", "leaderElection", *leaderElect)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

func metricsServerOptions(addr string) metricsserver.Options {
	return metricsserver.Options{BindAddress: addr}
}
