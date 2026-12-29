// Command bundle builds the OLM bundle (bundle/manifests and bundle/metadata)
// from the manifests in config/, so the deployment, RBAC and CRDs have one
// source. Run it with `make bundle`.
package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

const (
	packageName    = "grafana-cloud-operator"
	channel        = "alpha"
	serviceAccount = "grafana-cloud-operator"
	secretName     = "grafana-operator-secret"
)

var semver = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func main() {
	var (
		version  = flag.String("version", "", "Bundle version, without a leading v (e.g. 1.1.0)")
		image    = flag.String("image", "", "Operator image; defaults to ghcr.io/nidhirai968/grafana-cloud-operator:v<version>")
		replaces = flag.String("replaces", "", "Version this one upgrades from, without a leading v; empty for the first release")
		root     = flag.String("root", ".", "Repository root")
		out      = flag.String("out", "bundle", "Output directory")
	)
	flag.Parse()

	if err := run(*root, *out, *version, *image, *replaces); err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(1)
	}
}

func run(root, out, version, image, replaces string) error {
	if !semver.MatchString(version) {
		return fmt.Errorf("-version must look like 1.2.3, got %q", version)
	}
	if replaces != "" && !semver.MatchString(replaces) {
		return fmt.Errorf("-replaces must look like 1.2.3, got %q", replaces)
	}
	if image == "" {
		image = "ghcr.io/nidhirai968/grafana-cloud-operator:v" + version
	}
	p := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }

	csv := map[string]any{}
	if err := readYAML(p("config", "manifests", "csv-base.yaml"), &csv); err != nil {
		return err
	}

	crdFiles, err := filepath.Glob(p("config", "crd", "bases", "*.yaml"))
	if err != nil {
		return err
	}
	sort.Strings(crdFiles)
	if len(crdFiles) == 0 {
		return errors.New("no CRDs in config/crd/bases")
	}
	crds := map[string]apiextensionsv1.CustomResourceDefinition{}
	for _, f := range crdFiles {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := readYAML(f, &crd); err != nil {
			return err
		}
		crds[crd.Name] = crd
	}
	if err := checkOwned(csv, crds); err != nil {
		return err
	}

	var deploy appsv1.Deployment
	if err := readYAML(p("config", "manager", "deployment.yaml"), &deploy); err != nil {
		return err
	}
	if err := prepareDeployment(&deploy, image); err != nil {
		return err
	}

	var clusterRole rbacv1.ClusterRole
	if err := readYAML(p("config", "rbac", "clusterrole.yaml"), &clusterRole); err != nil {
		return err
	}
	var leaderRole rbacv1.Role
	if err := readFirstOfKind(p("config", "rbac", "leader_election_role.yaml"), "Role", &leaderRole); err != nil {
		return err
	}

	examples, err := readExamples(p("config", "samples"))
	if err != nil {
		return err
	}
	icon, err := os.ReadFile(p("config", "manifests", "icon.svg"))
	if err != nil {
		return err
	}

	name := packageName + ".v" + version
	meta := csv["metadata"].(map[string]any)
	meta["name"] = name
	ann := meta["annotations"].(map[string]any)
	ann["containerImage"] = image
	ann["alm-examples"] = examples
	ann["operators.operatorframework.io/suggested-namespace"] = "operators"

	spec := csv["spec"].(map[string]any)
	spec["version"] = version
	if replaces != "" {
		spec["replaces"] = packageName + ".v" + replaces
	}
	spec["icon"] = []any{map[string]any{
		"base64data": base64.StdEncoding.EncodeToString(icon),
		"mediatype":  "image/svg+xml",
	}}
	spec["install"] = map[string]any{
		"strategy": "deployment",
		"spec": map[string]any{
			"deployments": []any{map[string]any{
				"name":  deploy.Name,
				"label": deploy.Labels,
				"spec":  deploy.Spec,
			}},
			"clusterPermissions": []any{map[string]any{
				"serviceAccountName": serviceAccount,
				"rules":              clusterRole.Rules,
			}},
			"permissions": []any{map[string]any{
				"serviceAccountName": serviceAccount,
				"rules":              leaderRole.Rules,
			}},
		},
	}

	manifests := filepath.Join(out, "manifests")
	metadata := filepath.Join(out, "metadata")
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	for _, d := range []string{manifests, metadata} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := writeYAML(filepath.Join(manifests, packageName+".clusterserviceversion.yaml"), csv); err != nil {
		return err
	}
	for _, f := range crdFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(manifests, filepath.Base(f)), data, 0o644); err != nil {
			return err
		}
	}
	labels := bundleLabels()
	if err := writeYAML(filepath.Join(metadata, "annotations.yaml"), map[string]any{
		"annotations": labels,
	}); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "bundle.Dockerfile"), []byte(dockerfile(labels)), 0o644)
}

// dockerfile builds the bundle image; its build context is the bundle
// directory itself.
func dockerfile(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Generated by `make bundle`. Build with: docker build -f bundle/bundle.Dockerfile bundle\n")
	b.WriteString("FROM scratch\n\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "LABEL %s=%s\n", k, labels[k])
	}
	b.WriteString("\nCOPY manifests /manifests/\nCOPY metadata /metadata/\n")
	return b.String()
}

// BundleLabels are the bundle's metadata, shared by annotations.yaml and the
// labels in bundle.Dockerfile.
func bundleLabels() map[string]string {
	return map[string]string{
		"operators.operatorframework.io.bundle.mediatype.v1":       "registry+v1",
		"operators.operatorframework.io.bundle.manifests.v1":       "manifests/",
		"operators.operatorframework.io.bundle.metadata.v1":        "metadata/",
		"operators.operatorframework.io.bundle.package.v1":         packageName,
		"operators.operatorframework.io.bundle.channels.v1":        channel,
		"operators.operatorframework.io.bundle.channel.default.v1": channel,
	}
}

// prepareDeployment adapts the plain-kubectl deployment for OLM: OLM picks
// the namespace, and the Grafana secret can only be created once that
// namespace exists, so the pod has to start without it.
func prepareDeployment(d *appsv1.Deployment, image string) error {
	containers := d.Spec.Template.Spec.Containers
	if len(containers) != 1 {
		return fmt.Errorf("deployment: want 1 container, found %d", len(containers))
	}
	c := &containers[0]
	c.Image = image

	found := false
	for i := range c.EnvFrom {
		ref := c.EnvFrom[i].SecretRef
		if ref != nil && ref.Name == secretName {
			optional := true
			ref.Optional = &optional
			found = true
		}
	}
	if !found {
		return fmt.Errorf("deployment: no envFrom secretRef named %s", secretName)
	}
	if d.Spec.Template.Spec.ServiceAccountName != serviceAccount {
		return fmt.Errorf("deployment: service account is %q, want %q",
			d.Spec.Template.Spec.ServiceAccountName, serviceAccount)
	}
	return nil
}

// checkOwned makes sure the CSV's owned CRDs are exactly those in
// config/crd/bases, with matching kinds and storage versions.
func checkOwned(csv map[string]any, crds map[string]apiextensionsv1.CustomResourceDefinition) error {
	spec, _ := csv["spec"].(map[string]any)
	defs, _ := spec["customresourcedefinitions"].(map[string]any)
	owned, _ := defs["owned"].([]any)
	seen := map[string]bool{}
	for _, o := range owned {
		entry, _ := o.(map[string]any)
		name, _ := entry["name"].(string)
		crd, ok := crds[name]
		if !ok {
			return fmt.Errorf("csv-base.yaml owns %q, which is not in config/crd/bases", name)
		}
		if kind, _ := entry["kind"].(string); kind != crd.Spec.Names.Kind {
			return fmt.Errorf("csv-base.yaml: %s has kind %q, CRD says %q", name, kind, crd.Spec.Names.Kind)
		}
		if version, _ := entry["version"].(string); version != storageVersion(crd) {
			return fmt.Errorf("csv-base.yaml: %s has version %q, CRD stores %q", name, version, storageVersion(crd))
		}
		seen[name] = true
	}
	for name := range crds {
		if !seen[name] {
			return fmt.Errorf("CRD %s is missing from csv-base.yaml's owned list", name)
		}
	}
	return nil
}

func storageVersion(crd apiextensionsv1.CustomResourceDefinition) string {
	for _, v := range crd.Spec.Versions {
		if v.Storage {
			return v.Name
		}
	}
	return ""
}

// readExamples returns the samples as the JSON array that OLM's
// alm-examples annotation expects.
func readExamples(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "monitoring_*.yaml"))
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return "", fmt.Errorf("no monitoring_*.yaml samples in %s", dir)
	}
	var examples []any
	for _, f := range files {
		var obj map[string]any
		if err := readYAML(f, &obj); err != nil {
			return "", err
		}
		examples = append(examples, obj)
	}
	data, err := json.MarshalIndent(examples, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readYAML(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.UnmarshalStrict(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// readFirstOfKind reads the first document of the given kind from a
// multi-document YAML file.
func readFirstOfKind(path, kind string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, doc := range strings.Split(string(data), "\n---") {
		var head struct {
			Kind string `json:"kind"`
		}
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if head.Kind == kind {
			if err := yaml.UnmarshalStrict([]byte(doc), into); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			return nil
		}
	}
	return fmt.Errorf("%s: no %s document", path, kind)
}

func writeYAML(path string, obj any) error {
	data, err := yaml.Marshal(obj)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
