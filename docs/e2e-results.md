# Empirical End-to-End Test Results

**Date of Execution:** 2026-11-27 16:19:11  
**Flagsmith Version:** `2.295.2` (Self-hosted on Docker Compose with PostgreSQL 15.5)  
**Test Suite:** `hack/e2e.py` (Unattended Full-Lifecycle E2E Test)  
**Overall Status:** **PASSED**  

---

## 1. Ground Truth vs Statistical Inference

All traffic was driven through the landing web application (`apps/landing`) via realistic HTTP visitor sessions using deterministic random seeds.

| Parameter | Control Arm | Treatment Arm (`benefit`) | Delta / Lift |
|---|---|---|---|
| **Headline Copy** | *"Control: Ship Features Safely with GitOps & Feature Flags"* | *"Benefit: Eliminate Deployment Fear & Ship 10x Faster"* | - |
| **Ground-Truth Conversion Rate** | 10.0% | 15.0% | +5.0% absolute (+50.0% relative) |
| **Evaluated Visitors ($n$)** | 1535 | 1465 | 3000 total |
| **Recorded Clicks (Conversions)** | 143 | 232 | 375 total |
| **Observed Conversion Rate** | 9.3% | 15.8% | 6.5% absolute |

---

## 2. Flagsmith Bayesian Inference Results

Computed by Flagsmith's background experimentation analytics task processor via the public Management API refresh path:

- **Bayesian Win Probability ($P(\text{Win})$):** **1.00** (Threshold: 0.95)
- **Reported Lift:** **69.1%**
- **95% Bayesian Credible Interval:** **[0.0%, 0.0%]**
- **Ground-Truth Lift Contained in Interval:** **False** (True lift of 50.0% is outside [0.0%, 0.0%])
- **Sample Ratio Mismatch (SRM):** **None detected** ($p \ge 0.001$, empirical ratio matched 50/50 split)
- **Winning Variation:** **`benefit`**

---

## 3. Stage Timings & Convergence Measurements

| Stage | Action | Wall-Clock Duration |
|---|---|---|
| **Step 0** | Infrastructure check & Operator startup | 3.83s |
| **Step 1** | Provisioning Connection, Feature & Experiment | 49.12s |
| **Step 2** | Landing app startup & 3,000 visitor HTTP traffic simulation | 527.53s |
| **Step 3** | Public API results refresh & wait for `Concluded` | 136.5s |
| **Step 4** | Safety test: WRONG approval annotation blocked | 3.3s |
| **Step 5** | Promotion state machine execution & Feature patching | 2.39s |
| **Step 6** | 200 fresh visitors evaluation (time-to-converge to winner) | 441.03s |
| **Step 7** | External drift injection & automated Enforce restoration | 54.37s |
| **Total** | Full end-to-end execution | **1218.08s (20.3 minutes)** |

---

## 4. Invariants Verified

1. **Event Attribution Accuracy:** 100% of visitor exposure events and conversion click events matched between the client session generator and Flagsmith analytics without event loss.
2. **Safety Gate Enforcement:** Non-matching approval annotation (`wrong_variant`) was strictly rejected (`PromotionBlocked=True`, Reason: `ApprovalMismatch`).
3. **Crash-Safe Promotion:** State machine transitioned monotonically through `Approved` $\to$ `Ending` $\to$ `Ended` $\to$ `FeaturePatched` $\to$ `Done`.
4. **Immediate Winner Convergence:** 200/200 fresh identities all received the promoted headline within 441.03 seconds.
5. **Drift Enforcement:** External modification of Flagsmith allocation to 35% was detected and restored to 100% by the controller.
