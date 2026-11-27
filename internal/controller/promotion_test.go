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

func TestPromotion_HappyPathEndToEnd(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")

	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	feat.Spec.Variations = []flagsmithv1alpha1.VariationSpec{
		{Key: "green", Value: "green_val"},
	}
	feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyEnforce

	exp := newTestExperiment("promo-exp", "default", "test-conn", "test-feat")
	exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModePromote
	exp.Annotations = map[string]string{
		flagsmithv1alpha1.AnnotationApproveRollout: "green",
	}

	fakeFS := fsfake.NewClient()
	fakeFS.Features[101] = &flagsmith.Feature{
		ID:   101,
		Name: "test-feat",
		MultivariateOptions: []flagsmith.MultivariateOption{
			{ID: 55, Key: "green"},
		},
	}
	fakeFS.FeatureStates[101] = &flagsmith.FeatureState{
		Feature: 101,
		Enabled: true,
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	expRec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}
	featRec := &FeatureReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "promo-exp"}}

	// Reconcile 1: Provisions and starts experiment in Flagsmith
	_, err := expRec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile 1 failed: %v", err)
	}

	// Reconcile 2: Fetches results (fake has green winning with 98% chance and 150 exposures) and executes promotion
	_, err = expRec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile 2 failed: %v", err)
	}

	var promotedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &promotedExp)

	if promotedExp.Status.Phase != flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("expected phase Ended after promotion, got %s", promotedExp.Status.Phase)
	}
	if promotedExp.Status.Promotion.Step != flagsmithv1alpha1.PromotionStepDone {
		t.Fatalf("expected promotion step Done, got %s", promotedExp.Status.Promotion.Step)
	}
	if promotedExp.Status.Promotion.Winner != "green" {
		t.Fatalf("expected winner green, got %s", promotedExp.Status.Promotion.Winner)
	}
	if promotedExp.Status.Promotion.EndedAt == nil || promotedExp.Status.Promotion.PatchedAt == nil || promotedExp.Status.Promotion.At == nil {
		t.Fatalf("expected timestamps for endedAt, patchedAt, and at to be set")
	}

	// Verify Feature CR was patched with 100% allocation to winner
	var patchedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "test-feat"}, &patchedFeat)
	if patchedFeat.Spec.Allocations["green"] != 100 {
		t.Fatalf("expected Feature spec.allocations to have green: 100, got: %+v", patchedFeat.Spec.Allocations)
	}

	// Now reconcile Feature controller: Enforce mode must push the change to Flagsmith!
	featReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("FeatureReconciler failed to apply promoted allocations: %v", err)
	}

	// Verify Flagsmith fake feature state has 100% allocation
	fsState := fakeFS.FeatureStates[101]
	if len(fsState.MultivariateFeatureStateValues) == 0 || fsState.MultivariateFeatureStateValues[0].PercentageAllocation != 100.0 {
		t.Fatalf("expected Flagsmith feature state to have 100%% allocation, got: %+v", fsState)
	}
}

func TestPromotion_BlockersIndividual(t *testing.T) {
	cases := []struct {
		name           string
		modifyExp      func(exp *flagsmithv1alpha1.Experiment)
		modifyFeat     func(feat *flagsmithv1alpha1.Feature)
		modifyFake     func(fakeFS *fsfake.Client)
		expectedReason string
	}{
		{
			name: "NoApproval",
			modifyExp: func(exp *flagsmithv1alpha1.Experiment) {
				delete(exp.Annotations, flagsmithv1alpha1.AnnotationApproveRollout)
			},
			expectedReason: flagsmithv1alpha1.ReasonNoApproval,
		},
		{
			name: "ApprovalMismatch",
			modifyExp: func(exp *flagsmithv1alpha1.Experiment) {
				exp.Annotations[flagsmithv1alpha1.AnnotationApproveRollout] = "purple"
			},
			expectedReason: flagsmithv1alpha1.ReasonApprovalMismatch,
		},
		{
			name: "SampleRatioMismatch",
			modifyExp: func(exp *flagsmithv1alpha1.Experiment) {
				// Has valid approval annotation
				exp.Annotations[flagsmithv1alpha1.AnnotationApproveRollout] = "green"
			},
			modifyFake: func(fakeFS *fsfake.Client) {
				fakeFS.InjectSRM = true
			},
			expectedReason: flagsmithv1alpha1.ReasonSampleRatioMismatch,
		},
		{
			name: "FeatureInObserve",
			modifyExp: func(exp *flagsmithv1alpha1.Experiment) {
				exp.Annotations[flagsmithv1alpha1.AnnotationApproveRollout] = "green"
			},
			modifyFeat: func(feat *flagsmithv1alpha1.Feature) {
				feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyObserve
			},
			expectedReason: flagsmithv1alpha1.ReasonFeatureNotEnforce,
		},
		{
			name: "FeatureVariationMissing",
			modifyExp: func(exp *flagsmithv1alpha1.Experiment) {
				exp.Spec.Split = map[string]int{"other": 50}
				exp.Annotations[flagsmithv1alpha1.AnnotationApproveRollout] = "green"
			},
			modifyFeat: func(feat *flagsmithv1alpha1.Feature) {
				feat.Status.VariationIDs = map[string]int{"other": 99}
			},
			expectedReason: flagsmithv1alpha1.ReasonFeatureVariationMissing,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := setupTestScheme()
			conn := newHealthyConnection("test-conn", "default", "fs-secret")
			secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")

			feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
			feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyEnforce

			exp := newTestExperiment("promo-exp", "default", "test-conn", "test-feat")
			exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModePromote
			exp.Annotations = map[string]string{
				flagsmithv1alpha1.AnnotationApproveRollout: "green",
			}

			fakeFS := fsfake.NewClient()
			fakeFS.Features[101] = &flagsmith.Feature{ID: 101, Name: "test-feat"}

			if tc.modifyExp != nil {
				tc.modifyExp(exp)
			}
			if tc.modifyFeat != nil {
				tc.modifyFeat(feat)
			}
			if tc.modifyFake != nil {
				tc.modifyFake(fakeFS)
			}

			fakeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(conn, secret, feat, exp).
				WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
				Build()

			expRec := &ExperimentReconciler{
				Client:        fakeClient,
				Scheme:        scheme,
				Recorder:      record.NewFakeRecorder(50),
				ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
			}

			req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "promo-exp"}}

			// Reconcile to start and fetch results
			_, _ = expRec.Reconcile(context.Background(), req)
			_, _ = expRec.Reconcile(context.Background(), req)

			var checkedExp flagsmithv1alpha1.Experiment
			_ = fakeClient.Get(context.Background(), req.NamespacedName, &checkedExp)

			if checkedExp.Status.Phase == flagsmithv1alpha1.PhaseEnded {
				t.Fatalf("expected promotion to be blocked, but phase is Ended!")
			}

			blockedCond := meta.FindStatusCondition(checkedExp.Status.Conditions, flagsmithv1alpha1.ConditionPromotionBlocked)
			if blockedCond == nil || blockedCond.Status != metav1.ConditionTrue || blockedCond.Reason != tc.expectedReason {
				t.Fatalf("expected PromotionBlocked condition with reason %q, got: %+v", tc.expectedReason, blockedCond)
			}

			if tc.name == "NoApproval" {
				expectedCmd := "kubectl annotate experiment promo-exp flagsmith.operator.dev/approve-rollout=green"
				if !strings.Contains(blockedCond.Message, expectedCmd) {
					t.Fatalf("expected message to contain command %q, got: %s", expectedCmd, blockedCond.Message)
				}
				if !strings.Contains(blockedCond.Message, "0.98") || !strings.Contains(blockedCond.Message, "0.95") {
					t.Fatalf("expected message to contain win probability and threshold, got: %s", blockedCond.Message)
				}
			}
		})
	}
}

func TestPromotion_RecommendModeNeverChangesAnything(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("rec-exp", "default", "test-conn", "test-feat")
	exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModeRecommend

	fakeFS := fsfake.NewClient()
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "rec-exp"}}
	_, _ = rec.Reconcile(context.Background(), req)
	_, _ = rec.Reconcile(context.Background(), req)

	var checkedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &checkedExp)

	if checkedExp.Status.Phase != flagsmithv1alpha1.PhaseConcluded {
		t.Fatalf("expected phase Concluded, got %s", checkedExp.Status.Phase)
	}
	if checkedExp.Status.Promotion.Recommended != "green" {
		t.Fatalf("expected recommended winner green, got %s", checkedExp.Status.Promotion.Recommended)
	}
	if !strings.Contains(checkedExp.Status.Promotion.SuggestedPatch, "green: 100") {
		t.Fatalf("expected suggestedPatch to contain 'green: 100', got: %s", checkedExp.Status.Promotion.SuggestedPatch)
	}

	// Verify NO changes were made to Feature CR
	var checkedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "test-feat"}, &checkedFeat)
	if checkedFeat.Spec.Allocations["green"] != 0 {
		t.Fatalf("Recommend mode mutated Feature spec.allocations: %+v", checkedFeat.Spec.Allocations)
	}
}

func TestPromotion_CrashResume(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")

	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	feat.Spec.Variations = []flagsmithv1alpha1.VariationSpec{
		{Key: "green", Value: "green_val"},
	}
	feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyEnforce

	exp := newTestExperiment("crash-exp", "default", "test-conn", "test-feat")
	exp.Spec.Promotion.Mode = flagsmithv1alpha1.PromotionModePromote
	exp.Annotations = map[string]string{flagsmithv1alpha1.AnnotationApproveRollout: "green"}
	exp.Status.FlagsmithExperimentID = 50
	exp.Status.Phase = flagsmithv1alpha1.PhaseConcluded
	exp.Status.Results = &flagsmithv1alpha1.ExperimentResultsSummary{
		WinningVariation: "green",
		WinProbability:   0.98,
	}

	// Simulate crash right at Ending step
	exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepEnding
	exp.Status.Promotion.Winner = "green"

	fakeFS := fsfake.NewClient()
	fakeFS.ExperimentsList[50] = &flagsmith.Experiment{ID: 50, Feature: 101, Status: "running"}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "crash-exp"}}

	// Resume after crash: Reconcile should advance from Ending -> Ended -> FeaturePatched -> Done
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile after crash failed: %v", err)
	}

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedExp)

	if updatedExp.Status.Promotion.Step != flagsmithv1alpha1.PromotionStepDone {
		t.Fatalf("expected step Done after crash recovery, got %s", updatedExp.Status.Promotion.Step)
	}
	if updatedExp.Status.Phase != flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("expected phase Ended after crash recovery, got %s", updatedExp.Status.Phase)
	}

	// Verify EndExperiment was called exactly once
	endCallCount := 0
	for _, call := range fakeFS.WriteCalls {
		if strings.HasPrefix(call, "EndExperiment") {
			endCallCount++
		}
	}
	if endCallCount != 1 {
		t.Fatalf("expected EndExperiment to be called exactly once, called %d times: %v", endCallCount, fakeFS.WriteCalls)
	}
}

func TestPromotion_ManualEndingAndTerminalCheck(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("manual-end-exp", "default", "test-conn", "test-feat")
	exp.Spec.DesiredState = flagsmithv1alpha1.DesiredStateEnded
	exp.Status.Phase = flagsmithv1alpha1.PhaseRunning
	exp.Status.FlagsmithExperimentID = 50

	fakeFS := fsfake.NewClient()
	fakeFS.ExperimentsList[50] = &flagsmith.Experiment{ID: 50, Feature: 101, Status: "running"}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "manual-end-exp"}}

	// 1. Manual end while Running
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("manual end reconcile failed: %v", err)
	}

	var updatedExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updatedExp)
	if updatedExp.Status.Phase != flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("expected phase Ended, got %s", updatedExp.Status.Phase)
	}
	if updatedExp.Status.Promotion.EndedAt == nil {
		t.Fatalf("expected endedAt timestamp to be populated on manual end")
	}

	// 2. Terminal check: trying to set DesiredState Running after Ended
	updatedExp.Spec.DesiredState = flagsmithv1alpha1.DesiredStateRunning
	_ = fakeClient.Update(context.Background(), &updatedExp)

	_, err = rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("terminal reconcile failed: %v", err)
	}

	var terminalExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &terminalExp)
	if terminalExp.Status.Phase != flagsmithv1alpha1.PhaseEnded {
		t.Fatalf("expected phase to remain Ended, got %s", terminalExp.Status.Phase)
	}
	cond := meta.FindStatusCondition(terminalExp.Status.Conditions, flagsmithv1alpha1.ConditionProvisioned)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "TerminalEnded" {
		t.Fatalf("expected TerminalEnded condition, got: %+v", cond)
	}
}

func TestPromotion_DynamicRolloutPercentageUpdate(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-api-key")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("rollout-exp", "default", "test-conn", "test-feat")
	exp.Status.FlagsmithExperimentID = 50
	exp.Status.Phase = flagsmithv1alpha1.PhaseRunning
	exp.Spec.RolloutPercentage = 75 // Changed from 100 to 75

	fakeFS := fsfake.NewClient()
	fakeFS.NextExperimentID = 50
	fakeFS.StartFakeExperiment(101, "rollout-exp")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}, &flagsmithv1alpha1.Experiment{}).
		Build()

	rec := &ExperimentReconciler{
		Client:        fakeClient,
		Scheme:        scheme,
		Recorder:      record.NewFakeRecorder(50),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) { return fakeFS, nil },
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "rollout-exp"}}
	_, err := rec.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	updatedCalled := false
	for _, call := range fakeFS.WriteCalls {
		if strings.Contains(call, "UpdateExperimentRollout(50, 75)") {
			updatedCalled = true
			break
		}
	}
	if !updatedCalled {
		t.Fatalf("expected UpdateExperimentRollout(50, 75) to be called, got calls: %v", fakeFS.WriteCalls)
	}
}
