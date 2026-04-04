package main

import (
	"bytes"
	"flag"
	"os"

	"github.com/nidhirai968/grafana-cloud-operator/api/v1alpha1"
	"github.com/nidhirai968/grafana-cloud-operator/controller"
	"github.com/nidhirai968/grafana-cloud-operator/internal/clitool"
	"github.com/nidhirai968/grafana-cloud-operator/test"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
	genAlert = flag.Bool("generate-alert", false, "Generate a new GrafanaAlertRule YAML file interactively")
	genDash  = flag.Bool("generate-dashboard", false,
		"Generate a new GrafanaDashboard YAML file interactively (coming soon)",
	)
	genSLO = flag.Bool("generate-slo", false, "Generate a new GrafanaSLO YAML file interactively")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
}

func main() {
	flag.Parse()
	devMode := os.Getenv("ZAP_DEV_MODE") == "true"
	ctrl.SetLogger(zap.New(zap.UseDevMode(devMode)))

	// Handle CLI generation
	if *genAlert {
		clitool.GenerateAlertYAML()
		os.Exit(0)
	}
	if *genDash {
		// Future support for dashboard generation
		setupLog.Info("🚧 Dashboard generator not implemented yet")
		os.Exit(0)
	}
	if *genSLO {
		clitool.GenerateSLOYAML()
		os.Exit(0)
	}

	// Dry-run mode for local testing
	dryRunFile := os.Getenv("TEST_LOCAL_ALERT_FILE")
	if dryRunFile != "" {
		data, err := os.ReadFile(dryRunFile)
		if err != nil {
			setupLog.Error(err, "failed to read dry-run file")
			os.Exit(1)
		}

		switch {
		case bytes.Contains(data, []byte("kind: GrafanaDashboard")):
			test.RunDashboardDryRunFromFile(dryRunFile, scheme)
		case bytes.Contains(data, []byte("kind: GrafanaAlertRule")):
			test.RunDryRunFromFile(dryRunFile, scheme)
		case bytes.Contains(data, []byte("kind: GrafanaSLO")):
			test.RunSLODryRunFromFile(dryRunFile, scheme)
		default:
			setupLog.Error(nil, "unrecognized kind in dry-run file")
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Start controller manager
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		HealthProbeBindAddress: ":8081",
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

	if err := (&controller.GrafanaAlertRuleReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create alert controller")
		os.Exit(1)
	}

	if err := (&controller.GrafanaDashboardReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create dashboard controller")
		os.Exit(1)
	}

	if err := (&controller.GrafanaSLOReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create SLO controller")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
