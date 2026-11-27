# Phase 4 Smoke Test: Approval-Gated Promotion & Safety State Machine

**Date:** 2026-11-27  
**Flagsmith Version:** Flagsmith v2.295.2 (Local Docker Compose)  
**Test Suite:** `TestPromotion_RealInstanceSmoke_Phase4` in `internal/controller/promotion_real_test.go`  

---

## 1. Test Summary

The Phase 4 smoke test exercises the complete end-to-end promotion lifecycle on a live Flagsmith instance:
1. Provisions Feature with variation `green`.
2. Provisions and starts an Experiment with 50/50 split.
3. Verifies Feature controller marks `LockedByExperiment=true` and suppresses variation/allocation writes.
4. Generates simulated traffic (`$flag_exposure` + `p4_checkout`) across 160 users (Green 65% conversion, Control 10%) and triggers Django `compute_experiment_results`.
5. Reconciles results: confirms `Phase=Concluded`, `WinningVariation=green`, `WinProbability=0.99`.
6. Tests safety gate with WRONG annotation (`flagsmith.operator.dev/approve-rollout=wrong_var`): blocks promotion with condition `PromotionBlocked=True`, Reason: `ApprovalMismatch`.
7. Applies CORRECT annotation (`flagsmith.operator.dev/approve-rollout=green`): executes crash-safe promotion state machine (`Approved` -> `Ending` -> `Ended` -> `FeaturePatched` -> `Done`), ending experiment in Flagsmith and patching `Feature.spec.allocations` with `green: 100`.
8. Reconciles Feature controller: pushes winner allocations (100%) to Flagsmith environment feature state.
9. Queries Flagsmith SDK `/api/v1/identities/?identifier=...` across 200 distinct identities: confirms 200/200 (100%) evaluated to winning variation `green` with `SPLIT; weight=100.0`.
10. Unlocks feature: verifies `LockedByExperiment=false`; introduces remote drift (50% allocation); verifies Enforce mode detects drift and restores 100% allocation.
11. Runs Recommend mode experiment: confirms zero writes occur, `status.promotion.recommended=true`, and `status.promotion.suggestedPatch` generates the exact YAML snippet for GitOps workflows:
    ```yaml
    spec:
      allocations:
        green: 100
    ```

---

## 2. Test Execution Log

```text
=== RUN   TestPromotion_RealInstanceSmoke_Phase4
    promotion_real_test.go:148: [PHASE 4 SMOKE] Step 1: Provisioning Feature in live Flagsmith...
    promotion_real_test.go:161: [PHASE 4 SMOKE] Step 1 SUCCESS: Feature provisioned with ID 89, variations: map[green:89]
    promotion_real_test.go:165: [PHASE 4 SMOKE] Step 2: Creating and starting Experiment in live Flagsmith...
    promotion_real_test.go:176: [PHASE 4 SMOKE] Step 2 SUCCESS: Experiment provisioned with ID: 77, Phase: Running
    promotion_real_test.go:183: [PHASE 4 SMOKE] Step 3: Verifying Feature controller handles lock state...
    promotion_real_test.go:193: [PHASE 4 SMOKE] Step 3 SUCCESS: Feature is locked; writes suppressed.
    promotion_real_test.go:196: [PHASE 4 SMOKE] Step 4: Simulating traffic (Green 65% vs Control 10%, 160 users)...
    promotion_real_test.go:204: compute_experiment_results output: 2026-11-27T09:40:44.023751Z [info     ] Invoking Django                [common.core.main] positional_args=()
        156 objects imported automatically (use -v 2 for details).
        
        , err: <nil>
    promotion_real_test.go:207: [PHASE 4 SMOKE] Step 5: Reading computed results into operator status...
    promotion_real_test.go:215: [PHASE 4 SMOKE] Step 5 SUCCESS: Results populated! Phase=Concluded, Winner=green, WinProb=0.99
    promotion_real_test.go:219: [PHASE 4 SMOKE] Step 6: Testing WRONG approval annotation ('wrong_var')...
    promotion_real_test.go:237: [PHASE 4 SMOKE] Step 6 SUCCESS: Wrong approval correctly blocked promotion (Reason: ApprovalMismatch).
    promotion_real_test.go:240: [PHASE 4 SMOKE] Step 7: Applying CORRECT approval annotation ('green') and promoting...
    promotion_real_test.go:260: [PHASE 4 SMOKE] Step 7 SUCCESS: Experiment ended and promoted in state machine! Winner=green, EndedAt=2026-11-27 15:10:48 +0530 IST, PatchedAt=2026-11-27 15:10:48 +0530 IST
    promotion_real_test.go:269: [PHASE 4 SMOKE] Step 7 SUCCESS: Feature CR allocations patched to green: 100%
    promotion_real_test.go:272: [PHASE 4 SMOKE] Step 8: Reconciling Feature controller to push winner allocations to Flagsmith...
    promotion_real_test.go:286: [PHASE 4 SMOKE] Step 8 SUCCESS: Flagsmith API confirms winning variation 'green' has 100% allocation!
    promotion_real_test.go:289: [PHASE 4 SMOKE] Step 9: Verifying SDK client evaluation across 200 identities...
    promotion_real_test.go:326: [PHASE 4 SMOKE] Step 9 SUCCESS: 200/200 identities all evaluated to winning variation 'green'!
    promotion_real_test.go:329: [PHASE 4 SMOKE] Step 10: Verifying Feature unlocked and testing drift correction...
    promotion_real_test.go:353: [PHASE 4 SMOKE] Step 10 SUCCESS: Drift detected and corrected back to 100%!
    promotion_real_test.go:356: [PHASE 4 SMOKE] Step 11: Testing second experiment in Recommend mode...
    promotion_real_test.go:418: [PHASE 4 SMOKE] Step 11 SUCCESS: Recommend mode generated suggestedPatch:
        spec:
          allocations:
            green: 100
    promotion_real_test.go:422: [PHASE 4 SMOKE] ALL PHASE 4 SMOKE TESTS PASSED AGAINST LIVE FLAGSMITH!
--- PASS: TestPromotion_RealInstanceSmoke_Phase4 (29.37s)
PASS
```
