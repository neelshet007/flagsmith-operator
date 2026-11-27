# Flagsmith Operator Architecture

This document describes the internal architecture, design principles, controller reconcile lifecycles, and safety guarantees of the `flagsmith-operator`.

---

## 1. High-Level Architecture Overview

The `flagsmith-operator` is a Kubernetes operator built with the Kubebuilder v4 framework and `controller-runtime`. It manages Flagsmith feature flags and A/B experiments as native Kubernetes custom resources (`FlagsmithConnection`, `Feature`, and `Experiment`).

```mermaid
graph TD
    subgraph "Kubernetes Cluster"
        CR_CONN[FlagsmithConnection CR] --> |Ref| SEC[Kubernetes Secret<br/>Master API Key]
        CR_FEAT[Feature CR] --> |connectionRef| CR_CONN
        CR_EXP[Experiment CR] --> |featureRef| CR_FEAT
        CR_EXP --> |connectionRef| CR_CONN
        
        K8S_CTRL[Flagsmith Operator Controllers]
        K8S_CTRL --> CR_CONN
        K8S_CTRL --> CR_FEAT
        K8S_CTRL --> CR_EXP
    end

    subgraph "Flagsmith Instance (v2.295.2)"
        FS_API[Flagsmith Management API]
        FS_WH[PostgreSQL Warehouse Connection]
        FS_FEAT[Feature & Multivariate Options]
        FS_ST[Environment Feature State & Allocations]
        FS_EXP[Experiment & Metric State]
        FS_PROC[Analytics Task Processor]
    end

    subgraph "Application Workload"
        APP[Landing App / Microservice]
        APP --> |Flagsmith Python SDK| FS_API
        VIS[End Users / Visitors] --> APP
    end

    K8S_CTRL --> |REST API calls| FS_API
    FS_API --> FS_FEAT
    FS_API --> FS_ST
    FS_API --> FS_EXP
    FS_EXP --> FS_WH
    FS_PROC --> FS_EXP
```

---

## 2. Custom Resources & Controller Responsibilities

### 2.1 FlagsmithConnection Controller (`FlagsmithConnection`)
- **Role:** Authentication gateway and root configuration resource.
- **Responsibilities:**
  - Reads the Master API Key from a referenced Kubernetes `Secret` (`spec.secretRef`).
  - Normalizes the base API URL (e.g. ensuring trailing slashes).
  - Validates credentials against Flagsmith (`GET /api/v1/projects/{project_id}/`).
  - Verifies presence of a configured PostgreSQL warehouse connection (`GET /api/v1/projects/{id}/experiment-destinations/warehouse/`).
  - Sets conditions: `Ready`, `WarehouseConfigured`.
  - Requeues healthy connections every 5 minutes; uses exponential backoff on auth failure.
  - Guarantees: Never prints API keys in logs, status conditions, or Kubernetes Events.

### 2.2 Feature Controller (`Feature`)
- **Role:** Manages feature flag lifecycles, multivariate variations, and per-environment rollout allocations.
- **Responsibilities:**
  - Reconciles flag existence in Flagsmith project.
  - Reconciles multivariate variations in-place: creates new options, updates existing option values/keys, and prunes removed options.
  - Manages environment state: enables/disables the flag, sets the control value, and sets percentage allocations for variations.
  - Detects and handles experiment lock state: if `Feature.status.lockedByExperiment` is `true`, the controller refuses to mutate allocations or variations, preventing conflict with active experiments.
  - Reconciles drift between declared Kubernetes spec and Flagsmith dashboard state based on `spec.managementPolicy` (`Enforce` vs `Observe`).
  - Supports `spec.deletionPolicy`: `Orphan` (leaves remote flag intact when CR is deleted) or `Delete` (removes remote flag).

### 2.3 Experiment Controller (`Experiment`)
- **Role:** Manages A/B experiment lifecycles, metric bindings, Bayesian results synchronization, and winner promotion.
- **Responsibilities:**
  - Validates split configuration: sum of variant weights must equal 100%, and all referenced variations must exist on the underlying `Feature`.
  - Provisions the experiment metric in Flagsmith if not already present.
  - Provisions the experiment in Flagsmith in `Draft` state; transitions to `Running` when `spec.desiredState: Running` is declared.
  - Sets `Feature.status.lockedByExperiment: true` upon experiment start.
  - Periodically polls Flagsmith for Bayesian analytics results (`usersEnrolled`, `winProbability`, `lift`, `credibleInterval`, `winningVariation`, `srmWarning`).
  - Implements the crash-safe promotion state machine when an experiment reaches `Concluded`.

---

## 3. Crash-Safe Promotion State Machine

Experiment conclusion and rollout promotion is a multi-step operation involving external API calls and Kubernetes resource mutations. To prevent split-brain rollouts or repeated actions across controller restarts, promotion uses an explicit, monotonic state machine stored in `status.promotion.step`.

```mermaid
stateDiagram-v2
    [*] --> None
    None --> Approved: Win Prob >= Threshold & Human Annotates CR
    Approved --> Ending: Transition to Ending State
    Ending --> Ended: Remote Flagsmith Experiment Ended (POST /complete/)
    Ended --> FeaturePatched: Feature Spec Updated to 100% Allocation
    FeaturePatched --> Done: Promotion Complete
    Done --> [*]
```

### Monotonic States:
1. **`None` (Initial):** Experiment is collecting data or running. No promotion initiated.
2. **`Approved`:** Experiment is concluded ($P(\text{Win}) \ge \text{threshold}$, $n \ge \text{minExposures}$, no SRM). The required human approval annotation (`flagsmith.operator.dev/approve-rollout=<winner>`) matches the statistical winner.
3. **`Ending`:** The operator is preparing to end the remote experiment.
4. **`Ended`:** The Flagsmith API has successfully completed the experiment (`POST /environments/{key}/experiments/{id}/complete/`). Results are frozen and the feature is unlocked.
5. **`FeaturePatched`:** The controller has patched the underlying `Feature` CR's `spec.allocations` to 100% for the winning variation.
6. **`Done`:** Terminal state. `status.phase` is set to `Ended`. The experiment cannot be re-promoted.

### Crash Resumption Guarantee:
If the operator crashes or restarts at any step:
- If crashed in `Approved`: The next reconcile resumes at `Approved` and attempts `Ending`.
- If crashed in `Ending` or `Ended`: The operator inspects remote Flagsmith state. If already ended in Flagsmith, it transitions directly to `Ended` without making duplicate `complete` calls, then proceeds to `FeaturePatched`.
- If crashed in `FeaturePatched`: The next reconcile observes the patched feature, sets `Done`, and terminates cleanly.

---

## 4. Feature Lock Interaction

When an experiment is active, Flagsmith locks the feature flag to prevent conflicting multivariate changes. The operator coordinates this state between two distinct controllers:

1. **Lock Detection:**
   - The `Experiment` controller sets `Feature.status.lockedByExperiment = true` upon transition to `Running`.
   - The `Feature` controller inspects both `Feature.status.lockedByExperiment` and remote Flagsmith `is_locked` metadata.
2. **Write Protection:**
   - When locked, the `Feature` controller suppresses all multivariate option mutations and allocation updates.
   - If a user modifies `Feature.spec.allocations` while an experiment is active, the controller updates status conditions (`Ready=False`, `Reason=FeatureLockedByExperiment`) and requeues without writing to Flagsmith, preventing 400 Bad Request error storms.
3. **Unlock & Rollout:**
   - When the experiment ends, the `Experiment` controller removes the lock on Flagsmith, clears `lockedByExperiment`, and updates the feature allocations to 100% winner in a single coordinated sequence.

---

## 5. Drift Detection & Reconciliation Policies

The `Feature` controller supports two drift management modes configured via `spec.managementPolicy`:

| Policy | On External Dashboard Drift | Use Case |
|---|---|---|
| **`Enforce`** (Default) | Overwrites Flagsmith state with the declared Kubernetes spec. Emits a `DriftCorrected` event. | Production GitOps environments where Kubernetes is the single source of truth. |
| **`Observe`** | Reports `ConditionDrifted=True` in CR status with a diff summary. Never mutates Flagsmith state. | Shared environments or teams testing feature flags via dashboard without Kubernetes interference. |

---

## 6. Safety Rules & Invariants

The operator enforces the following non-negotiable safety rules:

1. **No Autonomous Rollouts:** The operator never promotes a variation without an explicit human annotation matching the statistical winner.
2. **Sample Ratio Mismatch Protection:** If exposure counts deviate from the expected split ($p < 0.001$), promotion is strictly blocked (`Reason: SampleRatioMismatchDetected`), protecting users against skewed tests.
3. **Orphan Deletion by Default:** Deleting an `Experiment` or `Feature` custom resource leaves the remote Flagsmith resource running by default (`spec.deletionPolicy: Orphan`). Remote resources are only destroyed if explicitly configured with `Delete`.
4. **Secret Isolation:** API tokens are fetched directly from Kubernetes `Secret` objects on each reconcile loop and are never persisted in CR statuses, logs, or metrics.
5. **Deterministic Testing:** All controller logic is validated through three testing tiers:
   - Pure hermetic unit tests with in-memory fake client (`fake.Client`).
   - Envtest integration tests with mock HTTP transport.
   - Real-instance smoke tests verifying actual behavior against live Flagsmith v2.295.2.
