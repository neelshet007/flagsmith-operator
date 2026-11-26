# Phase 2 Smoke Test & Live Verification

## Overview
This document records empirical verification of the `Feature` controller against the live local Flagsmith v2.295.2 instance and the controller-runtime fake test suite.

## Test Environment
- **Flagsmith Version**: v2.295.2 (`docker.flagsmith.com/flagsmith/flagsmith:latest`)
- **API URL**: `http://localhost:8000/api/v1/`
- **Project**: `demo` (ID: 1)
- **Environment Key**: `dnPi5EmDp7puTkgJCBQqhd`
- **Go Version**: go1.23.6 windows/amd64

---

## Real-Instance Execution Logs
Source: `TestFeature_RealInstanceSmoke` in `internal/controller/feature_real_test.go`.

```
=== RUN   TestFeature_RealInstanceSmoke
    feature_real_test.go:110: [SMOKE] Step A: Creating feature and variations against real Flagsmith...
    feature_real_test.go:121: [SMOKE] Step A SUCCESS: Feature created in Flagsmith with ID: 5, variationIDs: map[green:5]
    feature_real_test.go:129: [SMOKE] Step A: Flagsmith API verified feature name: smoke_btn_1795702025, mv-options: 1
    feature_real_test.go:132: [SMOKE] Step B: Simulating drift in Flagsmith (remote update to disabled)...
    feature_real_test.go:150: [SMOKE] Step B SUCCESS: Drift was detected and corrected back to enabled=true in Flagsmith!
    feature_real_test.go:153: [SMOKE] Step C: Testing Observe Mode...
    feature_real_test.go:179: [SMOKE] Step C SUCCESS: Observe mode reported Drifted=True and made zero writes to Flagsmith!
    feature_real_test.go:187: [SMOKE] Step D: Testing adoption against pre-existing flag...
    feature_real_test.go:208: [SMOKE] Step D: Adoption refused as expected when annotation is missing.
    feature_real_test.go:218: [SMOKE] Step D SUCCESS: Adopted pre-existing flag ID: 6 successfully!
    feature_real_test.go:221: [SMOKE] Step E: Testing Orphan Deletion...
    feature_real_test.go:233: [SMOKE] Step E SUCCESS: Orphan deletion preserved flag in Flagsmith.
    feature_real_test.go:238: [SMOKE] All Phase 2 real smoke tests PASSED successfully!
--- PASS: TestFeature_RealInstanceSmoke (7.18s)
PASS
ok  	github.com/neelshet/flagsmith-operator/internal/controller	8.414s
```

---

## Verified Capabilities & Safety Rules

1. **Feature & Keyed Variation Creation**:
   - Reconciler creates multivariate features via `POST /api/v1/projects/{project_id}/features/`.
   - Creates keyed variations via `POST /api/v1/projects/{project_id}/features/{feature_id}/mv-options/`.
   - Stores numeric IDs in `status.flagsmithID` and `status.variationIDs`.

2. **In-Place Variation Updates**:
   - Updates existing variations in place by key via `PUT .../mv-options/{id}/`, preserving multivariate option IDs across reconcile cycles.
   - Verified by `TestFeatureReconciler_InPlaceVariationUpdate`.

3. **Drift Detection & Reconciliation**:
   - **Enforce Mode**: Detects remote drift (enabled, control value, variations, allocations) and corrects remote state to match desired spec. Emits `DriftCorrected` event.
   - **Observe Mode**: Detects remote drift, sets `Drifted=True`, `Synced=False`, emits `DriftDetected` warning event, and **makes zero writes to Flagsmith**.

4. **Adoption Refusal & Approval**:
   - Encountering a pre-existing flag in Flagsmith without `flagsmith.operator.dev/adopt: "true"` sets `Conflict=True` and halts reconciliation.
   - Adding annotation allows adoption and binds the existing flag ID into status.

5. **Lock Handling (Active Experiments)**:
   - When an active experiment is running on a feature, `LockChecker` detects it via `GET /api/v1/environments/{key}/experiments/`.
   - The operator sets `LockedByExperiment=True`, `Ready=False` (Reason: `LockedByExperiment`), and requeues after 60s without error backoff or log spam.
   - Verified by `TestFeatureReconciler_LockHandlingNoRetryStorm`.

6. **Deletion Policies**:
   - `Orphan` (default): Deletes the Kubernetes CR and leaves the feature and variations intact in Flagsmith.
   - `Delete`: Deletes the feature in Flagsmith when unlocked; **refuses deletion** while locked by a running experiment.
