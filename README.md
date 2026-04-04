# Grafana Cloud Operator

A Kubernetes operator that manages **Grafana Cloud dashboards, alert rules, and SLOs as code** — using CRDs and GitOps. Define your observability resources in YAML alongside your service, and the operator keeps Grafana Cloud in sync.

> **Note:** This project is not affiliated with or endorsed by Grafana Labs. It is an independent open-source tool that uses the Grafana Cloud public API. For the official Grafana Labs operator, see [grafana/grafana-operator](https://github.com/grafana/grafana-operator).

---

## Who is this for?

**This operator is a good fit if:**
- You use **Grafana Cloud** (not just self-hosted OSS Grafana)
- You want GitOps-style observability — alerts and dashboards defined in Git, reviewed in PRs
- You manage multiple services or multiple clusters pointing at the same Grafana org
- You're tired of dead alerts firing for services that no longer exist

**It's probably not the right fit if:**
- You have only a handful of dashboards and manage them manually
- You prefer UI-based workflows and don't want YAML-defined observability
- You're running self-hosted Grafana — the official [grafana/grafana-operator](https://github.com/grafana/grafana-operator) is better suited for that

---

## How it works

```
Git (YAML)
    ↓
Kubernetes CRDs  (GrafanaAlertRule / GrafanaDashboard / GrafanaSLO)
    ↓
Grafana Operator  (controller watches for changes)
    ↓
Grafana Cloud API  (creates, updates, or deletes resources)
```

The operator continuously reconciles **desired state** (your CRDs in Kubernetes) with **actual state** (resources in Grafana Cloud). When you delete a service, its CRDs are removed and the operator cleans up the corresponding Grafana resources automatically.

---

## Why this operator?

Most teams end up with "dashboard drift" — someone edits a panel during an incident and nobody knows what changed. Or a service gets decommissioned but its alerts keep firing for months. This operator solves both:

- **GitOps for observability** — dashboards, alerts, and SLOs live in Git. History, PR reviews, and rollbacks come for free.
- **Lifecycle coupling** — when a service's Kubernetes resources are removed, its Grafana resources are cleaned up automatically. No more dead alerts.
- **Multi-cluster safe** — each resource is tagged with the cluster that owns it. Operators in different clusters won't overwrite or delete each other's resources.
- **Grafana Cloud native** — supports the paid SLO plugin, not just OSS Grafana features.

---

## Features

- Declarative `GrafanaAlertRule`, `GrafanaDashboard`, and `GrafanaSLO` CRDs
- Auto-creates Grafana folders if they don't exist
- Stable UID generation — no duplicate resources on re-deploy
- Drift correction — reverts manual UI or API changes back to Git-defined state
- Force-sync annotation — trigger an immediate re-sync on any resource with `kubectl annotate`
- Periodic orphan cleanup — removes Grafana resources whose CRDs no longer exist
- Hash-based idempotency — skips API calls when nothing has changed
- Dry-run mode for safe local testing
- Interactive CLI generator for alert and SLO YAMLs
- Multi-cluster ownership model via labels/tags

---

## Datasource UIDs

The `datasourceUid` field in your CRDs must match the **UID** of a datasource configured in your Grafana Cloud org — not the display name.

Grafana Cloud automatically provisions a set of default datasources for every stack. These have standardised UIDs regardless of your stack name:

| Datasource | UID | Notes |
|---|---|---|
| Prometheus | `grafanacloud-prom` | Default Grafana Cloud Prometheus |
| Loki (logs) | `grafanacloud-logs` | Default Grafana Cloud Loki |
| Tempo (traces) | `grafanacloud-traces` | Default Grafana Cloud Tempo |
| Pyroscope (profiles) | `grafanacloud-profiles` | Default Grafana Cloud Profiles |

> **Important:** these datasources exist on every Grafana Cloud stack but are empty by default. You need to configure a scrape agent (e.g. [Grafana Alloy](https://grafana.com/docs/alloy/latest/)) to actually ship metrics, logs, or traces to them. Without data flowing in, alerts and SLOs that query these datasources will show "No data".

To find all datasources and their UIDs in your org:

```bash
curl -s -H "Authorization: Bearer <YOUR_API_KEY>" \
  https://<your-stack>.grafana.net/api/datasources \
  | jq '.[] | {name, uid}'
```

For dashboards and expression-only alerts (no real metrics needed), you can use `__expr__` as the datasource UID — this is Grafana's built-in expression engine that needs no external data source. See `test/testdata/grafana-alert.yaml` for a working example.

---

## Quick start: 30-second example

Copy this into a file called `my-alert.yaml` and apply it — the operator will create the alert in Grafana Cloud:

```yaml
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaAlertRule
metadata:
  name: high-error-rate
  namespace: my-service
spec:
  title: "High Error Rate"
  folder: "my-service"
  datasourceUid: "grafanacloud-prom"
  condition: "C"
  interval: "1m"
  for: "5m"
  noDataState: "NoData"
  execErrState: "Error"
  labels:
    team: platform
    app: my-service
  annotations:
    summary: "Error rate above 5% for 5 minutes"
  notificationSettings:
    receiver: "my-team-pagerduty"
  data:
    - refId: A
      datasourceUid: "grafanacloud-prom"
      model:
        expr: 'rate(http_requests_total{status=~"5.."}[5m])'
        refId: A
```

```bash
kubectl apply -f my-alert.yaml
# → Alert appears in Grafana Cloud under the "my-service" folder

kubectl delete -f my-alert.yaml
# → Alert is automatically removed from Grafana Cloud
```

See `test/testdata/` for full working examples of alerts, dashboards, and SLOs.

---

## Deploy the operator

### Step 1 — Prerequisites

- Kubernetes cluster (1.24+)
- `kubectl` configured against your cluster
- Grafana Cloud account with an API key (Editor or Admin role)

### Step 2 — Install the CRDs

```bash
kubectl apply -f config/crd/bases/
```

### Step 3 — Create namespace and credentials

```bash
kubectl create namespace grafana-operator-system

kubectl create secret generic grafana-operator-secret \
  --from-literal=GRAFANA_CLOUD_URL=https://<your-instance>.grafana.net \
  --from-literal=GRAFANA_CLOUD_API_KEY=<your-api-key> \
  --from-literal=CLUSTER_ID=<your-cluster-name> \
  -n grafana-operator-system
```

> `CLUSTER_ID` is any string that uniquely identifies this cluster (e.g. `prod-us-east`, `staging`). It scopes resource ownership so multiple clusters can share one Grafana Cloud org safely.

### Step 4 — Deploy the operator

```bash
kubectl apply -f config/rbac/
kubectl apply -f config/manager/deployment.yaml
```

Or using Make:

```bash
make install   # installs CRDs
make deploy    # deploys RBAC + operator
```

### Step 5 — Verify it's running

```bash
kubectl get pods -n grafana-operator-system
# NAME                               READY   STATUS    RESTARTS   AGE
# grafana-cloud-operator-xxxxxxxxx-xxxxx   1/1     Running   0          30s
```

---

## Usage

### Alert rule

```yaml
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaAlertRule
metadata:
  name: high-error-rate
  namespace: my-service
spec:
  title: "High Error Rate"
  folder: "my-service"
  group: "my-service-alerts"
  datasourceUid: "grafanacloud-prom"
  condition: "C"
  interval: "1m"
  for: "5m"
  noDataState: "NoData"
  execErrState: "Error"
  labels:
    team: platform
    app: my-service
  annotations:
    summary: "Error rate above 5% for 5 minutes"
  notificationSettings:
    receiver: "my-team-pagerduty"
  data:
    - refId: A
      # ... Grafana alert query data blocks
```

### Dashboard

```yaml
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaDashboard
metadata:
  name: my-service-overview
  namespace: my-service
spec:
  title: "My Service Overview"
  folder: "my-service"
  json: |
    {
      "title": "My Service Overview",
      "panels": []
    }
```

### SLO

```yaml
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaSLO
metadata:
  name: api-availability
  namespace: my-service
spec:
  title: "API Availability"
  description: "99.9% of requests succeed"
  target: 99.9
  timeWindow: "30d"
  indicator:
    type: ratio
    source: "grafanacloud-prom"
    params:
      good: 'http_requests_total{status!~"5.."}'
      total: "http_requests_total"
  labels:
    team: platform
```

---

## Drift correction

The operator enforces the desired state defined in your CRDs. The behaviour differs by resource type:

**Dashboards** — can be freely edited in the Grafana UI. On the next reconcile (triggered by a CRD change or force-sync annotation), the operator overwrites the dashboard with the YAML-defined version. Manual edits are reverted.

**Alert rules** — the Grafana provisioning API locks alert rules from UI editing entirely. The banner "This alert rule cannot be edited through the UI" is intentional — it enforces that all changes must go through Git. The force-sync annotation is still useful here for recovering a deleted rule or forcing a re-apply after a Grafana incident.

**SLOs** — the operator manages the SLO *definition* (target, time window, indicator queries, burn rate rules). Changes to the SLO definition via the Grafana UI will be reverted by force-sync. Note: Grafana auto-generates a companion SLO dashboard when an SLO is created — that dashboard is owned by Grafana, not the operator, so its panels are not managed or reverted.

To immediately re-sync any resource and revert manual drift:

```bash
kubectl annotate grafanadashboard  <name> force-sync="$(date)" --overwrite -n <namespace>
kubectl annotate grafanaalertrule  <name> force-sync="$(date)" --overwrite -n <namespace>
kubectl annotate grafanaslo        <name> force-sync="$(date)" --overwrite -n <namespace>
```

The operator detects the annotation change, bypasses the idempotency hash check, and immediately re-pushes the resource to Grafana Cloud.

---

## Lifecycle coupling with services

Place your Grafana CRDs in the same Helm chart or kustomize directory as your service. When the service is removed, the operator automatically deletes its Grafana resources.

Gate by environment to avoid deploying the same alert to every cluster:

```yaml
# In your Helm values
alerts:
  enabled: true

# In your alert template
{{- if .Values.alerts.enabled }}
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaAlertRule
...
{{- end }}
```

---

## CLI generators

Generate alert or SLO YAMLs interactively without writing them from scratch:

```bash
# Generate an alert YAML interactively
go run . --generate-alert

# Generate an SLO YAML interactively
go run . --generate-slo
```

---

## Local dry-run testing

Test your YAML against the operator logic without touching Grafana Cloud:

```bash
# Works for GrafanaAlertRule, GrafanaDashboard, and GrafanaSLO
TEST_LOCAL_ALERT_FILE=path/to/my-alert.yaml go run .
```

---

## Configuration

The operator is configured via environment variables on the deployment:

| Variable | Required | Default | Description |
|---|---|---|---|
| `GRAFANA_CLOUD_URL` | Yes | — | Your Grafana Cloud instance URL |
| `GRAFANA_CLOUD_API_KEY` | Yes | — | Grafana Cloud API key (Editor or Admin) |
| `CLUSTER_ID` | Yes | — | Unique identifier for this cluster |
| `GRAFANA_OPERATOR_RECONCILE_INTERVAL` | No | `1h` | How often to run orphan cleanup for alerts and dashboards. Note: SLO orphan cleanup is hard-coded to 1h in v1.0 and does not read this variable. |
| `ZAP_DEV_MODE` | No | `false` | Set to `true` for human-readable dev logs. Leave unset (or `false`) in production for structured JSON output. |

---

## Multi-cluster setup

Multiple clusters can point at the same Grafana Cloud org as long as each has a unique `CLUSTER_ID`. The operator tags every resource it creates with `createdby=operator` and `cluster=<CLUSTER_ID>`, and will never modify or delete resources owned by a different cluster.

---

## Relationship to the official Grafana operator

The official [grafana/grafana-operator](https://github.com/grafana/grafana-operator) is excellent for managing **self-hosted Grafana instances** — installing Grafana itself on Kubernetes, managing datasources, etc.

This operator solves a different problem: managing the **resources inside an existing Grafana Cloud org** — alert rules, dashboards, and SLOs — as Kubernetes CRDs with GitOps lifecycle management. SLO support (via the Grafana Cloud SLO plugin API) is not available in the official operator.

---

## Development

```bash
# Run tests
make test

# Build binary
make build

# Build Docker image
make docker-build IMG=my-registry/grafana-cloud-operator:dev

# Run locally against your current kubeconfig
go run .
```

---

## Project structure

```
grafana-cloud-operator/
├── api/v1alpha1/           # CRD type definitions
├── controller/             # Reconciler logic for each resource type
├── internal/
│   ├── clitool/            # Interactive YAML generators
│   └── grafanautil/        # Shared Grafana API helpers (folder, UID)
├── config/
│   ├── crd/bases/          # Generated CRD manifests
│   ├── rbac/               # ServiceAccount, ClusterRole, ClusterRoleBinding
│   └── manager/            # Deployment and Secret manifests
├── test/                   # Local dry-run test harness
└── main.go
```

---

## Contributing

Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md) for how to get started.

---

## License

Apache 2.0 — see [LICENSE](LICENSE).
