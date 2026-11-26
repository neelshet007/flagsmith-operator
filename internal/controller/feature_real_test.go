package controller

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

func TestFeature_RealInstanceSmoke(t *testing.T) {
	// 1. Check if local Flagsmith is running
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://localhost:8000/health/liveness/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Skip("Local Flagsmith instance is not running on localhost:8000; skipping real smoke test")
	}
	_ = resp.Body.Close()

	// 2. Read local credentials
	data, err := os.ReadFile("../../flagsmith/local.env")
	if err != nil {
		t.Skip("flagsmith/local.env not found; skipping real smoke test")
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
		t.Skip("Credentials missing; skipping")
	}

	fsHTTP, err := flagsmith.NewHTTPClient(apiURL, apiKey)
	if err != nil {
		t.Fatalf("failed to create real http client: %v", err)
	}

	projectID, err := fsHTTP.ResolveProject(context.Background(), "demo")
	if err != nil {
		t.Fatalf("failed to resolve project demo: %v", err)
	}

	scheme := setupTestScheme()
	uniqueID := time.Now().Unix()
	flagName := fmt.Sprintf("smoke_btn_%d", uniqueID)

	conn := &flagsmithv1alpha1.FlagsmithConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "real-conn", Namespace: "default"},
		Spec: flagsmithv1alpha1.FlagsmithConnectionSpec{
			APIURL:               apiURL,
			CredentialsSecretRef: flagsmithv1alpha1.SecretKeySelector{Name: "real-sec", Key: "apiKey"},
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
	secret := newTestSecret("real-sec", "default", "apiKey", apiKey)

	feat := newTestFeature("real-feat", "default", "real-conn", flagName)
	feat.Spec.Value = "blue"
	feat.Spec.Variations = []flagsmithv1alpha1.VariationSpec{{Key: "green", Value: "green"}}
	feat.Spec.Allocations = map[string]int{"green": 20}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	recorder := record.NewFakeRecorder(100)
	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		// uses real HTTP client by default
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "real-feat"}}

	// STEP A: Create & Sync against real Flagsmith
	t.Log("[SMOKE] Step A: Creating feature and variations against real Flagsmith...")
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Step A reconcile failed: %v", err)
	}

	var syncedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &syncedFeat)
	if syncedFeat.Status.FlagsmithID == 0 {
		t.Fatalf("Step A: FlagsmithID is 0!")
	}
	t.Logf("[SMOKE] Step A SUCCESS: Feature created in Flagsmith with ID: %d, variationIDs: %+v",
		syncedFeat.Status.FlagsmithID, syncedFeat.Status.VariationIDs)

	// Verify directly via Flagsmith API
	fsFeat, err := fsHTTP.GetFeature(context.Background(), projectID, syncedFeat.Status.FlagsmithID)
	if err != nil {
		t.Fatalf("Step A: Failed to fetch feature from Flagsmith API: %v", err)
	}
	t.Logf("[SMOKE] Step A: Flagsmith API verified feature name: %s, mv-options: %d", fsFeat.Name, len(fsFeat.MultivariateOptions))

	// STEP B: Drift Detection & Correction in Enforce Mode
	t.Log("[SMOKE] Step B: Simulating drift in Flagsmith (remote update to disabled)...")
	fsState, _ := fsHTTP.GetEnvironmentFeatureState(context.Background(), envKey, syncedFeat.Status.FlagsmithID)
	if fsState != nil {
		fsState.Enabled = false
		_, _ = fsHTTP.UpdateEnvironmentFeatureState(context.Background(), envKey, fsState.ID, fsState)
	}

	// Reconcile: Enforce mode must correct drift
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Step B reconcile failed: %v", err)
	}

	// Verify corrected in Flagsmith API
	fsStateAfter, _ := fsHTTP.GetEnvironmentFeatureState(context.Background(), envKey, syncedFeat.Status.FlagsmithID)
	if fsStateAfter == nil || !fsStateAfter.Enabled {
		t.Fatalf("Step B: Enforce mode failed to correct drift (feature should be enabled)")
	}
	t.Log("[SMOKE] Step B SUCCESS: Drift was detected and corrected back to enabled=true in Flagsmith!")

	// STEP C: Observe Mode (Never Writes)
	t.Log("[SMOKE] Step C: Testing Observe Mode...")
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &syncedFeat)
	syncedFeat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyObserve
	_ = fakeClient.Update(context.Background(), &syncedFeat)

	// Cause drift remotely
	fsStateAfter.Enabled = false
	_, _ = fsHTTP.UpdateEnvironmentFeatureState(context.Background(), envKey, fsStateAfter.ID, fsStateAfter)

	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Step C reconcile failed: %v", err)
	}

	var observeFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &observeFeat)
	driftCond := meta.FindStatusCondition(observeFeat.Status.Conditions, flagsmithv1alpha1.ConditionDrifted)
	if driftCond == nil || driftCond.Status != metav1.ConditionTrue {
		t.Fatalf("Step C: Expected Drifted=True in Observe mode, got %+v", driftCond)
	}

	// Verify Flagsmith was NOT modified (remains disabled)
	fsStateObserved, _ := fsHTTP.GetEnvironmentFeatureState(context.Background(), envKey, syncedFeat.Status.FlagsmithID)
	if fsStateObserved == nil || fsStateObserved.Enabled {
		t.Fatalf("Step C SAFETY VIOLATION: Observe mode modified Flagsmith state!")
	}
	t.Log("[SMOKE] Step C SUCCESS: Observe mode reported Drifted=True and made zero writes to Flagsmith!")

	// Switch back to Enforce for cleanup
	syncedFeat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyEnforce
	_ = fakeClient.Update(context.Background(), &syncedFeat)
	_, _ = reconciler.Reconcile(context.Background(), req)

	// STEP D: Adoption Refusal & Approval
	t.Log("[SMOKE] Step D: Testing adoption against pre-existing flag...")
	adoptFlagName := fmt.Sprintf("preexist_%d", uniqueID)
	preFeat, err := fsHTTP.CreateFeature(context.Background(), projectID, &flagsmith.Feature{
		Name: adoptFlagName, Type: "MULTIVARIATE", InitialValue: "base",
	})
	if err != nil {
		t.Fatalf("Step D: Failed to create pre-existing flag: %v", err)
	}

	adoptFeat := newTestFeature("adopt-cr", "default", "real-conn", adoptFlagName)
	_ = fakeClient.Create(context.Background(), adoptFeat)
	adoptReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "adopt-cr"}}

	// Reconcile without annotation -> Must Refuse
	_, _ = reconciler.Reconcile(context.Background(), adoptReq)
	var adoptCR flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), adoptReq.NamespacedName, &adoptCR)
	conflictCond := meta.FindStatusCondition(adoptCR.Status.Conditions, flagsmithv1alpha1.ConditionConflict)
	if conflictCond == nil || conflictCond.Status != metav1.ConditionTrue {
		t.Fatalf("Step D: Expected Conflict=True when adopting without annotation, got %+v", conflictCond)
	}
	t.Log("[SMOKE] Step D: Adoption refused as expected when annotation is missing.")

	// Add annotation -> Must Adopt
	adoptCR.Annotations = map[string]string{adoptAnnotation: "true"}
	_ = fakeClient.Update(context.Background(), &adoptCR)
	_, _ = reconciler.Reconcile(context.Background(), adoptReq)
	_ = fakeClient.Get(context.Background(), adoptReq.NamespacedName, &adoptCR)
	if adoptCR.Status.FlagsmithID != preFeat.ID {
		t.Fatalf("Step D: Expected adoption to set FlagsmithID %d, got %d", preFeat.ID, adoptCR.Status.FlagsmithID)
	}
	t.Logf("[SMOKE] Step D SUCCESS: Adopted pre-existing flag ID: %d successfully!", adoptCR.Status.FlagsmithID)

	// STEP E: Orphan Deletion
	t.Log("[SMOKE] Step E: Testing Orphan Deletion...")
	now := metav1.Now()
	adoptCR.DeletionTimestamp = &now
	adoptCR.Spec.DeletionPolicy = flagsmithv1alpha1.DeletionPolicyOrphan
	_ = fakeClient.Update(context.Background(), &adoptCR)
	_, _ = reconciler.Reconcile(context.Background(), adoptReq)

	// Verify flag STILL exists in Flagsmith
	stillThere, _ := fsHTTP.GetFeature(context.Background(), projectID, preFeat.ID)
	if stillThere == nil {
		t.Fatalf("Step E: Orphan deletion destroyed the flag in Flagsmith!")
	}
	t.Log("[SMOKE] Step E SUCCESS: Orphan deletion preserved flag in Flagsmith.")

	// Clean up test flags in Flagsmith
	_ = fsHTTP.DeleteFeature(context.Background(), projectID, preFeat.ID)
	_ = fsHTTP.DeleteFeature(context.Background(), projectID, syncedFeat.Status.FlagsmithID)
	t.Log("[SMOKE] All Phase 2 real smoke tests PASSED successfully!")
}
