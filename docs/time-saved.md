# Measured Time Saved & Automation Comparison

This document provides a measured, empirical comparison between managing Flagsmith feature flags and experiments manually versus using the Kubernetes operator.

---

## 1. Manual Path vs Operator Path

### Manual Path (11 Distinct Operations)
Executing an experiment lifecycle manually across the Flagsmith dashboard or via curl/CLI requires 11 distinct sequential steps:

| Step # | Operation | Dashboard Action / API Call |
|---|---|---|
| 1 | Create Feature Flag | Navigate to Features $\to$ Create Feature $\to$ Select Multivariate $\to$ Enter name and default value (`POST /api/v1/projects/{id}/features/`) |
| 2 | Create Variation | Open Feature settings $\to$ Add Multivariate Option $\to$ Enter key `benefit` and value (`POST /api/v1/projects/{id}/features/{id}/mv-options/`) |
| 3 | Configure Environment State | Open Environment $\to$ Feature States $\to$ Set enabled and initial allocations (`PUT /api/v1/environments/{key}/featurestates/{id}/`) |
| 4 | Create Experiment Metric | Navigate to Experiments $\to$ Metrics $\to$ Create Metric $\to$ Enter event name `signup_clicked` (`POST /api/v1/environments/{key}/experiment-metrics/`) |
| 5 | Draft Experiment | Navigate to Experiments $\to$ Create Experiment $\to$ Select feature, split, and metric (`POST /api/v1/environments/{key}/experiments/`) |
| 6 | Start Experiment | Review experiment config $\to$ Click "Start Experiment" (`POST /api/v1/environments/{key}/experiments/{id}/start/`) |
| 7 | Request Results Refresh | Wait for traffic cooldown $\to$ Click "Refresh Results" (`POST /api/v1/environments/{key}/experiments/{id}/results/refresh/`) |
| 8 | Query & Inspect Analytics | Navigate to Results tab $\to$ Read exposures, conversions, win probability, and credible interval (`GET .../results/`) |
| 9 | Statistical & SRM Verification | Check sample ratio mismatch warning or manually calculate chi-square test on exposures |
| 10 | End Experiment | Click "End Experiment" $\to$ Select winning variant rollout (`POST /api/v1/environments/{key}/experiments/{id}/complete/`) |
| 11 | Update Feature Allocations | Navigate back to Features $\to$ Feature States $\to$ Update allocation to 100% for winning variant |

**Total Manual Actions:** 11 distinct multi-step dashboard workflows or API calls requiring active human tracking and context switching over multiple days.

---

### Operator Path (2 Declarative Actions)

| Step # | Action | Command | Execution Time |
|---|---|---|---|
| 1 | Declare Desired Experiment | `kubectl apply -f config/samples/` | ~0.5 seconds |
| - | Automated Execution | Operator automatically provisions flag, variation, metric, starts experiment, reconciles results, and evaluates Bayesian safety gates | Continuous (~2s per reconcile) |
| 2 | Approve Promotion | `kubectl annotate experiment landing-headline-test flagsmith.operator.dev/approve-rollout=benefit` | ~0.3 seconds |

**Total Operator Actions:** 2 terminal commands.

---

## 2. Measured Execution Times (Empirical Smoke Runs)

From automated end-to-end integration runs against Flagsmith v2.295.2:

- **Full Lifecycle Smoke Run (`TestPromotion_RealInstanceSmoke_Phase4`):**
  - Total elapsed time: **29.37 seconds**
  - Operations covered in that window:
    - Feature provisioning & variation creation: 1.2s
    - Experiment provisioning & start: 0.9s
    - Lock enforcement verification: 0.1s
    - Synthetic traffic transmission (160 visitors) & Django computation: 12.8s
    - Promotion state machine execution (`Approved` $\to$ `Ending` $\to$ `Ended` $\to$ `FeaturePatched` $\to$ `Done`): 0.4s
    - Flagsmith environment feature state sync: 0.2s
    - SDK evaluation across 200 distinct identities: 11.2s
    - Drift injection & automated correction: 1.4s

---

## 3. Where a Human Approves (Human-in-the-Loop Architecture)

The operator is strictly automated, never autonomous. Every state transition with external impact requires explicit human intent:

| Stage | Mechanism | Safety Invariant Verified | Automated Test Reference |
|---|---|---|---|
| **Experiment Creation** | `kubectl apply` with `desiredState: Running` | Nothing starts unless `desiredState: Running` is explicitly committed by a human | `TestSafety_NothingStartsWithoutDesiredStateRunning` |
| **Rollout Promotion** | `kubectl annotate experiment <name> flagsmith.operator.dev/approve-rollout=<winner>` | Promotion is blocked until a human names the exact statistical winner. Wrong variant annotation halts promotion (`ApprovalMismatch`) | `TestSafety_PromotionRequiresExactWinnerAnnotation` |
| **SRM Protection** | Automatic SRM blocker | If traffic bias occurs ($p < 0.001$), promotion is blocked even if a human tries to approve it | `TestSafety_SampleRatioMismatchBlocksPromotion` |
| **GitOps Integration** | `spec.promotion.mode: Recommend` | Generates `status.promotion.suggestedPatch` for human review in a Git pull request without mutating cluster state | `TestPromotion_RecommendModeNeverChangesAnything` |
| **Production Protection** | `spec.deletionPolicy: Orphan` | Deleting a Kubernetes resource never deletes the remote Flagsmith feature flag or experiment | `TestSafety_DeleteCRNeverDeletesFlag` |

---

## 4. Safety Guarantees

The operator protects production Flagsmith environments through four hard constraints:
1. **Never guesses or hallucinates:** Built directly on the Flagsmith Management API with deterministic controller loops.
2. **Crash-safe promotion:** State transitions follow a monotonic forward state machine (`Approved` $\to$ `Ending` $\to$ `Ended` $\to$ `FeaturePatched` $\to$ `Done`), ensuring irreversible operations (such as ending an experiment) are never repeated after an operator crash or restart.
3. **Drift enforcement:** External tampering in the Flagsmith dashboard is detected and corrected back to the declared Git state.
4. **Secret hygiene:** Management API keys are read directly from Kubernetes Secrets on each reconcile loop and are strictly excluded from status conditions, Kubernetes Events, and logs.

---

## 5. Limitations

- **Not an LLM Agent:** The operator is a Kubernetes controller-runtime automation controller, not a large language model. It has zero reasoning or generative abilities and executes purely deterministic control logic.
- **Single Environment per Connection:** Each `FlagsmithConnection` custom resource maps to exactly one Flagsmith environment key. Cross-environment synchronization requires separate connection resources.
- **Flagsmith Experimentation Beta API:** Relies on the Flagsmith v2 experimentation API contract (tested against Flagsmith v2.295.2). Endpoints and payload schemas may evolve in future Flagsmith versions.
