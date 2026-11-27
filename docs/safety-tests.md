# Safety Rules & Verification Test Matrix

This document maps every hard safety rule from the project specification (`SPEC.md` section 7) to the automated test suite that verifies it.

| # | Safety Rule | Test Name | Source File | Verified Behavior |
|---|---|---|---|---|
| 1 | `deletionPolicy` defaults to **Orphan**; deleting a CR never deletes a production flag or experiment | `TestSafety_DeleteCRNeverDeletesFlag` | `internal/controller/safety_test.go` | Deleting a `Feature` CR removes the Kubernetes finalizer while leaving the remote flag in Flagsmith untouched. |
| 2 | **Adoption** of a pre-existing Flagsmith flag requires explicit annotation | `TestSafety_AdoptionRequiresExplicitAnnotation` | `internal/controller/safety_test.go` | When a flag exists remotely, reconciliation halts with `ConditionConflict=True` (Reason: `AdoptionRefused`) unless `flagsmith.operator.dev/adopt: "true"` is present. |
| 3 | `managementPolicy: Observe` never writes to Flagsmith | `TestSafety_ObserveModeNeverWritesToFlagsmith` | `internal/controller/safety_test.go` | In Observe mode, remote drift is detected and reflected in status conditions with provably zero write calls (`len(fakeFS.WriteCalls) == 0`). |
| 4 | Nothing starts unless `desiredState: Running` is set explicitly | `TestSafety_NothingStartsWithoutDesiredStateRunning` | `internal/controller/safety_test.go` | An experiment remains in `Draft` / `Provisioned` and never calls the Flagsmith start endpoint until `spec.desiredState: Running` is explicitly configured. |
| 5 | Promotion requires: `mode: Promote`, an approval annotation **naming the exact winning variation**, threshold met, minimum exposures met, results fresh, and **no SRM** | `TestSafety_PromotionRequiresExactWinnerApproval`, `TestSafety_PromotionBlockedOnSRM`, `TestPromotion_BlockersIndividual` | `internal/controller/safety_test.go`, `internal/controller/promotion_test.go` | Every blocker individually sets `ConditionPromotionBlocked=True`. A wrong annotation (`ApprovalMismatch`), missing annotation (`NoApproval`), or Sample Ratio Mismatch (`SampleRatioMismatch`) strictly halts promotion even if statistically conclusive. |
| 6 | The operator never writes multivariate options or allocations while the feature is locked by a running experiment | `TestSafety_NeverWritesAllocationsWhileLocked` | `internal/controller/safety_test.go` | Detects running experiments targeting the feature, marks `LockedByExperiment=True`, suppresses drift correction loops, and avoids write conflicts. |
| 7 | The API key is never logged or copied into status, Events, or ConfigMaps | `TestSafety_APIKeyNeverAppearsInStatusEventsOrLogs`, `TestSecretNeverLeakedInErrors` | `internal/controller/safety_test.go`, `internal/flagsmith/error_test.go` | Master API keys and credentials are scrubbed from error strings, conditions, and event payloads across all controllers. |

---

## Promotion State Machine Crash-Resume Verification

| Scenario | Test Name | Source File | Verified Invariant |
|---|---|---|---|
| End-to-End Promotion | `TestPromotion_HappyPathEndToEnd` | `internal/controller/promotion_test.go` | Approved $\to$ Ending $\to$ Ended $\to$ FeaturePatched $\to$ Done. Reconciles end in Flagsmith, patches `Feature.spec.allocations` to 100%, and Feature controller syncs to Flagsmith. |
| Crash After Ending | `TestPromotion_CrashResume` | `internal/controller/promotion_test.go` | If the operator crashes after ending the experiment in Flagsmith, on restart it does not repeat irreversible calls and safely resumes to patch the Feature. |
| Recommend Mode Safety | `TestPromotion_RecommendModeNeverChangesAnything` | `internal/controller/promotion_test.go` | Generates GitOps `suggestedPatch` and records `recommended` winner in status without modifying Flagsmith or Feature CR. |
| Manual Ending & Terminal State | `TestPromotion_ManualEndingAndTerminalCheck` | `internal/controller/promotion_test.go` | Ending is idempotent; restarting an ended experiment is rejected as terminal (`Reason: TerminalEnded`). |
| Dynamic Rollout Updates | `TestPromotion_DynamicRolloutPercentageUpdate` | `internal/controller/promotion_test.go` | Dynamically updates rollout percentage via Flagsmith's rollout endpoint while running. |
