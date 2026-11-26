package controller

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
)

func TestFlagsmithConnection_RealInstanceSmoke(t *testing.T) {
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

	var apiKey, envKey string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "FLAGSMITH_MASTER_API_KEY=") {
			apiKey = strings.TrimPrefix(line, "FLAGSMITH_MASTER_API_KEY=")
		}
		if strings.HasPrefix(line, "FLAGSMITH_ENV_KEY=") {
			envKey = strings.TrimPrefix(line, "FLAGSMITH_ENV_KEY=")
		}
	}
	if apiKey == "" || envKey == "" {
		t.Skip("Credentials missing in local.env; skipping real smoke test")
	}

	scheme := setupTestScheme()
	conn := &flagsmithv1alpha1.FlagsmithConnection{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "real-conn",
			Namespace:  "default",
			Generation: 1,
		},
		Spec: flagsmithv1alpha1.FlagsmithConnectionSpec{
			APIURL: "http://localhost:8000/api/v1/",
			CredentialsSecretRef: flagsmithv1alpha1.SecretKeySelector{
				Name: "real-secret",
				Key:  "apiKey",
			},
			Project:        "demo",
			EnvironmentKey: envKey,
		},
	}
	secret := newTestSecret("real-secret", "default", "apiKey", apiKey)

	fakeK8s := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(conn, secret).
		WithStatusSubresource(&flagsmithv1alpha1.FlagsmithConnection{}).
		Build()

	recorder := record.NewFakeRecorder(50)
	reconciler := &FlagsmithConnectionReconciler{
		Client:   fakeK8s,
		Scheme:   scheme,
		Recorder: recorder,
		// Using real HTTP client (ClientFactory is nil)
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "real-conn"}}

	// Reconcile with real Flagsmith
	res, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile against real Flagsmith failed: %v", err)
	}
	if res.RequeueAfter != healthyRequeueInterval {
		t.Errorf("Expected requeue after %v, got %v", healthyRequeueInterval, res.RequeueAfter)
	}

	var updated flagsmithv1alpha1.FlagsmithConnection
	if err := fakeK8s.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("Failed to get updated connection: %v", err)
	}

	if updated.Status.ProjectID == 0 {
		t.Errorf("Expected valid ProjectID > 0, got %d", updated.Status.ProjectID)
	}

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
		if !ok || c.Status != metav1.ConditionTrue {
			t.Errorf("Condition %s expected True, got %+v", condType, c)
		}
	}

	t.Logf("SUCCESS: Real Flagsmith smoke passed! ProjectID: %d, Conditions: Reachable=%s, Authenticated=%s, WarehouseConnected=%s",
		updated.Status.ProjectID,
		condMap[flagsmithv1alpha1.ConditionReachable].Status,
		condMap[flagsmithv1alpha1.ConditionAuthenticated].Status,
		condMap[flagsmithv1alpha1.ConditionWarehouseConnected].Status)
}
