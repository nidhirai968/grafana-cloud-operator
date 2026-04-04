# Contributing to grafana-operator

Thanks for your interest in contributing! This document covers how to get set up, what to work on, and how to submit changes.

## Getting started

### Prerequisites

- Go 1.22+
- `kubectl` + a local cluster (kind or minikube work fine)
- A Grafana Cloud account (free tier is enough for most testing)
- Docker (for building images)

### Fork and clone

```bash
git clone https://github.com/nidhirai968/grafana-cloud-operator.git
cd grafana-operator
go mod download
```

### Run the tests

```bash
make test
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

- **Dashboard drift correction** — the alert and SLO controllers already detect and re-apply changes using hash comparison; the dashboard controller currently skips re-upload if a dashboard exists, so manual edits in Grafana UI are not reverted. Implementing this would make dashboards consistent with the other controllers.
- **Tests** — current tests only cover dry-run paths; integration tests against a real (or mocked) Grafana API would be valuable.
- **HTTP client timeouts** — `http.DefaultClient` is used without timeouts; wrapping calls with a configured client with sensible defaults would improve resilience.
- **Helm chart** — a Helm chart for deploying the operator would make installation easier for most users.
- **More SLO query types** — the SLO controller currently only supports `ratio` queries; adding `threshold` type support would broaden compatibility.

---

## Submitting a PR

1. Create a branch from `main`: `git checkout -b my-feature`
2. Make your changes, including tests where appropriate
3. Run `make test` and `go vet ./...` to ensure nothing is broken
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

## Questions?

Open a GitHub Discussion or an issue — happy to help get you oriented.
