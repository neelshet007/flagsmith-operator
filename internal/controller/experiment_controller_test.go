package controller

import (
	"context"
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
	fsfake "github.com/neelshet/flagsmith-operator/internal/flagsmith/fake"
)

func newTestExperiment(name, ns, connName, featName string) *flagsmithv1alpha1.Experiment {
	refreshDur := metav1.Duration{Duration: 330 * time.Second}
	return &flagsmithv1alpha1.Experiment{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  ns,
			Generation: 1,
		},
		Spec: flagsmithv1alpha1.ExperimentSpec{
			ConnectionRef:     corev1.LocalObjectReference{Name: connName},
			FeatureRef:        corev1.LocalObjectReference{Name: featName},
			Hypothesis:        "Testing hypothesis",
			RolloutPercentage: 100,
			Split: map[string]int{
				"green": 50,
			},
			Metrics: []flagsmithv1alpha1.ExperimentMetricSpec{
				{
					Name:              "conversion_metric",
					Aggregation:       flagsmithv1alpha1.AggregationOccurrence,
					Event:             "checkout_completed",
					Direction:         flagsmithv1alpha1.DirectionUp,
					ExpectedDirection: flagsmithv1alpha1.ExpectedDirectionIncrease,
				},
			},
			DesiredState:           flagsmithv1alpha1.DesiredStateRunning,
			ResultsRefreshInterval: &refreshDur,
			Promotion: flagsmithv1alpha1.PromotionSpec{
				Mode:                     flagsmithv1alpha1.PromotionModeRecommend,
				WinProbabilityThreshold:  "0.95",
				MinExposuresPerVariation: 100,
			},
		},
	}
}

func newReadyFeature(name, ns, connName string, fsID int, varKey string, varID int) *flagsmithv1alpha1.Feature {
	f := newTestFeature(name, ns, connName, "flag_btn")
	f.Status.FlagsmithID = fsID
	f.Status.VariationIDs = map[string]int{varKey: varID}
	f.Status.Conditions = []metav1.Condition{
		{
			Type:   flagsmithv1alpha1.ConditionReady,
			Status: metav1.ConditionTrue,
			Reason: flagsmithv1alpha1.ReasonInSync,
		},
	}
	return f
}

func TestExperimentReconciler_WaitsForWarehouseAndFeature(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	// Unconnected warehouse
	conn.Status.Conditions[2].Status = metav1.ConditionFalse

	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RequeueAfter != 15*time.Second {
		t.Errorf("expected 15s requeue when warehouse unconnected, got %v", res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)
	if updated.Status.Phase != flagsmithv1alpha1.PhasePending {
		t.Errorf("expected phase Pending, got %s", updated.Status.Phase)
	}
}

func TestExperimentReconciler_InvalidSplitFails(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	// Split key "non_existent_key" is not in Feature variations
	exp.Spec.Split = map[string]int{"non_existent_key": 50}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updated flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)
	if updated.Status.Phase != flagsmithv1alpha1.PhaseFailed {
		t.Errorf("expected phase Failed on invalid split key, got %s", updated.Status.Phase)
	}
}

func TestExperimentReconciler_FullProvisionAndLifecycle(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}, &flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	recorder := record.NewFakeRecorder(50)

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}

	// 1. First Reconcile: creates Metric, provisions Experiment in Draft, stores ID
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 1 failed: %v", err)
	}

	var updated1 flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated1)
	if updated1.Status.FlagsmithExperimentID == 0 {
		t.Fatalf("expected FlagsmithExperimentID to be set, got 0")
	}
	expID := updated1.Status.FlagsmithExperimentID
	if updated1.Status.MetricIDs["conversion_metric"] == 0 {
		t.Fatalf("expected MetricID for conversion_metric to be set")
	}

	// Retry check: subsequent reconcile must NOT duplicate the experiment or metric
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 2 failed: %v", err)
	}
	if len(fsMock.ExperimentsList) != 1 {
		t.Errorf("expected exactly 1 experiment in mock, got %d", len(fsMock.ExperimentsList))
	}
	if len(fsMock.Metrics) != 1 {
		t.Errorf("expected exactly 1 metric in mock, got %d", len(fsMock.Metrics))
	}

	// 2. Starts Experiment because desiredState == Running
	var runningExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &runningExp)
	if runningExp.Status.Phase != flagsmithv1alpha1.PhaseConcluded &&
		runningExp.Status.Phase != flagsmithv1alpha1.PhaseRunning &&
		runningExp.Status.Phase != flagsmithv1alpha1.PhaseCollecting {
		t.Errorf("expected running/collecting/concluded phase, got %s", runningExp.Status.Phase)
	}

	// 3. Verify Results are mapped into Status
	if runningExp.Status.Results == nil {
		t.Fatalf("expected status.results to be populated")
	}
	if runningExp.Status.Results.UsersEnrolled != 300 {
		t.Errorf("expected 300 users enrolled, got %d", runningExp.Status.Results.UsersEnrolled)
	}
	if runningExp.Status.Results.WinningVariation != "green" {
		t.Errorf("expected winner green, got %s", runningExp.Status.Results.WinningVariation)
	}
	if runningExp.Status.Results.WinProbability < 0.95 {
		t.Errorf("expected win probability >= 0.95, got %f", runningExp.Status.Results.WinProbability)
	}

	// In Recommend mode, status.promotion.recommended must be set
	if runningExp.Status.Promotion.Recommended != "green" {
		t.Errorf("expected recommendation green, got %s", runningExp.Status.Promotion.Recommended)
	}

	// 4. Feature Lock Integration Check:
	// The Feature controller must recognize that this feature is locked while the Experiment is running!
	featRec := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}
	featReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("feature reconcile failed: %v", err)
	}

	var lockedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &lockedFeat)
	if !lockedFeat.Status.LockedByExperiment {
		t.Errorf("expected Feature to report LockedByExperiment=true while Experiment is active!")
	}
	_ = expID
}

func TestExperimentReconciler_SampleRatioMismatchBlocksConcluded(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	fsMock := fsfake.NewClient()
	// INJECT SRM: p-value < 0.001
	fsMock.InjectSRM = true

	recorder := record.NewFakeRecorder(50)
	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}
	_, _ = reconciler.Reconcile(context.Background(), req)
	_, _ = reconciler.Reconcile(context.Background(), req)

	var updated flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)

	// SAFETY RULE: SRM must NEVER report Concluded!
	if updated.Status.Phase == flagsmithv1alpha1.PhaseConcluded {
		t.Fatalf("SAFETY VIOLATION: Experiment declared Concluded despite Sample Ratio Mismatch!")
	}

	srmCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionSampleRatioMismatch)
	if srmCond == nil || srmCond.Status != metav1.ConditionTrue {
		t.Errorf("expected Condition SampleRatioMismatch=True, got %+v", srmCond)
	}
	if !updated.Status.Results.SRMWarning {
		t.Errorf("expected srmWarning=true in results status")
	}
}

func TestExperimentReconciler_CollectingBelowThreshold(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	fsMock := fsfake.NewClient()
	// Inject low exposures result (< 50 identities per variation)
	nowStr := time.Now().UTC().Format(time.RFC3339)
	fsMock.Results[51] = &flagsmith.ExperimentResults{
		Results: flagsmith.ExperimentResultsDetail{
			AsOf: nowStr,
			Payload: flagsmith.ExperimentResultsPayload{
				Metrics: []flagsmith.ExperimentMetricResult{
					{
						MetricID: 1,
						Variants: map[string]flagsmith.ExperimentVariantStats{
							"control": {N: 20, Sum: 2.0},
							"green":   {N: 18, Sum: 4.0},
						},
						Inference: map[string]*flagsmith.ExperimentInferenceStats{
							"green": nil, // no inference computed below minimum thresholds!
						},
					},
				},
			},
		},
	}

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}
	_, _ = reconciler.Reconcile(context.Background(), req)
	_, _ = reconciler.Reconcile(context.Background(), req)

	var updated flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)

	if updated.Status.Phase != flagsmithv1alpha1.PhaseCollecting {
		t.Errorf("expected phase Collecting below 50 exposures, got %s", updated.Status.Phase)
	}
}

func TestExperimentReconciler_OrphanDeletion(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)

	exp := newTestExperiment("test-exp", "default", "test-conn", "test-feat")
	exp.Finalizers = []string{experimentFinalizer}
	now := metav1.Now()
	exp.DeletionTimestamp = &now
	exp.Status.FlagsmithExperimentID = 77

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	fsMock := fsfake.NewClient()
	fsMock.ExperimentsList[77] = &flagsmith.Experiment{
		ID:     77,
		Name:   "test-exp",
		Status: "running",
	}

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-exp"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile deletion failed: %v", err)
	}

	// CRITICAL SAFETY RULE: Orphan deletion must leave running experiment in Flagsmith untouched!
	if expObj, ok := fsMock.ExperimentsList[77]; !ok || expObj.Status != "running" {
		t.Fatalf("SAFETY VIOLATION: Deleting Experiment CR stopped or deleted running Flagsmith experiment!")
	}
}

func TestExperimentReconciler_SecretNeverLeaked(t *testing.T) {
	scheme := setupTestScheme()
	secretCanary := "SECRET_TOKEN_CANARY_EXP_889900"
	conn := newHealthyConnection("test-conn", "default", "exp-secret")
	secret := newTestSecret("exp-secret", "default", "apiKey", secretCanary)
	feat := newReadyFeature("test-feat", "default", "test-conn", 101, "green", 55)
	exp := newTestExperiment("leak-exp", "default", "test-conn", "test-feat")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat, exp).
		WithStatusSubresource(&flagsmithv1alpha1.Experiment{}).
		Build()

	recorder := record.NewFakeRecorder(50)
	fsMock := fsfake.NewClient()

	reconciler := &ExperimentReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "leak-exp"}}
	_, _ = reconciler.Reconcile(context.Background(), req)

	var updated flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)

	for _, c := range updated.Status.Conditions {
		if strings.Contains(c.Message, secretCanary) || strings.Contains(c.Reason, secretCanary) {
			t.Fatalf("SECRET LEAKED in condition: %+v", c)
		}
	}

	events := drainEvents(recorder)
	for _, ev := range events {
		if strings.Contains(ev, secretCanary) {
			t.Fatalf("SECRET LEAKED in event: %s", ev)
		}
	}
}
