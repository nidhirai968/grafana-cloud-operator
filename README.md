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
- You're running self-hosted Grafana, or want Kubernetes to deploy Grafana itself
- You need to manage more than dashboards, alert rules and SLOs, such as datasources, contact points or notification policies

For those cases, use the official [grafana/grafana-operator](https://github.com/grafana/grafana-operator). See [how the two compare](#relationship-to-the-official-grafana-operator).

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
- Drift correction — every resource is checked against Grafana every 10 minutes; deleted resources are recreated and dashboards edited in the UI are restored (see [Drift correction](#drift-correction))
- Sync status in `kubectl get` — see at a glance whether each resource is synced, and why not
- Automatic retries with backoff when Grafana is briefly unavailable
- Reliable deletes — a finalizer makes sure the Grafana resource is removed even if the operator was down when the CR was deleted
- Force-sync annotation — trigger an immediate re-sync on any resource with `kubectl annotate`
- Periodic orphan cleanup — removes Grafana resources whose CRDs no longer exist
- Hash-based idempotency — skips API calls when nothing has changed
- Offline dry-run — see exactly what would be sent to Grafana, without credentials or a cluster
- Multi-cluster ownership model via labels/tags
- Leader election, so running more than one replica is safe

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
  # Fire when more than 5% of requests fail, for 5 minutes.
  query: 'sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m]))'
  threshold:
    op: gt
    value: 0.05
  for: "5m"
  labels:
    team: platform
    app: my-service
  annotations:
    summary: "Error rate above 5% for 5 minutes"
  notificationSettings:
    receiver: "my-team-pagerduty"
```

The operator turns `query` and `threshold` into Grafana's query steps for you. For alerts this can't express, such as several queries or a SQL datasource, write Grafana's query model directly: see [Alert rule](#alert-rule).

Check what will be sent before applying, with no credentials needed:

```bash
go run . --dry-run-file my-alert.yaml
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

- Kubernetes cluster (1.26+)
- `kubectl` configured against your cluster
- Grafana Cloud account with an API key (Editor or Admin role)

### Step 2 — Install the CRDs

```bash
kubectl apply -f config/crd/bases/
```

### Step 3 — Create namespace and credentials

```bash
kubectl apply -f config/manager/namespace.yaml

kubectl create secret generic grafana-operator-secret \
  --from-literal=GRAFANA_CLOUD_URL=https://<your-instance>.grafana.net \
  --from-literal=GRAFANA_CLOUD_API_KEY=<your-api-key> \
  --from-literal=CLUSTER_ID=<your-cluster-name> \
  -n grafana-operator-system
```

> `CLUSTER_ID` is any string that uniquely identifies this cluster (e.g. `prod-us-east`, `staging`). It scopes resource ownership so multiple clusters can share one Grafana Cloud org safely. It is required: without it the operator will not create, change or delete anything.

If you prefer a file, copy `config/samples/secret.example.yaml`, fill it in, and `kubectl apply` it. Don't commit the filled-in copy.

**API key permissions:** use a Grafana [service account](https://grafana.com/docs/grafana/latest/administration/service-accounts/) token with the **Editor** role. That is enough to manage folders, dashboards, alert rules and SLOs. Avoid Admin unless you need it.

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

### Step 6 — Check your resources are synced

```bash
kubectl get grafanaalertrules,grafanadashboards,grafanaslos -A
# NAMESPACE    NAME              SYNCED   LAST SYNC   AGE
# my-service   high-error-rate   true     2m          5m

# Add -o wide to see the error message for anything that isn't synced
kubectl get grafanaalertrules -A -o wide
```

### Uninstalling

Each resource has a finalizer so that deleting it also deletes it from Grafana. Delete your Grafana resources (or the CRDs) **while the operator is still running**, then remove the operator:

```bash
kubectl delete grafanaalertrules,grafanadashboards,grafanaslos --all -A
make undeploy
make uninstall
```

If you remove the operator first, deletes will wait for it. To release them without cleaning up Grafana:

```bash
kubectl patch grafanadashboard <name> -n <namespace> --type=merge -p '{"metadata":{"finalizers":null}}'
```

---

## Usage

### Alert rule

An alert is written in one of two forms. Kubernetes rejects a resource that mixes them or uses neither, when you apply it.

**Simple form:** one PromQL or LogQL query and a threshold, as in the [quick start](#quick-start-30-second-example).

| Field | Meaning | Default |
|---|---|---|
| `datasourceUid` | UID of the datasource the query runs against (see [Datasource UIDs](#datasource-uids)) | required |
| `query` | A PromQL or LogQL expression | required |
| `threshold.op` | `gt` fires when the value is above `threshold.value`; `lt` fires when it is below | required |
| `threshold.value` | The number to compare against | required |
| `reducer` | How each series is reduced to one number over `queryRange`: `last`, `mean`, `max` or `min` | `last` |
| `queryRange` | How far back each evaluation looks | `10m` |

There is no `sum` reducer: it would add up every data point Grafana fetched, so its value would depend on Grafana's sampling step. To alert on a total, compute it in the query, for example `query: increase(http_requests_total[10m])` with `threshold: { op: gt, value: 1000 }`.

The operator builds three steps from these: A runs the query, B reduces it, C applies the threshold and is the alert's condition. Dry-run shows them.

**Full form:** Grafana's own query model, for anything the simple form can't express, such as several queries, maths between them, or datasources that don't use `expr` queries. This is the same alert as the quick start:

```yaml
apiVersion: monitoring.grafana-operator.io/v1alpha1
kind: GrafanaAlertRule
metadata:
  name: high-error-rate
  namespace: my-service
spec:
  title: "High Error Rate"
  folder: "my-service"
  condition: "C"
  for: "5m"
  labels:
    team: platform
  data:
    # A: the error rate (5xx requests as a share of all requests)
    - refId: A
      datasourceUid: "grafanacloud-prom"
      relativeTimeRange: { from: 600, to: 0 }
      model:
        refId: A
        expr: 'sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m]))'
    # B: reduce the series to a single number
    - refId: B
      datasourceUid: "__expr__"
      model:
        refId: B
        type: reduce
        expression: A
        reducer: last
    # C: the condition — fire when the error rate is above 5%
    - refId: C
      datasourceUid: "__expr__"
      model:
        refId: C
        type: threshold
        expression: B
        conditions:
          - evaluator: { type: gt, params: [0.05] }
```

`condition` must name one of the `refId`s in `data`.

**Fields for both forms:**

| Field | Meaning | Default |
|---|---|---|
| `title`, `folder` | The rule's title and the Grafana folder it lives in (created if missing) | required |
| `group` | The Grafana rule group | the resource's name |
| `interval` | How often the group is evaluated | `1m` |
| `for` | How long the condition must hold before the alert fires | `5m` |
| `noDataState` | State when the query returns no data, such as `NoData`, `Alerting` or `OK` | `NoData` |
| `execErrState` | State when the query fails, such as `Error`, `Alerting` or `OK` | `Error` |
| `labels`, `annotations` | Added to the rule; labels also drive notification policy routing | |
| `notificationSettings.receiver` | Send straight to this contact point, bypassing notification policies | |
| `pause` | Pause evaluation | `false` |

`notificationSettings.policyName` is accepted but has no effect, and the status says so: Grafana routes alerts to notification policies by their labels, so set labels that match the policy.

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

Grafana shows the `title` inside `json`. `spec.title` is used only when the JSON has no title of its own. If the two differ, the dashboard still syncs with the JSON title, and its status says `spec.title` is ignored (`kubectl get grafanadashboards -o wide` shows it). Dry-run reports the same warning.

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

Notes on SLOs:

- Only `ratio` indicators are supported.
- `good` and `total` should be plain metric selectors, like `http_requests_total{status!~"5.."}`. Grafana adds `rate()` and `sum()` itself. If you write `sum(rate(metric[5m]))`, the operator strips that outer wrapping for you; anything more complex is sent unchanged.
- `grouping` is sent as the SLO's group-by labels.
- `alert.enabled: true` turns on Grafana's fast-burn and slow-burn alerts. Grafana sets their windows and thresholds itself, so `burnRateRules` is currently not sent to Grafana.

---

## Drift correction

The operator enforces the desired state defined in your CRDs. The behaviour differs by resource type:

Every resource is checked against Grafana every 10 minutes (`GRAFANA_OPERATOR_RESYNC_INTERVAL`), as well as whenever its YAML changes.

**Dashboards** — can be edited in the Grafana UI, but edits are temporary. Grafana bumps a dashboard's version on every save; when the operator sees a version it didn't write, it restores the YAML-defined dashboard on the next check. A deleted dashboard is recreated.

**Alert rules** — the Grafana provisioning API locks alert rules from UI editing entirely. The banner "This alert rule cannot be edited through the UI" is intentional — it enforces that all changes must go through Git. A rule deleted in Grafana is recreated on the next check.

**SLOs** — the operator manages the SLO *definition* (target, time window, indicator queries). A deleted SLO is recreated on the next check; edits made in the UI are reverted the next time the YAML changes or on force-sync. Note: Grafana auto-generates a companion SLO dashboard when an SLO is created — that dashboard is owned by Grafana, not the operator, so its panels are not managed or reverted.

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

## Local dry-run testing

Print the exact payloads the operator would send to Grafana, and catch mistakes such as a `condition` that names no query. Dry-run checks each resource against the CRDs themselves, so it rejects exactly what `kubectl apply` would: missing required fields, values outside the allowed list, and the alert form rules. Dry-run never contacts Grafana or a cluster, even if your Grafana credentials are set in your shell.

```bash
# Works for GrafanaAlertRule, GrafanaDashboard and GrafanaSLO,
# and for files with several resources separated by ---
go run . --dry-run-file path/to/my-alert.yaml

# or
make dry-run FILE=path/to/my-alert.yaml
```

Folder UIDs are shown as a placeholder, since they are only known once the folder exists in Grafana. (`TEST_LOCAL_ALERT_FILE=... go run .` still works as an older spelling.)

Setting `dryRun: true` in a resource's spec is different: the operator running in your cluster then skips that resource entirely.

---

## Configuration

The operator is configured via environment variables on the deployment:

| Variable | Required | Default | Description |
|---|---|---|---|
| `GRAFANA_CLOUD_URL` | Yes | — | Your Grafana Cloud instance URL |
| `GRAFANA_CLOUD_API_KEY` | Yes | — | Grafana service account token (Editor role) |
| `CLUSTER_ID` | Yes | — | Unique identifier for this cluster |
| `GRAFANA_OPERATOR_RESYNC_INTERVAL` | No | `10m` | How often each resource is checked against Grafana for drift |
| `GRAFANA_OPERATOR_RECONCILE_INTERVAL` | No | `1h` | How often Grafana is scanned for leftover resources whose CR no longer exists (alerts, dashboards and SLOs) |
| `ZAP_DEV_MODE` | No | `false` | Set to `true` for human-readable dev logs. Leave unset (or `false`) in production for structured JSON output. |

Command-line flags:

| Flag | Default | Description |
|---|---|---|
| `--leader-elect` | `false` (`true` in `deployment.yaml`) | Only one replica syncs at a time. Needed if you run more than one replica. |
| `--metrics-bind-address` | `:8080` | Prometheus metrics endpoint. `0` disables it. |
| `--health-probe-bind-address` | `:8081` | `/healthz` and `/readyz` endpoints |
| `--dry-run-file` | — | Print payloads for a YAML file and exit (see above) |

---

## Security

- **Who can write to Grafana:** anyone who can create `GrafanaAlertRule`, `GrafanaDashboard` or `GrafanaSLO` resources, in any namespace, can create content in your Grafana org using the operator's API key. In a shared cluster, grant those permissions only to people you would trust with Grafana Editor access.
- **The operator's own permissions** are limited to its three resource types, plus leases and events in its own namespace. It cannot read Secrets.
- **The container** runs as non-root on a distroless image with a read-only filesystem and all Linux capabilities dropped.
- **Reporting a vulnerability:** see [SECURITY.md](SECURITY.md).

---

## Multi-cluster setup

Multiple clusters can point at the same Grafana Cloud org as long as each has a unique `CLUSTER_ID`. The operator tags every resource it creates with `createdby=operator` and `cluster=<CLUSTER_ID>`, and will never modify or delete resources owned by a different cluster, or resources it did not create. If it cannot check who owns a resource (for example, Grafana returns an error), it does nothing and retries later. Labels you set in your YAML cannot override these two.

---

## Relationship to the official Grafana operator

The official [grafana/grafana-operator](https://github.com/grafana/grafana-operator), built by Grafana Labs, is the broad, general-purpose choice. It can deploy Grafana in your cluster, and it also manages external instances, including Grafana Cloud. It covers far more of Grafana than this operator: dashboards, folders, datasources, library panels, alert rule groups, contact points, notification policies, mute timings and more.

This operator is deliberately narrower. It focuses on what Grafana Cloud teams need when several services and clusters share one org:

- **SLOs as code**, through the Grafana Cloud SLO app. At the time of writing, the official operator has no dedicated SLO resource.
- **Cluster ownership**: every resource is tagged with the `CLUSTER_ID` that created it, and the operator never changes or deletes anything owned by another cluster or created by hand (see [Multi-cluster setup](#multi-cluster-setup)).
- **Orphan cleanup**: Grafana resources whose CR no longer exists are removed, even if the operator was down when the CR was deleted.
- **Offline dry-run**: shows exactly what would be sent to Grafana, without credentials or a cluster.

If you need anything beyond dashboards, alert rules and SLOs, use the official operator. The two use different API groups (`grafana.integreatly.org` and `monitoring.grafana-operator.io`), so their CRDs can be installed in the same cluster. Both define a `GrafanaDashboard` kind, so in a cluster with both, use the full name with kubectl, for example `kubectl get grafanadashboards.monitoring.grafana-operator.io`.

---

## Development

```bash
# Run tests (uses a fake Grafana API; no account needed)
make test

# Run vet, tests and the vulnerability check
make check

# Lint
make lint

# Build binary
make build

# Regenerate CRDs and deepcopy code after changing api/ types
make manifests generate

# Build Docker image
make docker-build IMG=my-registry/grafana-cloud-operator:dev

# Regenerate and validate the OLM bundle (OperatorHub) after changing config/
make bundle-validate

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
│   ├── dryrun/             # Offline payload rendering for --dry-run-file
│   └── grafanautil/        # Grafana API client, ownership rules, folders, UIDs
├── config/
│   ├── crd/bases/          # Generated CRD manifests
│   ├── rbac/               # ServiceAccount, ClusterRole, leader election Role
│   ├── manager/            # Namespace and Deployment
│   ├── manifests/          # OLM CSV text and icon, used by make bundle
│   └── samples/            # Example resources and the Secret template (not applied by make deploy)
├── bundle/                 # Generated OLM bundle for OperatorHub (make bundle)
├── hack/bundle/            # Generator for bundle/
├── test/testdata/          # Example resources, checked by the test suite
└── main.go
```

---

## Contributing

Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md) for how to get started.

---

## License

Apache 2.0 — see [LICENSE](LICENSE).
