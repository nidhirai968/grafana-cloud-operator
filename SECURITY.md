# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for security problems.

Report them privately through GitHub instead: open the repository's **Security** tab and choose **Report a vulnerability**. You'll get a reply within a week, and a fix or a plan within 30 days of confirming the issue.

Useful things to include:

- What an attacker could do, and what access they need first
- Steps to reproduce, or a proof of concept
- The version or commit you tested

## Supported versions

Security fixes go into the latest release. This project is pre-1.0 in API terms (`v1alpha1`), so please upgrade to the newest version before reporting.

## Scope

In scope: the operator's code, its container image, and the manifests in `config/`.

Out of scope: Grafana Cloud itself (report those to [Grafana Labs](https://grafana.com/security/)), and clusters where untrusted users are allowed to create this operator's resources. See the Security section of the README for that trust model.
