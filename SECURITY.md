# Security Policy

## Project status

Open-Chat is **beta software**. The project has **not been fully
security-audited**, and we do **not** guarantee security updates for any
specific version or release. You use this software at your own risk. See
[`NOTICE`](./NOTICE) for the licensing and component status.

## Reporting a vulnerability

Please report security issues or hardening proposals by email to:

**tim+security@timschupp.de**

Please do **not** open a public GitHub issue for a suspected vulnerability.

Due to the volume of reports and the significant share of LLM-assisted
contributions in this project, we cannot review every report immediately.
Each report is handled individually and may take time to triage.

## Bounties

There is no official bug-bounty program. However, very high impact and
directly exploitable vulnerabilities may still be rewarded on a per-report
basis, at our sole discretion.

## Disclosure and remediation

Where a report can be verified, we intend to publish an audit log and document
the resolution of the vulnerability. There is no formal disclosure process
established yet; we plan to define one in the future.

## Supported versions

Because the project is in beta, **no version receives guaranteed security
updates**.

| Version       | Security updates      |
| ------------- | --------------------- |
| Any / beta    | None guaranteed       |

## Coding sandbox credential isolation

Coding sandboxes are **zero-credential** runtimes (ci#1951). A sandbox that
serves a coder interaction is never given platform credentials, on any backend:

- No Kubernetes ServiceAccount token is projected into the sandbox pod:
  the pod spec sets `automountServiceAccountToken: false` and carries no
  `kube-api-access` projected volume, so `/var/run/secrets/kubernetes.io/serviceaccount`
  does not exist inside the container.
- No in-cluster API credentials (`KUBERNETES_SERVICE_HOST`/`PORT`, service
  account token files, or a kubeconfig copied into the sandbox) are reachable
  from the sandbox process environment.
- The sandbox image runs as an unprivileged user with no host mounts, no
  Docker/container-runtime socket, and no provider API keys injected into its
  environment.

All privileged work — repository access, pushing branches, opening pull
requests, reading and writing tracker issues, running CI, and reaching any
credentialed integration — goes through the **brokered server-side tooling**
(`coder_git`/`git_*`, `coder_bash` inside the sandbox for unprivileged work
only). The sandbox asks the Open-Chat backend to perform a privileged
operation; it never holds the credential that operation needs.

Regression coverage lives next to the sandbox backend: the Kubernetes backend
of the sandboxes integration asserts that the rendered pod spec keeps
`automountServiceAccountToken` false, defines no projected ServiceAccount
token volume, and exposes no ServiceAccount token path to the container. A
sandbox that would mount a ServiceAccount token fails that test rather than
reaching production.

## Scope

This policy applies to the source code in this repository. Private
(proprietary) components and integrations described in [`NOTICE`](./NOTICE)
are excluded from the public grant and are handled separately.
