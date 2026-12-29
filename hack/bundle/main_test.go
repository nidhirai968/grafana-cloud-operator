package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestBundleFromRepo(t *testing.T) {
	out := t.TempDir()
	if err := run("../..", out, "9.8.7", "", "9.8.6"); err != nil {
		t.Fatal(err)
	}

	var csv struct {
		Metadata struct {
			Name        string            `json:"name"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Version  string `json:"version"`
			Replaces string `json:"replaces"`
			Install  struct {
				Spec struct {
					Deployments []struct {
						Spec struct {
							Template struct {
								Spec struct {
									Containers []struct {
										Image   string `json:"image"`
										EnvFrom []struct {
											SecretRef struct {
												Optional *bool `json:"optional"`
											} `json:"secretRef"`
										} `json:"envFrom"`
									} `json:"containers"`
								} `json:"spec"`
							} `json:"template"`
						} `json:"spec"`
					} `json:"deployments"`
				} `json:"spec"`
			} `json:"install"`
		} `json:"spec"`
	}
	data, err := os.ReadFile(filepath.Join(out, "manifests", packageName+".clusterserviceversion.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &csv); err != nil {
		t.Fatal(err)
	}

	if csv.Metadata.Name != "grafana-cloud-operator.v9.8.7" || csv.Spec.Version != "9.8.7" {
		t.Errorf("name/version = %q/%q", csv.Metadata.Name, csv.Spec.Version)
	}
	if csv.Spec.Replaces != "grafana-cloud-operator.v9.8.6" {
		t.Errorf("replaces = %q", csv.Spec.Replaces)
	}
	c := csv.Spec.Install.Spec.Deployments[0].Spec.Template.Spec.Containers[0]
	if c.Image != "ghcr.io/nidhirai968/grafana-cloud-operator:v9.8.7" || csv.Metadata.Annotations["containerImage"] != c.Image {
		t.Errorf("image = %q, containerImage = %q", c.Image, csv.Metadata.Annotations["containerImage"])
	}
	if opt := c.EnvFrom[0].SecretRef.Optional; opt == nil || !*opt {
		t.Error("the Grafana secret must be optional, or the pod cannot start before the user creates it")
	}

	var examples []map[string]any
	if err := json.Unmarshal([]byte(csv.Metadata.Annotations["alm-examples"]), &examples); err != nil {
		t.Fatalf("alm-examples is not a JSON array: %v", err)
	}
	if len(examples) != 3 {
		t.Errorf("want 3 alm-examples, got %d", len(examples))
	}

	for _, f := range []string{"metadata/annotations.yaml", "bundle.Dockerfile",
		"manifests/monitoring.grafana-operator.io_grafanaslos.yaml"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Error(err)
		}
	}
	dockerfile, _ := os.ReadFile(filepath.Join(out, "bundle.Dockerfile"))
	if !strings.Contains(string(dockerfile), "bundle.package.v1=grafana-cloud-operator") {
		t.Error("bundle.Dockerfile is missing the package label")
	}
}

func TestBadVersionRejected(t *testing.T) {
	for _, v := range []string{"", "v1.2.3", "1.2"} {
		if err := run("../..", t.TempDir(), v, "", ""); err == nil {
			t.Errorf("version %q accepted", v)
		}
	}
}
