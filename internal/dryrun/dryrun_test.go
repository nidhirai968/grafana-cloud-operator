package dryrun

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// failIfContacted points the Grafana settings at a server that fails the
// test on any request, to prove dry-run never touches the network.
func failIfContacted(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("dry run contacted Grafana: %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GRAFANA_CLOUD_URL", srv.URL)
	t.Setenv("GRAFANA_CLOUD_API_KEY", "would-be-real-key")
	t.Setenv("CLUSTER_ID", "dry-run-test")
}

func TestEveryExampleRenders(t *testing.T) {
	failIfContacted(t)
	files, err := filepath.Glob("../../test/testdata/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no example files found: %v", err)
	}
	// The samples also appear in the OperatorHub catalog (alm-examples).
	samples, err := filepath.Glob("../../config/samples/monitoring_*.yaml")
	if err != nil || len(samples) != 3 {
		t.Fatalf("want 3 samples in config/samples, found %d: %v", len(samples), err)
	}
	files = append(files, samples...)
	for _, f := range files {
		var out bytes.Buffer
		if err := RunFile(f, &out); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if !strings.Contains(out.String(), `"cluster:dry-run-test"`) && !strings.Contains(out.String(), `"dry-run-test"`) {
			t.Errorf("%s: ownership label missing from output", f)
		}
	}
}

// TestReadmeExamplesRender checks every complete example in the README, so
// the docs cannot drift into examples Grafana would reject.
func TestReadmeExamplesRender(t *testing.T) {
	failIfContacted(t)
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(string(readme), -1)
	checked := 0
	for _, b := range blocks {
		y := b[1]
		// Skip templates and deliberately shortened snippets.
		if !strings.Contains(y, "kind: Grafana") || strings.Contains(y, "{{") || strings.Contains(y, "# ...") {
			continue
		}
		checked++
		if _, err := Render([]byte(y), "readme"); err != nil {
			t.Errorf("README example does not render: %v\n%s", err, y)
		}
	}
	if checked < 3 {
		t.Errorf("only %d README examples checked; expected the alert, dashboard and SLO examples", checked)
	}
}

func TestRenderRejectsMistakes(t *testing.T) {
	cases := map[string]string{
		"unknown kind": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n",
		"condition without matching query": `
kind: GrafanaAlertRule
metadata: {name: x}
spec:
  title: x
  folder: x
  condition: C
  data:
    - refId: A
      model: {}
`,
		"empty file": "",
	}
	for name, y := range cases {
		if _, err := Render([]byte(y), "c"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRenderSeveralDocuments(t *testing.T) {
	y := `
kind: GrafanaDashboard
metadata: {name: one}
spec: {title: One, json: '{"title":"One"}'}
---
kind: GrafanaDashboard
metadata: {name: two, namespace: team}
spec: {title: Two, json: '{"title":"Two"}'}
`
	results, err := Render([]byte(y), "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Name != "default/one" || results[1].Name != "team/two" {
		t.Errorf("unexpected results: %+v", results)
	}
}

func TestRenderWarnsAboutIgnoredDashboardTitle(t *testing.T) {
	y := `
kind: GrafanaDashboard
metadata: {name: one}
spec: {title: Renamed, json: '{"title":"Original"}'}
---
kind: GrafanaDashboard
metadata: {name: two}
spec: {title: Same, json: '{"title":"Same"}'}
`
	results, err := Render([]byte(y), "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(results[0].Warnings) != 1 || !strings.Contains(results[0].Warnings[0], `spec.title "Renamed" is ignored`) {
		t.Errorf("expected a title warning, got %v", results[0].Warnings)
	}
	if len(results[1].Warnings) != 0 {
		t.Errorf("unexpected warnings for matching titles: %v", results[1].Warnings)
	}
}

// Dry-run validates against the CRDs themselves, so it rejects what
// kubectl apply rejects, including fields the Go types would default.
func TestRenderRejectsWhatTheAPIServerRejects(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"missing threshold value": {`
kind: GrafanaAlertRule
metadata: {name: x}
spec: {title: x, folder: x, datasourceUid: p, query: up, threshold: {op: gt}}
`, "spec.threshold.value: Required value"},
		"missing alert title": {`
kind: GrafanaAlertRule
metadata: {name: x}
spec: {folder: x, datasourceUid: p, query: up, threshold: {op: gt, value: 1}}
`, "spec.title: Required value"},
		"op outside the enum": {`
kind: GrafanaAlertRule
metadata: {name: x}
spec: {title: x, folder: x, datasourceUid: p, query: up, threshold: {op: gte, value: 1}}
`, `Unsupported value: "gte"`},
		"CEL rule: both forms": {`
kind: GrafanaAlertRule
metadata: {name: x}
spec: {title: x, folder: x, datasourceUid: p, query: up, threshold: {op: gt, value: 1}, condition: A, data: [{refId: A}]}
`, "cannot both be set"},
		"wrong type": {`
kind: GrafanaAlertRule
metadata: {name: x}
spec: {title: x, folder: x, datasourceUid: p, query: up, threshold: {op: gt, value: high}}
`, "spec.threshold.value: Invalid value"},
		"missing dashboard title": {`
kind: GrafanaDashboard
metadata: {name: x}
spec: {json: '{"title": "T"}'}
`, "spec.title: Required value"},
		"missing SLO title": {`
kind: GrafanaSLO
metadata: {name: x}
spec:
  target: 99.9
  timeWindow: 30d
  indicator: {type: ratio, source: p, params: {good: a, total: b}}
`, "spec.title: Required value"},
	}
	for name, tc := range cases {
		_, err := Render([]byte(tc.yaml), "c")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want one containing %q", name, err, tc.want)
		}
	}
}

func TestEveryCRDIsEmbedded(t *testing.T) {
	schemasOnce.Do(loadSchemas)
	if schemasErr != nil {
		t.Fatal(schemasErr)
	}
	for _, kind := range []string{"GrafanaAlertRule", "GrafanaDashboard", "GrafanaSLO"} {
		if schemas[kind] == nil {
			t.Errorf("no schema embedded for %s", kind)
		}
	}
	if schemas["GrafanaAlertRule"].cel == nil {
		t.Error("the GrafanaAlertRule CEL rules were not loaded")
	}
}
