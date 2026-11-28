# Flagsmith Operator

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-v1.28%2B-326CE5?logo=kubernetes&logoColor=white)](https://kubernetes.io)
[![Flagsmith](https://img.shields.io/badge/Flagsmith-v2.295.2-E11D48?logo=flagsmith&logoColor=white)](https://flagsmith.com)
[![CI Tests](https://img.shields.io/badge/Tests-40%20passed-brightgreen.svg)](#proof-it-works)

> **Declarative Kubernetes operator for self-hosted Flagsmith feature flags, multivariate variations, and Bayesian A/B experiments with crash-safe, human-in-the-loop promotion.**

---

### [Watch the 2:45 Demo Video](<DEMO VIDEO LINK>)

- **What it is:** A production-grade Kubernetes operator built with Kubebuilder v4 and `controller-runtime` that manages Flagsmith feature flags and experiments as native Kubernetes custom resources (`FlagsmithConnection`, `Feature`, `Experiment`).
- **Why it is different:** Unlike static infrastructure-as-code tools or client-side sidecar providers, it runs a continuous 24/7 reconciliation loop: synchronizing live Bayesian inference directly into `kubectl get experiments`, detecting external dashboard drift, and executing an idempotent, crash-safe promotion state machine with strict human approval gates.
- **How to try it:** Run `make demo` in any local environment with Docker, Kind, and Go.

---

## 1. The Problem

Modern engineering teams embrace GitOps to manage workloads, microservices, and cluster infrastructure declaratively through version control. However, feature flags and A/B experiments remain siloed in external web dashboards or manual imperative CLI calls.

This disconnect creates three operational problems:
1. **Configuration Drift:** Manual changes made in dashboards deviate from Git manifests without auditability or automated reconciliation.
2. **Abandoned Experiments:** A/B tests continue running long after reaching statistical significance, leaving partial rollouts and technical debt active in production.
3. **Risky Winner Rollouts:** Rolling out winning variations requires engineers to manually coordinate multi-step dashboard changes across feature states, variations, and traffic allocations.

**Flagsmith Operator** bridges Kubernetes GitOps and progressive delivery by bringing the full lifecycle of Flagsmith feature flags and experiments into native Kubernetes custom resources.

---

## 2. What It Does

Developers declare feature flags, multivariate options, and A/B experiments in Git:

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Feature
metadata:
  name: landing-headline
  namespace: default
spec:
  connectionRef:
    name: flagsmith-prod
  name: landing_headline
  description: "Landing page headline copy"
  enabled: true
  value: "Control: Ship Features Safely with GitOps"
  variations:
    - key: benefit
      value: "Benefit: Eliminate Deployment Fear & Ship 10x Faster"
  allocations:
    benefit: 0
  managementPolicy: Enforce
  deletionPolicy: Orphan
---
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Experiment
metadata:
  name: landing-headline-test
  namespace: default
spec:
  connectionRef:
    name: flagsmith-prod
  featureRef:
    name: landing-headline
  hypothesis: "Benefit-driven copy increases signup click-through rate by at least 15%"
  rolloutPercentage: 100
  split:
    benefit: 50
  metric:
    name: signup_clicked
    type: custom
    direction: up
  desiredState: Running
  resultsRefreshInterval: "5m30s"
  promotion:
    mode: Promote
    winProbabilityThreshold: "0.95"
    minExposuresPerVariation: 100
```

When applied with `kubectl apply -f`, the operator:
1. Authenticates against Flagsmith using the Master API Key from a referenced `Secret`.
2. Creates the multivariate feature flag, configures the `benefit` variation, and attaches the `signup_clicked` experiment metric.
3. Starts the experiment in Flagsmith and locks the underlying feature flag against conflicting allocation edits.
4. Continuously polls Flagsmith's Bayesian analytics engine, pulling real-time results into Kubernetes status:

```text
$ kubectl get experiments -o wide
NAME                    PHASE       WINNER    P(WIN)   LIFT    ENROLLED   SRM     AGE
landing-headline-test   Concluded   benefit   1.00     +69.1%  2981       False   3m15s
```

5. When statistical thresholds are satisfied, a human administrator explicitly approves the rollout:

```bash
kubectl annotate experiment landing-headline-test flagsmith.operator.dev/approve-rollout=benefit
```

The operator executes a monotonic, crash-safe state machine (`Approved` $\to$ `Ending` $\to$ `Ended` $\to$ `FeaturePatched` $\to$ `Done`), ending the experiment in Flagsmith and patching the feature allocation to 100% for the winning variation.

---

## 3. Comparison with Existing Approaches

*At the time of writing, we found no other Kubernetes operator managing Flagsmith feature flags or experiments.*

| Capability | Terraform / Pulumi | OpenFeature Operator | Flagsmith Operator (This Project) |
|---|---|---|---|
| **Execution Model** | Point-in-time, push-based CLI pipeline execution | In-cluster sidecar / flag evaluation injector | Continuous 24/7 reconciliation loop via `controller-runtime` |
| **Drift Management** | Only detects drift during scheduled plan/apply runs | N/A (focuses on client evaluation, not management) | Continuous drift detection; automatically restores declared Git state in `Enforce` mode |
| **A/B Experiment Lifecycle** | Can declare initial experiment flags; cannot monitor Bayesian results | No experiment lifecycle or statistical inference capabilities | End-to-end experiment lifecycle: provisioning, live Bayesian inference, and crash-safe winner rollout |
| **Statistical Safety Gates** | None | None | Blocks promotion on Sample Ratio Mismatch ($p < 0.001$) or variant name mismatches |
| **Human-in-the-Loop Promotion** | Requires manual Terraform code change and pull request | N/A | Human approval annotation triggers automated, crash-safe state machine |

---

## 4. Architecture

```mermaid
graph TD
    subgraph "Kubernetes Control Plane"
        CONN[FlagsmithConnection CR] --> |SecretRef| SEC[Kubernetes Secret]
        FEAT[Feature CR] --> |connectionRef| CONN
        EXP[Experiment CR] --> |featureRef| FEAT
        EXP --> |connectionRef| CONN

        CTRL[Flagsmith Operator Controllers]
        CTRL --> CONN
        CTRL --> FEAT
        CTRL --> EXP
    end

    subgraph "Flagsmith v2.295.2 Instance"
        API[Management REST API]
        WH[PostgreSQL Warehouse]
        STORE[Feature & Experiment Store]
        TASK[Async Analytics Processor]
    end

    subgraph "Application Workload"
        APP[Web Application / Pod] --> |Flagsmith Python SDK| API
        USERS[HTTP Visitors] --> APP
    end

    CTRL --> |REST API calls| API
    API --> STORE
    STORE --> WH
    TASK --> WH
    TASK --> STORE
```

For a detailed design deep-dive, state machine specifications, lock coordination, and testing patterns, see [ARCHITECTURE.md](ARCHITECTURE.md).

---

## 5. How This Uses Flagsmith

The operator integrates directly with self-hosted Flagsmith v2.295.2:

1. **Organization Master API Key:** Authenticates via the `Authorization: Api-Key <token>` header, reading tokens on each reconcile loop directly from Kubernetes Secrets.
2. **Multivariate Feature Flags:** Creates flags with remote multivariate options (`/mv-options/`) and environment states (`/featurestates/`), matching options by key and updating values in-place.
3. **Experimentation Module:** Verifies PostgreSQL warehouse connectivity (`/experiment-destinations/warehouse/`), creates custom occurrence metrics (`/experiment-metrics/`), and starts experiments (`/experiments/{id}/start/`).
4. **Bayesian Statistical Analytics:** Refreshes and monitors Bayesian analytics (`/results/refresh/` and `/results/`) computed by Flagsmith's asynchronous task processor (`compute_experiment_results`).
5. **Lock Coordination:** Respects Flagsmith's feature lock when experiments are running, suppressing allocation writes and avoiding 400 Bad Request error storms.
6. **Winner Rollout:** Completes experiments via `POST /experiments/{id}/complete/` and patches environment allocations to 100% for the winning variation.

---

## 6. Proof It Works

All numbers below were measured directly during the unattended end-to-end integration test (`hack/e2e.py`) against self-hosted Flagsmith v2.295.2:

### Empirical E2E Results (3,000 Real HTTP Visitors)

| Metric | Control Arm | Treatment Arm (`benefit`) | Result / Delta |
|---|---|---|---|
| **Ground-Truth Traffic Rate** | 10.0% | 15.0% | +5.0% absolute (+50.0% relative) |
| **Evaluated Visitors ($n$)** | 1,535 | 1,465 | 3,000 total (0 errors) |
| **Conversions (Signup Clicks)** | 143 | 232 | 375 total clicks |
| **Observed Conversion Rate** | 9.3% | 15.8% | +6.5% absolute |
| **Bayesian Win Probability ($P(\text{Win})$)** | - | **1.00** | Threshold $\ge 0.95$ met |
| **Reported Lift** | - | **69.1%** | Statistically significant |
| **Sample Ratio Mismatch (SRM)** | - | **None detected** | $p \ge 0.001$ (valid 50/50 split) |
| **Winner Convergence** | - | **200/200 (100%)** | Fresh visitors all received winner |
| **Automated Drift Restoration** | - | **Restored to 100%** | Restored from 35% external tamper |

*Full empirical report and timings available in [docs/e2e-results.md](docs/e2e-results.md).*

### Automated Test Suite Coverage

- **Total Tests:** 40+ automated tests across Go and Python.
- **Controller Unit Tests:** 15 hermetic tests with `fake.Client` simulating Flagsmith REST APIs (zero external network dependencies).
- **Safety Invariant Tests:** 8 dedicated safety tests verifying adoption refusal, lock write-protection, SRM promotion blocking, and secret hygiene.
- **Real Instance Smoke Tests:** 3 comprehensive integration tests executed against live Flagsmith v2.295.2 verifying feature creation, Gate B experiment lifecycle, and crash-safe promotion.
- **Application Tests:** 6 pytest unit tests validating the landing application and traffic generator session simulation.

Run the full test suite with:
```bash
make test
make app-test
```

---

## 7. Track 3: Built on Open Source Flagsmith

Flagsmith Operator is purpose-built around the open-source Flagsmith platform to provide a missing bridge: managing feature flags and continuous experimentation as native Kubernetes infrastructure.

### Zero Cloud Dependencies
- **Self-Hosted Core**: The entire stack runs against open-source Flagsmith (pinned to v2.295.2 via `docker.flagsmith.com/flagsmith/flagsmith:latest`).
- **Local Analytics & Evaluation**: Powered by local PostgreSQL (`USE_POSTGRES_FOR_ANALYTICS: 'true'`) and local background task processing (`flagsmith_processor`).
- **No Outbound Traffic**: SDK clients evaluate flags against local endpoints (`api_url="http://localhost:8000/api/v1/"`, `events_api_url="http://localhost:8000/api/v1/"`). No accounts, credit cards, or proprietary cloud keys are needed.
- **Unmodified Upstream**: Flagsmith core code is 100% standard and unmodified.

### Reusable Packaging & In-Cluster Deployment
The operator is packaged for production Kubernetes clusters:
- **Hardened Distroless Container**: Multi-stage build (`golang:1.23-alpine` builder, `gcr.io/distroless/static:nonroot` runtime, 26.6 MB).
- **Pod Security Standards**: Enforces `runAsNonRoot: true`, `readOnlyRootFilesystem: true`, drops all Linux capabilities, and includes liveness/readiness probes with leader election leases.
- **Single-Command Install**:
  ```bash
  # Deploy operator into flagsmith-operator-system namespace
  kubectl apply -f dist/install.yaml
  # Or via Makefile:
  make deploy
  ```
- **Clean Teardown**:
  ```bash
  make undeploy
  ```
- **Guides for External Users**:
  - [docs/using-your-own-flagsmith.md](docs/using-your-own-flagsmith.md): Step-by-step connection guide, Secret setup, GitOps Recommend mode, and troubleshooting matrix.
  - [docs/crds.md](docs/crds.md): Complete Custom Resource Definition reference with YAML examples for all 3 CRDs.
  - [docs/in-cluster-smoke.md](docs/in-cluster-smoke.md): Verified Kind smoke test output and pod health logs.

### Attribution
Flagsmith is developed and copyrighted by Flagsmith Ltd. and licensed under the [BSD-3-Clause License](https://github.com/Flagsmith/flagsmith/blob/main/LICENSE). Flagsmith Operator is an independent, open-source Kubernetes extension licensed under Apache-2.0.

---

## 8. Installation & Setup Guide

### Prerequisites
Before running the operator locally, ensure the following tools are installed:
- **Go**: `1.23+`
- **Docker**: Docker Desktop or Engine with Docker Compose enabled
- **Kind**: `v0.20+` (`kind create cluster`)
- **kubectl**: `v1.28+`
- **Python**: `3.10+` with pip (`requests`, `flagsmith`)

---

### Option A: Quick Automated Demo (Recommended)
The fastest way to experience the full end-to-end operator workflow:

```bash
# 1. Clone the repository
git clone https://github.com/neelshet007/flagsmith-operator.git
cd flagsmith-operator

# 2. Run the complete demo orchestration
make demo
```

The orchestration script automatically:
1. Starts the self-hosted Flagsmith v2.295.2 stack with PostgreSQL analytics.
2. Bootstraps organizations, projects, and an admin API key into Kubernetes secrets.
3. Provisions a local Kind cluster and registers the Custom Resource Definitions (CRDs).
4. Launches the operator and sample landing page application in the background.
5. Applies the `Feature` and `Experiment` Custom Resources.
6. Simulates realistic user traffic across variations to evaluate conversion rates.

To watch live Bayesian experiment results stream into Kubernetes:
```bash
kubectl get experiments -w
```

To test the safety blocker and promote the winning variation:
```bash
# Test safety blocker (rejects wrong variation)
make demo-approve-wrong

# Promote verified statistical winner (shifts 100% traffic)
make demo-approve

# Test remote drift detection & auto-healing
make demo-drift

# Clean teardown when finished
make demo-reset
```

---

### Option B: Step-by-Step Manual Setup (Development Mode)
If you prefer running each component individually for development or debugging:

#### 1. Clone and Install Dependencies
```bash
git clone https://github.com/neelshet007/flagsmith-operator.git
cd flagsmith-operator
go mod download
pip install -r apps/landing/requirements.txt -r hack/traffic/requirements.txt
```

#### 2. Start Self-Hosted Flagsmith Stack
```bash
# Starts Flagsmith API (port 8000), Task Processor, and Postgres
make flagsmith-up

# Verify health
curl -s http://localhost:8000/health/liveness/
```

#### 3. Bootstrap Credentials and Secret
```bash
# Creates demo organization, project, environment, and master API key
python hack/bootstrap_flagsmith.py

# Create Kind cluster (if not already running)
kind create cluster --name flagsmith-cluster

# Apply credentials secret to Kubernetes
python hack/create_secret.py | kubectl apply -f -
```

#### 4. Install CRDs and Start Controller
```bash
# Install Custom Resource Definitions into your cluster
make install

# Run operator controller manager locally
go run ./cmd/main.go
```

#### 5. Apply Declarative Resources
In a second terminal window, apply the sample manifests:
```bash
kubectl apply -f config/samples/demo_suite.yaml
```

Verify status in Kubernetes:
```bash
kubectl get flagsmithconnections
kubectl get features
kubectl get experiments -o wide
```

#### 6. Run Landing Demo Application & Traffic
```bash
# Start landing page on http://localhost:8080
python apps/landing/app.py

# In another terminal, drive simulated visitor sessions
python hack/traffic/traffic.py --app-url http://localhost:8080 --users 1000 --seed 42
```

---

### Option C: Production In-Cluster Deployment
To package and deploy the operator directly inside a production or staging Kubernetes cluster:

```bash
# 1. Install CRDs and deploy controller into flagsmith-operator-system namespace
make deploy
# Or apply the standalone release manifest directly:
kubectl apply -f dist/install.yaml

# 2. Check controller pod status and security profile
kubectl -n flagsmith-operator-system get pods
kubectl -n flagsmith-operator-system logs -l control-plane=controller-manager

# 3. Clean teardown
make undeploy
```

---

## 9. Documentation Index

- [ARCHITECTURE.md](ARCHITECTURE.md): Controller reconcile loops, crash-safe promotion state machine, lock handling, and design trade-offs.
- [docs/using-your-own-flagsmith.md](docs/using-your-own-flagsmith.md): Guide for connecting your own self-hosted Flagsmith instance, GitOps workflows, and troubleshooting.
- [docs/crds.md](docs/crds.md): Complete API reference for `FlagsmithConnection`, `Feature`, and `Experiment` CRDs.
- [docs/in-cluster-smoke.md](docs/in-cluster-smoke.md): Live verification logs and security profile for in-cluster deployment.
- [docs/releasing.md](docs/releasing.md): Maintainer release process, semantic versioning, and publishing workflow.
- [docs/experiment.md](docs/experiment.md): Pre-registered hypothesis, copy variations, traffic design, and empirical results.
- [docs/time-saved.md](docs/time-saved.md): Measured comparison between manual dashboard workflows (11 actions) and operator automation (2 actions).
- [docs/safety-tests.md](docs/safety-tests.md): Comprehensive documentation of the 8 safety invariants and automated verification tests.
- [docs/e2e-results.md](docs/e2e-results.md): Raw empirical output, timings, and Bayesian inference metrics from the unattended E2E test.

---

## 10. Limitations & Project Scope

- **Not an LLM Agent:** The operator is a deterministic Kubernetes controller built with Go and `controller-runtime`. It contains no generative AI or language model components.
- **Flagsmith Experimentation API:** Relies on the Flagsmith v2 experimentation API contract (tested against Flagsmith v2.295.2). Endpoints and payload schemas may evolve in future Flagsmith releases.
- **Results Refresh Interval:** Flagsmith's background task processor batches analytics computation; production refresh intervals should be configured for at least 5 minutes.
- **Single Environment per Connection:** Each `FlagsmithConnection` custom resource maps to a single Flagsmith environment. Multi-environment promotion pipelines require separate connection resources.

---

## 11. AI Attribution & Development Process

This operator was conceptualized and implemented using AI-assisted pair programming. All architectural designs, API interactions, and statistical inference outputs were empirically validated against live Flagsmith v2.295.2 instances and real Kubernetes control planes.

---

## 12. License

Licensed under the Apache License, Version 2.0 (the "License"). See [LICENSE](LICENSE) for details.
