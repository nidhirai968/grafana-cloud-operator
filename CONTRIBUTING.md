# Contributing to grafana-cloud-operator

Thanks for your interest in contributing! This document covers how to get set up, what to work on, and how to submit changes.

## Getting started

### Prerequisites

- Go 1.26+ (see `go.mod`)
- `kubectl` + a local cluster (kind or minikube work fine)
- A Grafana Cloud account (free tier is enough for most testing)
- Docker (for building images)

### Fork and clone

```bash
git clone https://github.com/nidhirai968/grafana-cloud-operator.git
cd grafana-cloud-operator
go mod download
```

### Run the tests

```bash
make test    # unit tests, using a fake Grafana API; no account needed
make check   # vet + tests + vulnerability check
make lint    # golangci-lint
```

### Run locally against a cluster

```bash
export GRAFANA_CLOUD_URL=https://your-instance.grafana.net
export GRAFANA_CLOUD_API_KEY=your-api-key
export CLUSTER_ID=local-dev

# Install CRDs first
make install

# Run the operator
go run .
```

---

## What to work on

The easiest place to start is open issues tagged `good first issue`. A few areas where help is especially welcome:

- **Kubernetes Events** — emit `Synced` / `SyncFailed` events so problems show up in `kubectl describe`.
- **Prometheus metrics** — counters for syncs and Grafana API latency.
- **Helm chart** — a Helm chart for deploying the operator would make installation easier for most users.
- **More SLO query types** — the SLO controller currently only supports `ratio` queries; adding `threshold` type support would broaden compatibility.

---

## Submitting a PR

1. Create a branch from `main`: `git checkout -b my-feature`
2. Make your changes, including tests where appropriate
3. Run `make check` and `make lint` to ensure nothing is broken. If you changed anything in `api/`, run `make manifests generate` and commit the result (CI checks this). If you changed `api/`, `config/` or the CSV text in `config/manifests/`, also run `make bundle` and commit `bundle/` (CI checks this too)
4. Open a pull request with a clear description of what changed and why
5. Link any relevant issues

Please keep PRs focused — one thing per PR makes review faster.

---

## Code style

- Standard Go formatting (`go fmt`)
- Controller-runtime patterns — follow the existing reconciler structure
- Errors should be returned and requeued where appropriate (prefer `ctrl.Result{}, err` over `ctrl.Result{}, nil` for transient failures)
- Log messages use the structured `logger.Info` / `logger.Error` style — avoid bare `fmt.Println`

---

## Releasing (maintainers)

1. In the `Makefile`, set `VERSION` to the new version and `REPLACES` to the previous released version (the one OLM upgrades from). Set the image tag in `config/manager/deployment.yaml` to the new version.
2. Regenerate and validate the OLM bundle. CI regenerates it with the `Makefile` defaults and fails if `bundle/` differs, so commit the result:
   ```bash
   make bundle-validate
   ```
   `bundle/` is generated from `config/`; edit the catalog text in `config/manifests/csv-base.yaml`, never `bundle/` itself.
3. Merge to `main`, then tag: `git tag vX.Y.Z && git push origin vX.Y.Z`. CI publishes the image and the GitHub release.
4. For OperatorHub, copy `bundle/manifests` and `bundle/metadata` into `operators/grafana-cloud-operator/X.Y.Z/` in a fork of `k8s-operatorhub/community-operators` and open a pull request there.

---

## Questions?

Open a GitHub Discussion or an issue — happy to help get you oriented.
