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

func newTestFeature(name, ns, connName, flagName string) *flagsmithv1alpha1.Feature {
	return &flagsmithv1alpha1.Feature{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  ns,
			Generation: 1,
		},
		Spec: flagsmithv1alpha1.FeatureSpec{
			ConnectionRef: corev1.LocalObjectReference{Name: connName},
			Name:          flagName,
			Description:   "Test feature description",
			Enabled:       true,
			Value:         "control_val",
			Variations: []flagsmithv1alpha1.VariationSpec{
				{Key: "var_a", Value: "val_a"},
			},
			Allocations: map[string]int{
				"var_a": 25,
			},
			ManagementPolicy: flagsmithv1alpha1.ManagementPolicyEnforce,
			DeletionPolicy:   flagsmithv1alpha1.DeletionPolicyOrphan,
		},
	}
}

func newHealthyConnection(name, ns, secretName string) *flagsmithv1alpha1.FlagsmithConnection {
	return &flagsmithv1alpha1.FlagsmithConnection{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  ns,
			Generation: 1,
		},
		Spec: flagsmithv1alpha1.FlagsmithConnectionSpec{
			APIURL: "http://localhost:8000/api/v1/",
			CredentialsSecretRef: flagsmithv1alpha1.SecretKeySelector{
				Name: secretName,
				Key:  "apiKey",
			},
			Project:        "demo",
			EnvironmentKey: "test-env-key",
		},
		Status: flagsmithv1alpha1.FlagsmithConnectionStatus{
			ProjectID: 1,
			Conditions: []metav1.Condition{
				{
					Type:   flagsmithv1alpha1.ConditionAuthenticated,
					Status: metav1.ConditionTrue,
					Reason: flagsmithv1alpha1.ReasonConnectionValid,
				},
				{
					Type:   flagsmithv1alpha1.ConditionReachable,
					Status: metav1.ConditionTrue,
					Reason: flagsmithv1alpha1.ReasonConnectionValid,
				},
				{
					Type:   flagsmithv1alpha1.ConditionWarehouseConnected,
					Status: metav1.ConditionTrue,
					Reason: flagsmithv1alpha1.ReasonWarehouseConnected,
				},
			},
		},
	}
}

func TestFeatureReconciler_UnauthenticatedConnectionBlocks(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	// Make connection unauthenticated
	conn.Status.Conditions[0].Status = metav1.ConditionFalse

	feat := newTestFeature("test-feat", "default", "test-conn", "flag_1")
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	recorder := record.NewFakeRecorder(10)
	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RequeueAfter != 30*time.Second {
		t.Errorf("expected 30s requeue on unauthenticated connection, got %v", res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)
	readyCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionReady)
	if readyCond == nil || readyCond.Status != metav1.ConditionFalse {
		t.Errorf("expected Ready=False when connection is unauthenticated, got %+v", readyCond)
	}
}

func TestFeatureReconciler_CreateAndSync(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newTestFeature("test-feat", "default", "test-conn", "my_cart_btn")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	fsMock := fsfake.NewClient()

	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if res.RequeueAfter != healthyRequeueInterval {
		t.Errorf("expected %v requeue, got %v", healthyRequeueInterval, res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.Feature
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated feature: %v", err)
	}

	if updated.Status.FlagsmithID == 0 {
		t.Errorf("expected FlagsmithID > 0, got 0")
	}
	if len(updated.Status.VariationIDs) != 1 || updated.Status.VariationIDs["var_a"] == 0 {
		t.Errorf("expected variation 'var_a' to have non-zero ID, got %+v", updated.Status.VariationIDs)
	}

	// Verify conditions Ready=True, Synced=True, Drifted=False
	readyCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionReady)
	if readyCond == nil || readyCond.Status != metav1.ConditionTrue {
		t.Errorf("expected Ready=True, got %+v", readyCond)
	}
	syncedCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionSynced)
	if syncedCond == nil || syncedCond.Status != metav1.ConditionTrue {
		t.Errorf("expected Synced=True, got %+v", syncedCond)
	}
	driftCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionDrifted)
	if driftCond == nil || driftCond.Status != metav1.ConditionFalse {
		t.Errorf("expected Drifted=False, got %+v", driftCond)
	}
}

func TestFeatureReconciler_InPlaceVariationUpdate(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newTestFeature("test-feat", "default", "test-conn", "my_flag")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	_, _ = reconciler.Reconcile(context.Background(), req)

	var created flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &created)
	initialVarID := created.Status.VariationIDs["var_a"]

	// Now modify variation value in spec from "val_a" to "val_a_updated" and add "var_b"
	created.Spec.Variations = []flagsmithv1alpha1.VariationSpec{
		{Key: "var_a", Value: "val_a_updated"},
		{Key: "var_b", Value: "val_b"},
	}
	_ = fakeClient.Update(context.Background(), &created)

	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile after variation update failed: %v", err)
	}

	var afterUpdate flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &afterUpdate)

	// In-place update check: var_a option ID must be PRESERVED
	if afterUpdate.Status.VariationIDs["var_a"] != initialVarID {
		t.Errorf("expected in-place update to preserve option ID %d, got %d", initialVarID, afterUpdate.Status.VariationIDs["var_a"])
	}
	if afterUpdate.Status.VariationIDs["var_b"] == 0 {
		t.Errorf("expected new variation var_b to have non-zero ID")
	}
}

func TestFeatureReconciler_ObserveModeNeverWrites(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newTestFeature("test-feat", "default", "test-conn", "observed_flag")
	feat.Spec.ManagementPolicy = flagsmithv1alpha1.ManagementPolicyObserve

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	// Pre-create the flag in Flagsmith with DIFFERENT values to simulate drift
	featObj, _ := fsMock.CreateFeature(context.Background(), 1, &flagsmith.Feature{
		Name:           "observed_flag",
		Type:           "MULTIVARIATE",
		InitialValue:   "remote_val_differs",
		DefaultEnabled: false,
	})
	feat.Status.FlagsmithID = featObj.ID
	_ = fakeClient.Status().Update(context.Background(), feat)

	// Clear write calls after setup
	fsMock.WriteCalls = nil

	recorder := record.NewFakeRecorder(20)
	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-feat"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	// CRITICAL PROOF: Observe mode must NEVER call write methods on Flagsmith!
	if len(fsMock.WriteCalls) > 0 {
		t.Fatalf("SAFETY VIOLATION: Observe mode made %d write calls: %v", len(fsMock.WriteCalls), fsMock.WriteCalls)
	}

	var updated flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)
	driftCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionDrifted)
	if driftCond == nil || driftCond.Status != metav1.ConditionTrue {
		t.Errorf("expected Drifted=True in Observe mode, got %+v", driftCond)
	}
}

func TestFeatureReconciler_AdoptionRefusalAndApproval(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newTestFeature("adopt-feat", "default", "test-conn", "pre_existing_flag")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	// Pre-create the flag in Flagsmith
	_, _ = fsMock.CreateFeature(context.Background(), 1, &flagsmith.Feature{
		Name: "pre_existing_flag",
		Type: "MULTIVARIATE",
	})

	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "adopt-feat"}}

	// 1. Reconcile WITHOUT adoption annotation: MUST REFUSE
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}

	var refused flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &refused)
	conflictCond := meta.FindStatusCondition(refused.Status.Conditions, flagsmithv1alpha1.ConditionConflict)
	if conflictCond == nil || conflictCond.Status != metav1.ConditionTrue || conflictCond.Reason != flagsmithv1alpha1.ReasonAdoptionRefused {
		t.Fatalf("expected Conflict=True (AdoptionRefused), got %+v", conflictCond)
	}
	if refused.Status.FlagsmithID != 0 {
		t.Errorf("expected FlagsmithID to remain 0 when adoption refused, got %d", refused.Status.FlagsmithID)
	}

	// 2. Add adoption annotation and reconcile again: MUST ADOPT
	refused.Annotations = map[string]string{adoptAnnotation: "true"}
	_ = fakeClient.Update(context.Background(), &refused)

	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile with adopt annotation failed: %v", err)
	}

	var adopted flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &adopted)
	if adopted.Status.FlagsmithID == 0 {
		t.Errorf("expected adopted flag to have non-zero FlagsmithID")
	}
	conflictAfter := meta.FindStatusCondition(adopted.Status.Conditions, flagsmithv1alpha1.ConditionConflict)
	if conflictAfter != nil && conflictAfter.Status == metav1.ConditionTrue {
		t.Errorf("expected Conflict=False after adoption, got %+v", conflictAfter)
	}
}

func TestFeatureReconciler_DuplicateOwnerConflict(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")

	// First CR that owns the flag
	feat1 := newTestFeature("feat-owner-1", "default", "test-conn", "shared_flag_name")
	feat1.UID = "uid-1"
	feat1.Status.FlagsmithID = 101

	// Second CR in same namespace with same flag name
	feat2 := newTestFeature("feat-owner-2", "default", "test-conn", "shared_flag_name")
	feat2.UID = "uid-2"

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat1, feat2).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req2 := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "feat-owner-2"}}
	_, err := reconciler.Reconcile(context.Background(), req2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var updated2 flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req2.NamespacedName, &updated2)
	conflictCond := meta.FindStatusCondition(updated2.Status.Conditions, flagsmithv1alpha1.ConditionConflict)
	if conflictCond == nil || conflictCond.Status != metav1.ConditionTrue || conflictCond.Reason != flagsmithv1alpha1.ReasonDuplicateFeatureName {
		t.Errorf("expected Conflict=True (DuplicateFeatureName), got %+v", conflictCond)
	}
}

func TestFeatureReconciler_LockHandlingNoRetryStorm(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")
	feat := newTestFeature("locked-feat", "default", "test-conn", "locked_flag")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock := fsfake.NewClient()
	// Pre-create the feature
	createdFeat, _ := fsMock.CreateFeature(context.Background(), 1, &flagsmith.Feature{
		Name: "locked_flag",
		Type: "MULTIVARIATE",
	})
	feat.Status.FlagsmithID = createdFeat.ID
	_ = fakeClient.Status().Update(context.Background(), feat)

	// Start an active experiment on this feature in Flagsmith
	fsMock.StartFakeExperiment(createdFeat.ID, "active-checkout-exp")

	// Reset write calls
	fsMock.WriteCalls = nil

	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(20),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "locked-feat"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile returned error on locked flag: %v (locks are states, never errors!)", err)
	}

	// Must requeue after healthy interval (60s) without error
	if res.RequeueAfter != healthyRequeueInterval {
		t.Errorf("expected 60s requeue on locked feature, got %v", res.RequeueAfter)
	}

	// Must NOT write variations or allocations
	if len(fsMock.WriteCalls) > 0 {
		t.Errorf("expected ZERO writes to locked feature, got: %v", fsMock.WriteCalls)
	}

	var updated flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)

	if !updated.Status.LockedByExperiment {
		t.Errorf("expected LockedByExperiment=true in status")
	}
	lockCond := meta.FindStatusCondition(updated.Status.Conditions, flagsmithv1alpha1.ConditionLockedByExperiment)
	if lockCond == nil || lockCond.Status != metav1.ConditionTrue {
		t.Errorf("expected condition LockedByExperiment=True, got %+v", lockCond)
	}
}

func TestFeatureReconciler_DeletionPolicies(t *testing.T) {
	scheme := setupTestScheme()
	conn := newHealthyConnection("test-conn", "default", "fs-secret")
	secret := newTestSecret("fs-secret", "default", "apiKey", "test-key-12345")

	// 1. Orphan Deletion: leaves feature in Flagsmith
	featOrphan := newTestFeature("orphan-feat", "default", "test-conn", "orphan_flag")
	featOrphan.Finalizers = []string{featureFinalizer}
	now := metav1.Now()
	featOrphan.DeletionTimestamp = &now
	featOrphan.Spec.DeletionPolicy = flagsmithv1alpha1.DeletionPolicyOrphan
	featOrphan.Status.FlagsmithID = 101

	fakeClient1 := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, featOrphan).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock1 := fsfake.NewClient()
	fsMock1.Features[101] = &flagsmith.Feature{ID: 101, Name: "orphan_flag"}

	rec1 := &FeatureReconciler{
		Client:   fakeClient1,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock1, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock1),
	}

	req1 := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "orphan-feat"}}
	_, err := rec1.Reconcile(context.Background(), req1)
	if err != nil {
		t.Fatalf("orphan deletion failed: %v", err)
	}

	// Verify feature STILL exists in Flagsmith
	if _, ok := fsMock1.Features[101]; !ok {
		t.Errorf("Orphan policy deleted feature in Flagsmith! Must leave it.")
	}

	// 2. Delete Policy (when NOT locked): deletes feature in Flagsmith
	featDelete := newTestFeature("del-feat", "default", "test-conn", "del_flag")
	featDelete.Finalizers = []string{featureFinalizer}
	featDelete.DeletionTimestamp = &now
	featDelete.Spec.DeletionPolicy = flagsmithv1alpha1.DeletionPolicyDelete
	featDelete.Status.FlagsmithID = 102

	fakeClient2 := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, featDelete).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock2 := fsfake.NewClient()
	fsMock2.Features[102] = &flagsmith.Feature{ID: 102, Name: "del_flag"}

	rec2 := &FeatureReconciler{
		Client:   fakeClient2,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock2, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock2),
	}

	req2 := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "del-feat"}}
	_, err = rec2.Reconcile(context.Background(), req2)
	if err != nil {
		t.Fatalf("delete deletion failed: %v", err)
	}

	// Verify feature was deleted in Flagsmith
	if _, ok := fsMock2.Features[102]; ok {
		t.Errorf("Delete policy failed to delete feature 102 in Flagsmith")
	}

	// 3. Delete Policy (when LOCKED): MUST REFUSE
	featLockedDel := newTestFeature("locked-del-feat", "default", "test-conn", "locked_del_flag")
	featLockedDel.Finalizers = []string{featureFinalizer}
	featLockedDel.DeletionTimestamp = &now
	featLockedDel.Spec.DeletionPolicy = flagsmithv1alpha1.DeletionPolicyDelete
	featLockedDel.Status.FlagsmithID = 103

	fakeClient3 := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, featLockedDel).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	fsMock3 := fsfake.NewClient()
	fsMock3.Features[103] = &flagsmith.Feature{ID: 103, Name: "locked_del_flag"}
	fsMock3.StartFakeExperiment(103, "running-exp")

	rec3 := &FeatureReconciler{
		Client:   fakeClient3,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(10),
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock3, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock3),
	}

	req3 := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "locked-del-feat"}}
	_, err = rec3.Reconcile(context.Background(), req3)
	if err != nil {
		t.Fatalf("unexpected error on locked delete: %v", err)
	}

	// Verify feature was NOT deleted in Flagsmith
	if _, ok := fsMock3.Features[103]; !ok {
		t.Errorf("Delete policy deleted locked feature in Flagsmith! Must refuse while locked.")
	}
	var afterRefused flagsmithv1alpha1.Feature
	_ = fakeClient3.Get(context.Background(), req3.NamespacedName, &afterRefused)
	delRefusedCond := meta.FindStatusCondition(afterRefused.Status.Conditions, flagsmithv1alpha1.ConditionReady)
	if delRefusedCond == nil || delRefusedCond.Reason != flagsmithv1alpha1.ReasonDeleteRefusedLocked {
		t.Errorf("expected Reason %s, got %+v", flagsmithv1alpha1.ReasonDeleteRefusedLocked, delRefusedCond)
	}
}

func TestFeatureReconciler_SecretNeverLeaked(t *testing.T) {
	scheme := setupTestScheme()
	secretCanary := "CANARY_SECRET_SUPER_SECRET_TOKEN_991122"
	conn := newHealthyConnection("test-conn", "default", "canary-secret")
	secret := newTestSecret("canary-secret", "default", "apiKey", secretCanary)
	feat := newTestFeature("leak-test-feat", "default", "test-conn", "leak_flag")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret, feat).
		WithStatusSubresource(&flagsmithv1alpha1.Feature{}).
		Build()

	recorder := record.NewFakeRecorder(50)
	fsMock := fsfake.NewClient()

	reconciler := &FeatureReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
		LockChecker: flagsmith.NewAPILockChecker(fsMock),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "leak-test-feat"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var updated flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), req.NamespacedName, &updated)

	// Check conditions
	for _, c := range updated.Status.Conditions {
		if strings.Contains(c.Message, secretCanary) {
			t.Fatalf("SECRET LEAKED in condition message: %s", c.Message)
		}
		if strings.Contains(c.Reason, secretCanary) {
			t.Fatalf("SECRET LEAKED in condition reason: %s", c.Reason)
		}
	}

	// Check events
	events := drainEvents(recorder)
	for _, ev := range events {
		if strings.Contains(ev, secretCanary) {
			t.Fatalf("SECRET LEAKED in event: %s", ev)
		}
	}
}
