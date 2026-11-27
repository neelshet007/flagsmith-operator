package controller

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
	fsfake "github.com/neelshet/flagsmith-operator/internal/flagsmith/fake"
)

// Rule 1: deletionPolicy defaults to Orphan; deleting a CR never deletes a production flag or experiment.
func TestSafety_DeleteCRNeverDeletesFlag(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")

	feat := newTestFeature("orphan-cr", "default", "test-conn", "prod_flag")
	feat.Spec.DeletionPolicy = flagsmithv1alpha1.DeletionPolicyOrphan
	feat.Status.FlagsmithID = 101
	feat.Finalizers = []string{"flagsmith.operator.dev/finalizer"}
	now := metav1.Now()
	feat.DeletionTimestamp = &now

	fakeFS := fsfake.NewClient()
	fakeFS.Features[101] = &flagsmith.Feature{ID: 101, Name: "prod_flag"}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	rec := &FeatureReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "orphan-cr"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify feature in Flagsmith was NOT deleted
	if _, exists := fakeFS.Features[101]; !exists {
		t.Fatalf("SAFETY VIOLATION: Orphan deletion deleted production flag in Flagsmith!")
	}
}

// Rule 2: Adoption of a pre-existing Flagsmith flag requires the explicit adopt annotation.
func TestSafety_AdoptionRequiresExplicitAnnotation(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")

	feat := newTestFeature("adopt-cr", "default", "test-conn", "pre_existing_flag")

	fakeFS := fsfake.NewClient()
	fakeFS.Features[101] = &flagsmith.Feature{ID: 101, Name: "pre_existing_flag"}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	rec := &FeatureReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "adopt-cr"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updatedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedFeat)

	conflictCond := meta.FindStatusCondition(updatedFeat.Status.Conditions, flagsmithv1alpha1.ConditionConflict)
	if conflictCond == nil || conflictCond.Status != metav1.ConditionTrue {
		t.Fatalf("SAFETY VIOLATION: Expected Conflict=True condition when adopting without annotation")
	}
	if updatedFeat.Status.FlagsmithID != 0 {
		t.Fatalf("SAFETY VIOLATION: FlagsmithID bound without required adopt annotation!")
	}
}

// Rule 3: managementPolicy: Observe never writes to Flagsmith.
func TestSafety_ObserveModeNeverWritesToFlagsmith(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")

	feat := newTestFeature("observe-cr", "default", "test-conn", "observed_flag")
	feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyObserve
	feat.Status.FlagsmithID = 101
	feat.Spec.Value = "desired_val"

	fakeFS := fsfake.NewClient()
	fakeFS.Features[101] = &flagsmith.Feature{ID: 101, Name: "observed_flag"}
	fakeFS.FeatureStates[101] = &flagsmith.FeatureState{
		Feature:           101,
		Enabled:           false, // drifted
		FeatureStateValue: "remote_drifted_val",
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	rec := &FeatureReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "observe-cr"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(fakeFS.WriteCalls) > 0 {
		t.Fatalf("SAFETY VIOLATION: Observe mode made %d write calls: %v", len(fakeFS.WriteCalls), fakeFS.WriteCalls)
	}
}

// Rule 4: Nothing starts unless desiredState: Running is set explicitly.
func TestSafety_NothingStartsWithoutDesiredStateRunning(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("draft-exp", "default", "test-conn", "test-feat")
	exp.Spec.DesiredState = flagsmithv1alpha1.DesiredStateDraft

	fakeFS := fsfake.NewClient()

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "draft-exp"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedExp)

	if updatedExp.Status.Phase == flagsmithv1alpha1.PhaseRunning {
		t.Fatalf("SAFETY VIOLATION: Experiment transitioned to Running when desiredState was Draft!")
	}

	for _, call := range fakeFS.WriteCalls {
		if strings.HasPrefix(call, "StartExperiment") {
			t.Fatalf("SAFETY VIOLATION: StartExperiment called while desiredState was Draft!")
		}
	}
}

// Rule 5: Promotion requires: mode: Promote, an approval annotation naming the exact winning variation, threshold met, minimum exposures met, results fresh, and no SRM.
func TestSafety_PromotionRequiresExactWinnerApproval(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("promo-exp", "default", "test-conn", "test-feat")
	exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModePromote
	exp.Annotations = map[string]string{
		flagsmithv1alpha1.AnnotationApproveRollout: "wrong_variant",
	}

	fakeFS := fsfake.NewClient()
	fakeFS.NextExperimentID = 50
	fakeFS.StartFakeExperiment(101, "promo-exp")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "promo-exp"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedExp)

	promoBlockedCond := meta.FindStatusCondition(updatedExp.Status.Conditions, flagsmithv1alpha1.ConditionPromotionBlocked)
	if promoBlockedCond == nil || promoBlockedCond.Status != metav1.ConditionTrue || promoBlockedCond.Reason != flagsmithv1alpha1.ReasonApprovalMismatch {
		t.Fatalf("SAFETY VIOLATION: Expected PromotionBlocked with ApprovalMismatch, got %+v", promoBlockedCond)
	}
}

// Rule 5 (continued): Promotion is strictly blocked on SRM even with a valid approval annotation.
func TestSafety_PromotionBlockedOnSRM(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("srm-exp", "default", "test-conn", "test-feat")
	exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModePromote
	exp.Annotations = map[string]string{
		flagsmithv1alpha1.AnnotationApproveRollout: "green",
	}

	fakeFS := fsfake.NewClient()
	fakeFS.InjectSRM = true
	fakeFS.NextExperimentID = 50
	fakeFS.StartFakeExperiment(101, "srm-exp")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "srm-exp"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedExp)

	if updatedExp.Status.Phase == flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("SAFETY VIOLATION: Promotion proceeded despite Sample Ratio Mismatch!")
	}

	srmCond := meta.FindStatusCondition(updatedExp.Status.Conditions, flagsmithv1alpha1.ConditionSampleRatioMismatch)
	if srmCond == nil || srmCond.Status != metav1.ConditionTrue {
		t.Fatalf("Expected SampleRatioMismatch=True condition")
	}
}

// Rule 6: The operator never writes multivariate options or allocations while the feature is locked by a running experiment.
func TestSafety_NeverWritesAllocationsWhileLocked(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-secret-key")

	feat := newTestFeature("locked-cr", "default", "test-conn", "locked_flag")
	feat.Status.FlagsmithID = 101
	feat.Spec.Value = "drifted_val" // desired change

	fakeFS := fsfake.NewClient()
	fakeFS.Features[101] = &flagsmith.Feature{ID: 101, Name: "locked_flag"}
	fakeFS.StartFakeExperiment(101, "active-exp")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	rec := &FeatureReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "locked-cr"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, call := range fakeFS.WriteCalls {
		if strings.HasPrefix(call, "UpdateEnvironmentFeatureState") || strings.HasPrefix(call, "UpdateMultivariateOption") {
			t.Fatalf("SAFETY VIOLATION: Feature controller wrote allocations/options while locked: %s", call)
		}
	}
}

// Rule 7: The API key is never logged or copied into status, Events, or ConfigMaps.
func TestSafety_APIKeyNeverAppearsInStatusEventsOrLogs(t *testing.T) {
	scheme := setupTestScheme()
	apiKey := "secret-super-sensitive-api-key-99999"
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", apiKey)
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	recorder := record.NewFakeRecorder(100)
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}, &flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	expRec := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, key string) (flagsmith.Client, error) {
			return fsfake.NewClient(), nil
		},
	}

	_, _ = expRec.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}})

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "test-exp"}, &updatedExp)

	for _, cond := range updatedExp.Status.Conditions {
		if strings.Contains(cond.Message, apiKey) || strings.Contains(cond.Reason, apiKey) {
			t.Fatalf("SAFETY VIOLATION: API key leaked in Experiment condition: %+v", cond)
		}
	}

	close(recorder.Events)
	for event := range recorder.Events {
		if strings.Contains(event, apiKey) {
			t.Fatalf("SAFETY VIOLATION: API key leaked in Kubernetes event: %s", event)
		}
	}
}
