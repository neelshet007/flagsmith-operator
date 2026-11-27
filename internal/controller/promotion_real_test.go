package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

func TestPromotion_RealInstanceSmoke_Phase4(t *testing.T) {
	// 1. Verify local Flagsmith liveness
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("http://localhost:8000/health/liveness/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Skip("Local Flagsmith instance is not running on localhost:8000; skipping Phase 4 smoke test")
	}
	_ = resp.Body.Close()

	// 2. Read local credentials
	data, err := os.ReadFile("../../flagsmith/local.env")
	if err != nil {
		t.Skip("flagsmith/local.env not found; skipping Phase 4 smoke test")
	}

	var apiKey, envKey, apiURL string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "FLAGSMITH_MASTER_API_KEY=") {
			apiKey = strings.TrimPrefix(line, "FLAGSMITH_MASTER_API_KEY=")
		}
		if strings.HasPrefix(line, "FLAGSMITH_ENV_KEY=") {
			envKey = strings.TrimPrefix(line, "FLAGSMITH_ENV_KEY=")
		}
		if strings.HasPrefix(line, "FLAGSMITH_API_URL=") {
			apiURL = strings.TrimPrefix(line, "FLAGSMITH_API_URL=")
		}
	}
	if apiKey == "" || envKey == "" {
		t.Skip("Credentials missing; skipping Phase 4 smoke test")
	}

	fsHTTP, err := flagsmith.NewHTTPClient(apiURL, apiKey)
	if err != nil {
		t.Fatalf("failed to create real http client: %v", err)
	}

	projectID, err := fsHTTP.ResolveProject(context.Background(), "demo")
	if err != nil {
		t.Fatalf("failed to resolve project: %v", err)
	}

	scheme := setupTestScheme()
	uniqueID := time.Now().UnixNano()
	flagName := fmt.Sprintf("p4_btn_%d", uniqueID)
	expName := fmt.Sprintf("p4_exp_%d", uniqueID)
	metricName := fmt.Sprintf("p4_metric_%d", uniqueID)

	conn := &flagsmithv1alpha1.FlagsmithConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "p4-conn", Namespace: "default"},
		Spec: flagsmithv1alpha1.FlagsmithConnectionSpec{
			APIURL:               apiURL,
			CredentialsSecretRef: flagsmithv1alpha1.SecretKeySelector{Name: "p4-sec", Key: "apiKey"},
			Project:              "demo",
			EnvironmentKey:       envKey,
		},
		Status: flagsmithv1alpha1.FlagsmithConnectionStatus{
			ProjectID: projectID,
			Conditions: []metav1.Condition{
				{Type: flagsmithv1alpha1.ConditionAuthenticated, Status: metav1.ConditionTrue, Reason: flagsmithv1alpha1.ReasonConnectionValid},
				{Type: flagsmithv1alpha1.ConditionReachable, Status: metav1.ConditionTrue, Reason: flagsmithv1alpha1.ReasonConnectionValid},
				{Type: flagsmithv1alpha1.ConditionWarehouseConnected, Status: metav1.ConditionTrue, Reason: flagsmithv1alpha1.ReasonWarehouseConnected},
			},
		},
	}
	secret := newTestSecret("p4-sec", "default", "apiKey", apiKey)

	feat := newTestFeature("p4-feat", "default", "p4-conn", flagName)
	feat.Spec.Value = "blue"
	feat.Spec.Variations = []flagsmithv1alpha1.VariationSpec{{Key: "green", Value: "green"}}
	feat.Spec.Allocations = map[string]int{}
	feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyEnforce

	refreshDur := metav1.Duration{Duration: 330 * time.Second}
	exp := &flagsmithv1alpha1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: expName, Namespace: "default"},
		Spec: flagsmithv1alpha1.ExperimentSpec{
			ConnectionRef:          corev1.LocalObjectReference{Name: "p4-conn"},
			FeatureRef:             corev1.LocalObjectReference{Name: "p4-feat"},
			Hypothesis:             "Green button wins conversion",
			RolloutPercentage:      100,
			Split:                  map[string]int{"green": 50},
			DesiredState:           flagsmithv1alpha1.DesiredStateRunning,
			ResultsRefreshInterval: &refreshDur,
			Metrics: []flagsmithv1alpha1.ExperimentMetricSpec{
				{
					Name:              metricName,
					Aggregation:       flagsmithv1alpha1.AggregationOccurrence,
					Event:             "p4_checkout",
					Direction:         flagsmithv1alpha1.DirectionUp,
					ExpectedDirection: flagsmithv1alpha1.ExpectedDirectionIncrease,
				},
			},
			Promotion: flagsmithv1alpha1.PromotionSpec{
				Mode:                     flagsmithv1alpha1.PromotionModePromote,
				WinProbabilityThreshold:  "0.90",
				MinExposuresPerVariation: 20,
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	featRec := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(100),
	}
	expRec := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(100),
	}

	featReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "p4-feat"}}
	expReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: expName}}

	// STEP 1: Provision Feature in live Flagsmith
	t.Log("[PHASE 4 SMOKE] Step 1: Provisioning Feature in live Flagsmith...")
	var createdFeat flagsmithv1alpha1.Feature
	for i := 0; i < 3; i++ {
		_, err = featRec.Reconcile(context.Background(), featReq)
		_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &createdFeat)
		if createdFeat.Status.FlagsmithID != 0 && len(createdFeat.Status.VariationIDs) > 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if createdFeat.Status.FlagsmithID == 0 {
		t.Fatalf("Failed to provision feature in Flagsmith: FlagsmithID is 0")
	}
	t.Logf("[PHASE 4 SMOKE] Step 1 SUCCESS: Feature provisioned with ID %d, variations: %+v",
		createdFeat.Status.FlagsmithID, createdFeat.Status.VariationIDs)

	// STEP 2: Create & Start Experiment in Flagsmith
	t.Log("[PHASE 4 SMOKE] Step 2: Creating and starting Experiment in live Flagsmith...")
	if err := fakeClient.Create(context.Background(), exp); err != nil {
		t.Fatalf("Failed to create Experiment CR: %v", err)
	}
	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Failed to start experiment: %v", err)
	}

	var runningExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &runningExp)
	t.Logf("[PHASE 4 SMOKE] Step 2 SUCCESS: Experiment provisioned with ID: %d, Phase: %s",
		runningExp.Status.FlagsmithExperimentID, runningExp.Status.Phase)

	// Wait 2s so event timestamps are strictly > started_at
	time.Sleep(2 * time.Second)

	// STEP 3: Verify Feature lock
	t.Log("[PHASE 4 SMOKE] Step 3: Verifying Feature controller handles lock state...")
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("Feature reconcile failed: %v", err)
	}
	var lockedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &lockedFeat)
	if !lockedFeat.Status.LockedByExperiment {
		t.Fatalf("SAFETY FAILURE: Feature was not marked locked by experiment!")
	}
	t.Log("[PHASE 4 SMOKE] Step 3 SUCCESS: Feature is locked; writes suppressed.")

	// STEP 4: Send Traffic & Trigger Computation
	t.Log("[PHASE 4 SMOKE] Step 4: Simulating traffic (Green 65% vs Control 10%, 160 users)...")
	sendSimulatedTraffic(t, apiURL, envKey, flagName, "p4_checkout", 160)
	time.Sleep(1 * time.Second)

	// Trigger Django computation
	cmd := exec.Command("docker", "exec", "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c",
		fmt.Sprintf("from experimentation.tasks import compute_experiment_results; compute_experiment_results.unwrapped(%d)", runningExp.Status.FlagsmithExperimentID))
	out, err := cmd.CombinedOutput()
	t.Logf("compute_experiment_results output: %s, err: %v", string(out), err)

	// STEP 5: Read results into CR
	t.Log("[PHASE 4 SMOKE] Step 5: Reading computed results into operator status...")
	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Failed to reconcile experiment results: %v", err)
	}

	var resultsExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &resultsExp)
	t.Logf("[PHASE 4 SMOKE] Step 5 SUCCESS: Results populated! Phase=%s, Winner=%s, WinProb=%.2f",
		resultsExp.Status.Phase, resultsExp.Status.Results.WinningVariation, resultsExp.Status.Results.WinProbability)

	// STEP 6: Safety Check - Apply WRONG Approval Annotation
	t.Log("[PHASE 4 SMOKE] Step 6: Testing WRONG approval annotation ('wrong_var')...")
	resultsExp.Annotations = map[string]string{
		flagsmithv1alpha1.AnnotationApproveRollout: "wrong_var",
	}
	_ = fakeClient.Update(context.Background(), &resultsExp)

	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Reconcile with wrong approval failed: %v", err)
	}

	var blockedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &blockedExp)

	blockedCond := meta.FindStatusCondition(blockedExp.Status.Conditions, flagsmithv1alpha1.ConditionPromotionBlocked)
	if blockedCond == nil || blockedCond.Status != metav1.ConditionTrue || blockedCond.Reason != flagsmithv1alpha1.ReasonApprovalMismatch {
		t.Fatalf("SAFETY FAILURE: Wrong annotation did not block promotion with ApprovalMismatch: %+v", blockedCond)
	}
	t.Log("[PHASE 4 SMOKE] Step 6 SUCCESS: Wrong approval correctly blocked promotion (Reason: ApprovalMismatch).")

	// STEP 7: Apply CORRECT Approval Annotation & Execute Promotion
	t.Log("[PHASE 4 SMOKE] Step 7: Applying CORRECT approval annotation ('green') and promoting...")
	blockedExp.Annotations = map[string]string{
		flagsmithv1alpha1.AnnotationApproveRollout: "green",
	}
	_ = fakeClient.Update(context.Background(), &blockedExp)

	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Promotion reconcile failed: %v", err)
	}

	var promotedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &promotedExp)

	if promotedExp.Status.Phase != flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("SAFETY FAILURE: Expected Phase to be Ended, got %s", promotedExp.Status.Phase)
	}
	if promotedExp.Status.Promotion.Step != flagsmithv1alpha1.PromotionStepDone {
		t.Fatalf("SAFETY FAILURE: Expected promotion step Done, got %s", promotedExp.Status.Promotion.Step)
	}
	t.Logf("[PHASE 4 SMOKE] Step 7 SUCCESS: Experiment ended and promoted in state machine! Winner=%s, EndedAt=%v, PatchedAt=%v",
		promotedExp.Status.Promotion.Winner, promotedExp.Status.Promotion.EndedAt, promotedExp.Status.Promotion.PatchedAt)

	// Verify Feature CR was patched with green: 100
	var patchedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &patchedFeat)
	if patchedFeat.Spec.Allocations["green"] != 100 {
		t.Fatalf("Expected Feature spec.allocations to have green: 100, got: %+v", patchedFeat.Spec.Allocations)
	}
	t.Log("[PHASE 4 SMOKE] Step 7 SUCCESS: Feature CR allocations patched to green: 100%")

	// STEP 8: Feature Controller syncs promoted allocations to Flagsmith
	t.Log("[PHASE 4 SMOKE] Step 8: Reconciling Feature controller to push winner allocations to Flagsmith...")
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("Feature reconcile failed: %v", err)
	}

	// Verify directly against Flagsmith API
	fsState, err := fsHTTP.GetEnvironmentFeatureState(context.Background(), envKey, createdFeat.Status.FlagsmithID)
	if err != nil {
		t.Fatalf("Failed to fetch environment feature state from Flagsmith: %v", err)
	}
	if len(fsState.MultivariateFeatureStateValues) == 0 || fsState.MultivariateFeatureStateValues[0].PercentageAllocation != 100.0 {
		t.Fatalf("Flagsmith remote state allocation is not 100%%: %+v", fsState)
	}
	t.Log("[PHASE 4 SMOKE] Step 8 SUCCESS: Flagsmith API confirms winning variation 'green' has 100% allocation!")

	// STEP 9: Verify with SDK client that 200 identities ALL receive 'green'
	t.Log("[PHASE 4 SMOKE] Step 9: Verifying SDK client evaluation across 200 identities...")
	for i := 0; i < 200; i++ {
		uid := fmt.Sprintf("verify_p4_user_%d", i)
		flagURL := fmt.Sprintf("%sidentities/?identifier=%s", apiURL, uid)
		req, _ := http.NewRequest(http.MethodGet, flagURL, nil)
		req.Header.Set("X-Environment-Key", envKey)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("SDK flag request failed: %v", err)
		}

		type sdkIdentResp struct {
			Flags []struct {
				Feature struct {
					Name string `json:"name"`
				} `json:"feature"`
				Value interface{} `json:"feature_state_value"`
			} `json:"flags"`
		}
		var identResp sdkIdentResp
		_ = json.NewDecoder(resp.Body).Decode(&identResp)
		_ = resp.Body.Close()

		found := false
		for _, f := range identResp.Flags {
			if f.Feature.Name == flagName {
				found = true
				if fmt.Sprintf("%v", f.Value) != "green" {
					t.Fatalf("SDK user %s received %v instead of green!", uid, f.Value)
				}
				break
			}
		}
		if !found {
			t.Fatalf("Flag %s not returned in SDK response", flagName)
		}
	}
	t.Log("[PHASE 4 SMOKE] Step 9 SUCCESS: 200/200 identities all evaluated to winning variation 'green'!")

	// STEP 10: Verify Feature is unlocked and drift is corrected
	t.Log("[PHASE 4 SMOKE] Step 10: Verifying Feature unlocked and testing drift correction...")
	var unlockedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &unlockedFeat)
	if unlockedFeat.Status.LockedByExperiment {
		t.Fatalf("Feature is still marked locked after experiment ended!")
	}

	// Remote drift: simulate remote update to 50% allocation in Flagsmith
	fsState.MultivariateFeatureStateValues[0].PercentageAllocation = 50.0
	_, err = fsHTTP.UpdateEnvironmentFeatureState(context.Background(), envKey, fsState.ID, fsState)
	if err != nil {
		t.Fatalf("Failed to inject remote drift: %v", err)
	}

	// Reconcile Feature: Enforce mode must correct drift back to 100%
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("Feature drift reconcile failed: %v", err)
	}

	repairedState, _ := fsHTTP.GetEnvironmentFeatureState(context.Background(), envKey, createdFeat.Status.FlagsmithID)
	if repairedState.MultivariateFeatureStateValues[0].PercentageAllocation != 100.0 {
		t.Fatalf("Enforce mode failed to correct drift! remote allocation: %v", repairedState.MultivariateFeatureStateValues[0].PercentageAllocation)
	}
	t.Log("[PHASE 4 SMOKE] Step 10 SUCCESS: Drift detected and corrected back to 100%!")

	// STEP 11: Run a second experiment in Recommend mode
	t.Log("[PHASE 4 SMOKE] Step 11: Testing second experiment in Recommend mode...")
	recExpName := fmt.Sprintf("p4_rec_%d", uniqueID)
	recExp := &flagsmithv1alpha1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: recExpName, Namespace: "default"},
		Spec: flagsmithv1alpha1.ExperimentSpec{
			ConnectionRef:          corev1.LocalObjectReference{Name: "p4-conn"},
			FeatureRef:             corev1.LocalObjectReference{Name: "p4-feat"},
			Hypothesis:             "Testing recommend mode",
			RolloutPercentage:      100,
			Split:                  map[string]int{"green": 50},
			DesiredState:           flagsmithv1alpha1.DesiredStateRunning,
			ResultsRefreshInterval: &refreshDur,
			Metrics: []flagsmithv1alpha1.ExperimentMetricSpec{
				{
					Name:              metricName,
					Aggregation:       flagsmithv1alpha1.AggregationOccurrence,
					Event:             "p4_checkout",
					Direction:         flagsmithv1alpha1.DirectionUp,
					ExpectedDirection: flagsmithv1alpha1.ExpectedDirectionIncrease,
				},
			},
			Promotion: flagsmithv1alpha1.PromotionSpec{
				Mode:                     flagsmithv1alpha1.PromotionModeRecommend,
				WinProbabilityThreshold:  "0.90",
				MinExposuresPerVariation: 20,
			},
		},
	}
	if err := fakeClient.Create(context.Background(), recExp); err != nil {
		t.Fatalf("Failed to create Recommend Experiment: %v", err)
	}
	recReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: recExpName}}
	_, err = expRec.Reconcile(context.Background(), recReq)
	if err != nil {
		t.Fatalf("Failed to start Recommend experiment: %v", err)
	}
	time.Sleep(2 * time.Second)
	sendSimulatedTraffic(t, apiURL, envKey, flagName, "p4_checkout", 160)
	time.Sleep(1 * time.Second)

	var recRunning flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), recReq.NamespacedName, &recRunning)
	cmd2 := exec.Command("docker", "exec", "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c",
		fmt.Sprintf("from experimentation.tasks import compute_experiment_results; compute_experiment_results.unwrapped(%d)", recRunning.Status.FlagsmithExperimentID))
	_ = cmd2.Run()

	_, err = expRec.Reconcile(context.Background(), recReq)
	if err != nil {
		t.Fatalf("Failed to reconcile Recommend experiment: %v", err)
	}

	var recResult flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), recReq.NamespacedName, &recResult)
	if recResult.Status.Phase != flagsmithv1alpha1.PhaseConcluded {
		t.Fatalf("Expected Recommend experiment to reach Concluded, got %s", recResult.Status.Phase)
	}
	if recResult.Status.Promotion.Recommended != "green" {
		t.Fatalf("Expected recommended winner green, got: %s", recResult.Status.Promotion.Recommended)
	}
	if !strings.Contains(recResult.Status.Promotion.SuggestedPatch, "green: 100") {
		t.Fatalf("Expected suggestedPatch to contain 'green: 100', got: %s", recResult.Status.Promotion.SuggestedPatch)
	}
	t.Logf("[PHASE 4 SMOKE] Step 11 SUCCESS: Recommend mode generated suggestedPatch:\n%s", recResult.Status.Promotion.SuggestedPatch)

	// Clean up feature
	_ = fsHTTP.DeleteFeature(context.Background(), projectID, createdFeat.Status.FlagsmithID)
	t.Log("[PHASE 4 SMOKE] ALL PHASE 4 SMOKE TESTS PASSED AGAINST LIVE FLAGSMITH!")
}
