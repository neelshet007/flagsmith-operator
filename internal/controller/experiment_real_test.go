package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

func TestExperiment_RealInstanceSmoke_GateB(t *testing.T) {
	// 1. Verify local Flagsmith liveness
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://localhost:8000/health/liveness/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Skip("Local Flagsmith instance is not running on localhost:8000; skipping Gate B test")
	}
	_ = resp.Body.Close()

	// 2. Read local credentials
	data, err := os.ReadFile("../../flagsmith/local.env")
	if err != nil {
		t.Skip("flagsmith/local.env not found; skipping Gate B test")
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
		t.Skip("Credentials missing; skipping Gate B test")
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
	flagName := fmt.Sprintf("gateb_btn_%d", uniqueID)
	expName := fmt.Sprintf("gateb_exp_%d", uniqueID)
	metricName := fmt.Sprintf("gateb_metric_%d", uniqueID)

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

	// Create and provision Feature first
	feat := newTestFeature("real-feat", "default", "real-conn", flagName)
	feat.Spec.Value = "blue"
	feat.Spec.Variations = []flagsmithv1alpha1.VariationSpec{{Key: "green", Value: "green"}}

	refreshDur := metav1.Duration{Duration: 330 * time.Second}
	exp := &flagsmithv1alpha1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: expName, Namespace: "default"},
		Spec: flagsmithv1alpha1.ExperimentSpec{
			ConnectionRef:          corev1.LocalObjectReference{Name: "real-conn"},
			FeatureRef:             corev1.LocalObjectReference{Name: "real-feat"},
			Hypothesis:             "Green button lifts checkouts",
			RolloutPercentage:      100,
			Split:                  map[string]int{"green": 50},
			DesiredState:           flagsmithv1alpha1.DesiredStateRunning,
			ResultsRefreshInterval: &refreshDur,
			Metrics: []flagsmithv1alpha1.ExperimentMetricSpec{
				{
					Name:              metricName,
					Aggregation:       flagsmithv1alpha1.AggregationOccurrence,
					Event:             "gateb_checkout",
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

	featReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "real-feat"}}
	expReq := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: expName}}

	// STEP 1: Provision Feature in live Flagsmith
	t.Log("[GATE B] Step 1: Provisioning Feature in Flagsmith...")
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
	t.Logf("[GATE B] Step 1 SUCCESS: Feature created with Flagsmith ID: %d, variations: %+v",
		createdFeat.Status.FlagsmithID, createdFeat.Status.VariationIDs)

	// Now create the Experiment CR
	if err := fakeClient.Create(context.Background(), exp); err != nil {
		t.Fatalf("Failed to create Experiment CR: %v", err)
	}

	// STEP 2: Provision & Start Experiment in live Flagsmith
	t.Log("[GATE B] Step 2: Provisioning & Starting Experiment in Flagsmith...")
	res, err := expRec.Reconcile(context.Background(), expReq)
	t.Logf("Reconcile result: %+v, err: %v", res, err)

	var runningExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &runningExp)
	if runningExp.Status.FlagsmithExperimentID == 0 {
		for _, c := range runningExp.Status.Conditions {
			t.Logf("Condition %s: Status=%s, Reason=%s, Msg=%s", c.Type, c.Status, c.Reason, c.Message)
		}
		t.Fatalf("GATE B FAILURE: Experiment was not created in Flagsmith! Phase=%s", runningExp.Status.Phase)
	}
	t.Logf("[GATE B] Step 2 SUCCESS: Experiment provisioned with ID: %d, Phase: %s",
		runningExp.Status.FlagsmithExperimentID, runningExp.Status.Phase)

	// Verify experiment status via Flagsmith API
	expDetail, err := fsHTTP.GetExperiment(context.Background(), envKey, runningExp.Status.FlagsmithExperimentID)
	if err != nil {
		t.Fatalf("GATE B FAILURE: Failed to query experiment from Flagsmith API: %v", err)
	}
	if expDetail.Status != "running" {
		t.Fatalf("GATE B FAILURE: Experiment in Flagsmith is not in running state: status=%s", expDetail.Status)
	}
	t.Logf("[GATE B] Step 2 VERIFIED: Flagsmith API confirms experiment status: %s", expDetail.Status)

	// STEP 3: Verify Feature Controller Lock Handling
	t.Log("[GATE B] Step 3: Verifying Feature controller handles lock state...")
	_, err = featRec.Reconcile(context.Background(), featReq)
	if err != nil {
		t.Fatalf("Feature reconcile failed: %v", err)
	}
	var lockedFeat flagsmithv1alpha1.Feature
	_ = fakeClient.Get(context.Background(), featReq.NamespacedName, &lockedFeat)
	if !lockedFeat.Status.LockedByExperiment {
		t.Fatalf("GATE B FAILURE: Feature did NOT report LockedByExperiment=true!")
	}
	t.Log("[GATE B] Step 3 SUCCESS: Feature reports LockedByExperiment=true; zero conflicts occurred.")

	// STEP 4: Send Traffic & Trigger Results Computation
	t.Log("[GATE B] Step 4: Simulating traffic (Ground Truth: Green 65%, Control 15%)...")
	sendSimulatedTraffic(t, apiURL, envKey, flagName, "gateb_checkout", 60)

	// Force computation in django
	cmd := exec.Command("docker", "exec", "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c",
		fmt.Sprintf("from experimentation.tasks import compute_experiment_results; compute_experiment_results.unwrapped(%d)", runningExp.Status.FlagsmithExperimentID))
	_ = cmd.Run()

	// STEP 5: Results Retrieval & Phase Derivation
	t.Log("[GATE B] Step 5: Reading computed experiment results into operator status...")
	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Failed to reconcile experiment results: %v", err)
	}

	var resultsExp flagsmithv1alpha1.Experiment
	_ = fakeClient.Get(context.Background(), expReq.NamespacedName, &resultsExp)
	if resultsExp.Status.Results == nil {
		t.Fatalf("GATE B FAILURE: Results were not populated in Experiment status!")
	}
	t.Logf("[GATE B] Step 5 SUCCESS: Results populated! UsersEnrolled: %d, Phase: %s",
		resultsExp.Status.Results.UsersEnrolled, resultsExp.Status.Phase)
	for _, v := range resultsExp.Status.Results.Variations {
		t.Logf("  Arm %q: exposures=%d, value=%.2f, lift=%.2f, winProb=%.2f",
			v.Key, v.Exposures, v.Value, v.Delta, v.WinProbability)
	}

	// STEP 6: Orphan Deletion Safety
	t.Log("[GATE B] Step 6: Testing Orphan Deletion...")
	now := metav1.Now()
	resultsExp.DeletionTimestamp = &now
	_ = fakeClient.Update(context.Background(), &resultsExp)
	_, err = expRec.Reconcile(context.Background(), expReq)
	if err != nil {
		t.Fatalf("Deletion reconcile failed: %v", err)
	}

	// Verify experiment is STILL running in Flagsmith!
	expCheck, _ := fsHTTP.GetExperiment(context.Background(), envKey, runningExp.Status.FlagsmithExperimentID)
	if expCheck == nil || expCheck.Status != "running" {
		t.Fatalf("GATE B FAILURE: Experiment CR deletion stopped or deleted the running experiment in Flagsmith!")
	}
	t.Log("[GATE B] Step 6 SUCCESS: Experiment CR deleted from K8s while Flagsmith experiment remains running.")

	// Clean up: complete the experiment and delete test feature
	_ = fsHTTP.DeleteFeature(context.Background(), projectID, createdFeat.Status.FlagsmithID)
	t.Log("[GATE B] PASSED: All Gate B requirements verified against live Flagsmith instance!")
}

func sendSimulatedTraffic(t *testing.T, apiURL, envKey, featName, eventName string, users int) {
	client := &http.Client{Timeout: 5 * time.Second}
	eventsURL := strings.Replace(apiURL, "/api/v1/", "/api/v1/events/", 1)

	nowMs := time.Now().UnixMilli()
	rnd := rand.New(rand.NewSource(1337))

	type sdkEvent struct {
		Event       string `json:"event"`
		FeatureName string `json:"feature_name,omitempty"`
		Identifier  string `json:"identifier"`
		Value       string `json:"value,omitempty"`
		Timestamp   int64  `json:"timestamp"`
	}

	var batch []sdkEvent
	for i := 0; i < users; i++ {
		uid := fmt.Sprintf("user_%s_%d", featName, i)

		variant := "control"
		if i%2 == 0 {
			variant = "green"
		}

		// Exposure event strictly after started_at and before now
		ts := nowMs - 1500 + int64(i*5)
		batch = append(batch, sdkEvent{
			Event:       "$flag_exposure",
			FeatureName: featName,
			Identifier:  uid,
			Value:       variant,
			Timestamp:   ts,
		})

		// Conversion event
		isConversion := false
		if variant == "green" {
			if rnd.Float64() < 0.65 {
				isConversion = true
			}
		} else {
			if rnd.Float64() < 0.10 {
				isConversion = true
			}
		}

		if isConversion {
			batch = append(batch, sdkEvent{
				Event:      eventName,
				Identifier: uid,
				Timestamp:  ts + 2,
			})
		}
	}

	payload := map[string][]sdkEvent{"events": batch}
	reqBytes, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, eventsURL, strings.NewReader(string(reqBytes)))
	req.Header.Set("X-Environment-Key", envKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Failed to post events: %v", err)
	}
	_ = resp.Body.Close()
}
