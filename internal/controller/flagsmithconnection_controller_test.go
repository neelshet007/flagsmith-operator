package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
	fsfake "github.com/neelshet/flagsmith-operator/internal/flagsmith/fake"
)

func setupTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = flagsmithv1alpha1.AddToScheme(s)
	return s
}

func newTestConnection(name, ns, secretName, secretKey string) *flagsmithv1alpha1.FlagsmithConnection {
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
				Key:  secretKey,
			},
			Project:        "demo",
			EnvironmentKey: "test-env-key",
		},
	}
}

func newTestSecret(name, ns, key, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
		},
		Data: map[string][]byte{
			key: []byte(value),
		},
	}
}

func TestFlagsmithConnectionReconciler_Healthy(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "fs-secret", "api-key")
	secret := newTestSecret("fs-secret", "default", "api-key", "valid-key-12345")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	fsMock := &fsfake.Client{
		ProjectID: 42,
		WarehouseConnections: []flagsmith.WarehouseConnection{
			{ID: 1, WarehouseType: "postgres", Status: "active"},
		},
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}
	result, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if result.RequeueAfter != healthyRequeueInterval {
		t.Errorf("expected requeue after %v, got %v", healthyRequeueInterval, result.RequeueAfter)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated connection: %v", err)
	}

	if updated.Status.ProjectID != 42 {
		t.Errorf("expected ProjectID 42, got %d", updated.Status.ProjectID)
	}
	if updated.Status.ObservedGeneration != 1 {
		t.Errorf("expected ObservedGeneration 1, got %d", updated.Status.ObservedGeneration)
	}

	// Verify all 3 conditions are True
	condMap := make(map[string]metav1.Condition)
	for _, c := range updated.Status.Conditions {
		condMap[c.Type] = c
	}

	for _, condType := range []string{
		flagsmithv1alpha1.ConditionReachable,
		flagsmithv1alpha1.ConditionAuthenticated,
		flagsmithv1alpha1.ConditionWarehouseConnected,
	} {
		c, ok := condMap[condType]
		if !ok {
			t.Errorf("missing condition %s", condType)
			continue
		}
		if c.Status != metav1.ConditionTrue {
			t.Errorf("expected condition %s to be True, got %s (reason: %s, message: %s)",
				condType, c.Status, c.Reason, c.Message)
		}
	}
}

func TestFlagsmithConnectionReconciler_MissingSecret(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "missing-secret", "api-key")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated connection: %v", err)
	}

	for _, c := range updated.Status.Conditions {
		if c.Status != metav1.ConditionFalse {
			t.Errorf("condition %s should be False on missing secret, got %s", c.Type, c.Status)
		}
		if c.Reason != flagsmithv1alpha1.ReasonSecretNotFound {
			t.Errorf("condition %s reason should be %s, got %s", c.Type, flagsmithv1alpha1.ReasonSecretNotFound, c.Reason)
		}
	}
}

func TestFlagsmithConnectionReconciler_UnreachableHost(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "fs-secret", "api-key")
	secret := newTestSecret("fs-secret", "default", "api-key", "my-key")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	fsMock := &fsfake.Client{
		ReachabilityErr: flagsmith.NewTransientError("connection refused", fmt.Errorf("dial tcp 127.0.0.1:8000: connect: connection refused")),
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if res.RequeueAfter != transientBackoff {
		t.Errorf("expected transient backoff %v, got %v", transientBackoff, res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated connection: %v", err)
	}

	for _, c := range updated.Status.Conditions {
		if c.Status != metav1.ConditionFalse {
			t.Errorf("condition %s expected False, got %s", c.Type, c.Status)
		}
		if c.Reason != flagsmithv1alpha1.ReasonHostUnreachable {
			t.Errorf("condition %s expected reason %s, got %s", c.Type, flagsmithv1alpha1.ReasonHostUnreachable, c.Reason)
		}
	}
}

func TestFlagsmithConnectionReconciler_BadAPIKey(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "fs-secret", "api-key")
	secret := newTestSecret("fs-secret", "default", "api-key", "bad-key")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	fsMock := &fsfake.Client{
		AuthErr: &flagsmith.Error{Class: flagsmith.ClassTerminal, StatusCode: 401, Message: "Flagsmith API returned 401: Invalid API key"},
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("expected no requeue on terminal auth failure, got %v", res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated connection: %v", err)
	}

	condMap := make(map[string]metav1.Condition)
	for _, c := range updated.Status.Conditions {
		condMap[c.Type] = c
	}

	// Reachable should be True
	if c, ok := condMap[flagsmithv1alpha1.ConditionReachable]; !ok || c.Status != metav1.ConditionTrue {
		t.Errorf("expected Reachable=True on bad key, got %v", c)
	}
	// Authenticated should be False
	if c, ok := condMap[flagsmithv1alpha1.ConditionAuthenticated]; !ok || c.Status != metav1.ConditionFalse || c.Reason != flagsmithv1alpha1.ReasonAuthenticationError {
		t.Errorf("expected Authenticated=False (AuthenticationError), got %v", c)
	}
}

func TestFlagsmithConnectionReconciler_EmptyWarehouseList(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "fs-secret", "api-key")
	secret := newTestSecret("fs-secret", "default", "api-key", "valid-key")

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(20)
	fsMock := &fsfake.Client{
		ProjectID:            1,
		WarehouseConnections: []flagsmith.WarehouseConnection{}, // empty!
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get updated connection: %v", err)
	}

	condMap := make(map[string]metav1.Condition)
	for _, c := range updated.Status.Conditions {
		condMap[c.Type] = c
	}

	whCond, ok := condMap[flagsmithv1alpha1.ConditionWarehouseConnected]
	if !ok {
		t.Fatalf("missing WarehouseConnected condition")
	}
	if whCond.Status != metav1.ConditionFalse {
		t.Errorf("expected WarehouseConnected=False, got %s", whCond.Status)
	}
	if whCond.Reason != flagsmithv1alpha1.ReasonWarehouseMissing {
		t.Errorf("expected reason %s, got %s", flagsmithv1alpha1.ReasonWarehouseMissing, whCond.Reason)
	}
	if !strings.Contains(whCond.Message, warehouseDocURL) {
		t.Errorf("expected warehouse message to contain docs url %q, got %q", warehouseDocURL, whCond.Message)
	}
}

func TestFlagsmithConnectionReconciler_RecoveryAndEventTransitions(t *testing.T) {
	scheme := setupTestScheme()
	conn := newTestConnection("test-conn", "default", "fs-secret", "api-key")

	// Initially secret does not exist
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(50)
	fsMock := &fsfake.Client{
		ProjectID: 1,
		WarehouseConnections: []flagsmith.WarehouseConnection{
			{ID: 1, WarehouseType: "postgres", Status: "active"},
		},
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "test-conn"}}

	// 1st reconcile: missing secret -> warning events emitted
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 1 failed: %v", err)
	}
	events1 := drainEvents(recorder)
	if len(events1) == 0 {
		t.Fatalf("expected events on initial reconcile failure, got none")
	}

	// 2nd reconcile without change -> no new events (transitions only!)
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 2 failed: %v", err)
	}
	events2 := drainEvents(recorder)
	if len(events2) != 0 {
		t.Errorf("expected NO new events when condition status has not changed, got: %v", events2)
	}

	// Now create secret (fix condition)
	secret := newTestSecret("fs-secret", "default", "api-key", "my-key")
	if err := fakeClient.Create(context.Background(), secret); err != nil {
		t.Fatalf("failed to create secret: %v", err)
	}

	// 3rd reconcile: should transition to healthy and emit normal events
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 3 failed: %v", err)
	}
	events3 := drainEvents(recorder)
	if len(events3) == 0 {
		t.Fatalf("expected transition events on recovery to healthy, got none")
	}

	// 4th reconcile healthy again: no new events
	_, err = reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile 4 failed: %v", err)
	}
	events4 := drainEvents(recorder)
	if len(events4) != 0 {
		t.Errorf("expected 0 events on steady-state healthy reconcile, got %d: %v", len(events4), events4)
	}
}

func TestFlagsmithConnectionReconciler_SecretNeverLeaked(t *testing.T) {
	scheme := setupTestScheme()
	secretCanary := "SECRET_CANARY_VALUE_SUPER_CONFIDENTIAL_998877"
	conn := newTestConnection("leak-test-conn", "default", "canary-secret", "api-key")
	secret := newTestSecret("canary-secret", "default", "api-key", secretCanary)

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(50)
	fsMock := &fsfake.Client{
		ProjectID: 1,
		WarehouseConnections: []flagsmith.WarehouseConnection{
			{ID: 1, WarehouseType: "postgres", Status: "active"},
		},
	}

	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeClient,
		Scheme:   scheme,
		Recorder: recorder,
		ClientFactory: func(apiURL, apiKey string) (flagsmith.Client, error) {
			return fsMock, nil
		},
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "leak-test-conn"}}
	_, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeClient.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("failed to get connection: %v", err)
	}

	// Check status conditions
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

func drainEvents(r *record.FakeRecorder) []string {
	var events []string
	for {
		select {
		case ev := <-r.Events:
			events = append(events, ev)
		default:
			return events
		}
	}
}
