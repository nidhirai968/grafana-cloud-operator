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
