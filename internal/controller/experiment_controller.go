package controller

import (
	"context"
	"fmt"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

const (
	experimentFinalizer    = "flagsmith.operator.dev/finalizer"
	defaultRefreshInterval = 330 * time.Second // 5m30s (exceeds 5m server rate limit)
	minRefreshInterval     = 300 * time.Second // 5m00s minimum
)

// ExperimentReconciler reconciles an Experiment object.
type ExperimentReconciler struct {
	client.Client
	Scheme        *runtime.Scheme
	Recorder      record.EventRecorder
	ClientFactory ClientFactory
}

// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=experiments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=experiments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=experiments/finalizers,verbs=update

// Reconcile reconciles an Experiment custom resource.
func (r *ExperimentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var exp flagsmithv1alpha1.Experiment
	if err := r.Get(ctx, req.NamespacedName, &exp); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// 1. Resolve FlagsmithConnection
	var conn flagsmithv1alpha1.FlagsmithConnection
	connKey := types.NamespacedName{Namespace: exp.Namespace, Name: exp.Spec.ConnectionRef.Name}
	if err := r.Get(ctx, connKey, &conn); err != nil {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"ConnectionNotFound", fmt.Sprintf("FlagsmithConnection %q not found", exp.Spec.ConnectionRef.Name), corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhasePending
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	// Experimentation requires WarehouseConnected == True
	whCond := meta.FindStatusCondition(conn.Status.Conditions, flagsmithv1alpha1.ConditionWarehouseConnected)
	if whCond == nil || whCond.Status != metav1.ConditionTrue {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"WarehouseNotConnected", "FlagsmithConnection does not have a connected warehouse; experimentation requires a warehouse connection", corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhasePending
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	// 2. Resolve Feature CR
	var feat flagsmithv1alpha1.Feature
	featKey := types.NamespacedName{Namespace: exp.Namespace, Name: exp.Spec.FeatureRef.Name}
	if err := r.Get(ctx, featKey, &feat); err != nil {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"FeatureNotFound", fmt.Sprintf("Feature %q not found in namespace %q", exp.Spec.FeatureRef.Name, exp.Namespace), corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhasePending
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	featReady := meta.FindStatusCondition(feat.Status.Conditions, flagsmithv1alpha1.ConditionReady)
	isReadyOrLocked := featReady != nil && (featReady.Status == metav1.ConditionTrue || featReady.Reason == flagsmithv1alpha1.ReasonLockedByExperiment)
	if !isReadyOrLocked || feat.Status.FlagsmithID == 0 || len(feat.Status.VariationIDs) == 0 {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"FeatureNotReady", fmt.Sprintf("Feature %q is not Ready with provisioned Flagsmith ID and variations", exp.Spec.FeatureRef.Name), corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhasePending
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	// Validate split variation keys exist in Feature
	splitSum := 0
	for k, pct := range exp.Spec.Split {
		splitSum += pct
		if _, exists := feat.Status.VariationIDs[k]; !exists {
			msg := fmt.Sprintf("Split variation key %q not found in Feature %q variations", k, feat.Name)
			r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
				"InvalidSplit", msg, corev1.EventTypeWarning)
			exp.Status.Phase = flagsmithv1alpha1.PhaseFailed
			_ = r.updateStatus(ctx, &exp)
			return ctrl.Result{}, nil
		}
	}
	if splitSum > 100 {
		msg := fmt.Sprintf("Split allocations sum to %d%%, exceeding 100%%", splitSum)
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"InvalidSplit", msg, corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhaseFailed
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{}, nil
	}

	// 3. Initialize Flagsmith client
	apiKey, err := r.readSecretKey(ctx, conn.Namespace, conn.Spec.CredentialsSecretRef)
	if err != nil {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"SecretError", fmt.Sprintf("Failed to read connection secret: %v", err), corev1.EventTypeWarning)
		exp.Status.Phase = flagsmithv1alpha1.PhasePending
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	fsClient, err := r.newClient(conn.Spec.APIURL, apiKey)
	if err != nil {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
			"ClientError", fmt.Sprintf("Failed to initialize client: %v", err), corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{}, nil
	}

	// 4. Handle Deletion (Orphan Policy: Leave Flagsmith experiment untouched)
	if !exp.ObjectMeta.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(&exp, experimentFinalizer) {
			// Orphan policy: NEVER delete or end running experiment in Flagsmith on CR deletion
			controllerutil.RemoveFinalizer(&exp, experimentFinalizer)
			return ctrl.Result{}, r.Update(ctx, &exp)
		}
		return ctrl.Result{}, nil
	}

	// Ensure finalizer
	if !controllerutil.ContainsFinalizer(&exp, experimentFinalizer) {
		controllerutil.AddFinalizer(&exp, experimentFinalizer)
		if err := r.Update(ctx, &exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 5. Provision Metrics (Get or Create by name)
	if exp.Status.MetricIDs == nil {
		exp.Status.MetricIDs = make(map[string]int)
	}

	for _, m := range exp.Spec.Metrics {
		if _, ok := exp.Status.MetricIDs[m.Name]; !ok {
			existingMetric, mErr := fsClient.GetMetricByName(ctx, conn.Spec.EnvironmentKey, m.Name)
			if mErr != nil && flagsmith.IsTransient(mErr) {
				return ctrl.Result{RequeueAfter: transientBackoff}, nil
			}

			if existingMetric != nil {
				exp.Status.MetricIDs[m.Name] = existingMetric.ID
				if existingMetric.Definition.Event != m.Event {
					r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionTrue,
						"MetricDefinitionMismatch", fmt.Sprintf("Existing metric %q event (%q) differs from spec (%q); leaving unmodified", m.Name, existingMetric.Definition.Event, m.Event), corev1.EventTypeWarning)
				}
			} else {
				createdMetric, cErr := fsClient.CreateMetric(ctx, conn.Spec.EnvironmentKey, &flagsmith.Metric{
					Name:        m.Name,
					Aggregation: string(m.Aggregation),
					Direction:   string(m.Direction),
					Definition: flagsmith.MetricDefinition{
						Version: 1,
						Event:   m.Event,
					},
				})
				if cErr != nil {
					return r.handleError(ctx, &exp, cErr)
				}
				exp.Status.MetricIDs[m.Name] = createdMetric.ID
			}
		}
	}

	// 6. Provision Experiment in Draft Status (Idempotent lookup by name)
	if exp.Status.FlagsmithExperimentID == 0 {
		existingExp, err := fsClient.GetExperimentByName(ctx, conn.Spec.EnvironmentKey, exp.Name)
		if err != nil && flagsmith.IsTransient(err) {
			return ctrl.Result{RequeueAfter: transientBackoff}, nil
		}

		if existingExp != nil {
			exp.Status.FlagsmithExperimentID = existingExp.ID
			r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionTrue,
				"Provisioned", fmt.Sprintf("Found existing experiment %q (ID: %d)", exp.Name, existingExp.ID), corev1.EventTypeNormal)
		} else {
			// Build rollout configuration
			var mvAllocations []flagsmith.MultivariateFeatureStateValue
			for k, pct := range exp.Spec.Split {
				optID := feat.Status.VariationIDs[k]
				mvAllocations = append(mvAllocations, flagsmith.MultivariateFeatureStateValue{
					MultivariateFeatureOption: optID,
					PercentageAllocation:      float64(pct),
				})
			}

			rolloutPct := float64(exp.Spec.RolloutPercentage)
			if rolloutPct == 0 {
				rolloutPct = 100
			}

			var metricRefs []flagsmith.ExperimentMetricRef
			for _, m := range exp.Spec.Metrics {
				metricID := exp.Status.MetricIDs[m.Name]
				dir := string(m.ExpectedDirection)
				if dir == "" {
					dir = "increase"
				}
				metricRefs = append(metricRefs, flagsmith.ExperimentMetricRef{
					Metric:            metricID,
					ExpectedDirection: dir,
				})
			}

			newExp := &flagsmith.Experiment{
				Feature:    feat.Status.FlagsmithID,
				Name:       exp.Name,
				Hypothesis: exp.Spec.Hypothesis,
				Metrics:    metricRefs,
				ExperimentRollout: &flagsmith.ExperimentRollout{
					Enabled:           true,
					RolloutPercentage: rolloutPct,
					FeatureStateValue: map[string]interface{}{
						"type":  "string",
						"value": feat.Spec.Value,
					},
					MultivariateFeatureStateValues: mvAllocations,
				},
			}

			createdExp, err := fsClient.CreateExperiment(ctx, conn.Spec.EnvironmentKey, newExp)
			if err != nil {
				return r.handleError(ctx, &exp, err)
			}

			exp.Status.FlagsmithExperimentID = createdExp.ID
			exp.Status.Phase = flagsmithv1alpha1.PhaseProvisioned
			r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionTrue,
				"ProvisionedInDraft", "Experiment provisioned in draft state in Flagsmith", corev1.EventTypeNormal)
			if r.Recorder != nil {
				r.Recorder.Event(&exp, corev1.EventTypeNormal, "ExperimentProvisioned", fmt.Sprintf("Provisioned experiment %q in Flagsmith (ID: %d)", exp.Name, createdExp.ID))
			}

			if err := r.updateStatus(ctx, &exp); err != nil {
				return ctrl.Result{}, err
			}

			// Do not start in the same step
			if exp.Spec.DesiredState != flagsmithv1alpha1.DesiredStateRunning {
				return ctrl.Result{}, nil
			}
		}
	}

	// 7. Handle DesiredState == Ended
	if exp.Spec.DesiredState == flagsmithv1alpha1.DesiredStateEnded {
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionTrue,
			"EndedNotImplemented", "Ending an experiment is reserved for Phase 4; left unmodified", corev1.EventTypeNormal)
		exp.Status.Phase = flagsmithv1alpha1.PhaseEnded
		_ = r.updateStatus(ctx, &exp)
		return ctrl.Result{}, nil
	}

	// 8. Start Experiment when DesiredState == Running
	if exp.Spec.DesiredState == flagsmithv1alpha1.DesiredStateRunning &&
		(exp.Status.Phase == flagsmithv1alpha1.PhaseProvisioned || exp.Status.Phase == flagsmithv1alpha1.PhasePending || exp.Status.Phase == "") {

		if err := fsClient.StartExperiment(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID); err != nil {
			return r.handleError(ctx, &exp, err)
		}

		exp.Status.Phase = flagsmithv1alpha1.PhaseRunning
		if r.Recorder != nil {
			r.Recorder.Event(&exp, corev1.EventTypeNormal, "ExperimentStarted", fmt.Sprintf("Started experiment %q in Flagsmith", exp.Name))
		}
		if err := r.updateStatus(ctx, &exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 9. Results Loop while Running / Collecting / Concluded
	if exp.Status.Phase == flagsmithv1alpha1.PhaseRunning ||
		exp.Status.Phase == flagsmithv1alpha1.PhaseCollecting ||
		exp.Status.Phase == flagsmithv1alpha1.PhaseConcluded {

		refreshInterval := defaultRefreshInterval
		if exp.Spec.ResultsRefreshInterval != nil && exp.Spec.ResultsRefreshInterval.Duration >= minRefreshInterval {
			refreshInterval = exp.Spec.ResultsRefreshInterval.Duration
		}

		// Trigger results refresh
		if refErr := fsClient.RefreshExperimentResults(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID); refErr != nil {
			if flagsmith.IsTransient(refErr) {
				// Honor rate limit backoff if throttled
				var fsErr *flagsmith.Error
				if ok := (flagsmith.Classify(refErr) == flagsmith.ClassTransient); ok {
					logger.Info("Results refresh throttled by Flagsmith, waiting interval")
				}
				_ = fsErr
			} else {
				return r.handleError(ctx, &exp, refErr)
			}
		}

		// Fetch latest results
		rawResults, err := fsClient.GetExperimentResults(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID)
		if err != nil {
			return r.handleError(ctx, &exp, err)
		}

		if rawResults != nil {
			r.processResults(&exp, rawResults)
		}

		if err := r.updateStatus(ctx, &exp); err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{RequeueAfter: refreshInterval}, nil
	}

	if err := r.updateStatus(ctx, &exp); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *ExperimentReconciler) processResults(exp *flagsmithv1alpha1.Experiment, res *flagsmith.ExperimentResults) {
	summary := &flagsmithv1alpha1.ExperimentResultsSummary{
		AsOf: res.Results.AsOf,
	}

	// Calculate total users enrolled
	totalEnrolled := 0
	if res.Results.Payload.ExposuresTimeseries != nil {
		for _, pt := range res.Results.Payload.ExposuresTimeseries.Points {
			for _, n := range pt.NewIdentities {
				totalEnrolled += n
			}
		}
	}

	primaryMetric := exp.Spec.Metrics[0]
	primaryMetricID := exp.Status.MetricIDs[primaryMetric.Name]

	var primaryResult *flagsmith.ExperimentMetricResult
	for _, mr := range res.Results.Payload.Metrics {
		if mr.MetricID == primaryMetricID {
			primaryResult = &mr
			break
		}
	}
	if primaryResult == nil && len(res.Results.Payload.Metrics) > 0 {
		primaryResult = &res.Results.Payload.Metrics[0]
	}

	// Process variations & determine winner
	minExposuresMet := true
	winnerKey := ""
	maxWinProb := 0.0
	winningLift := 0.0

	threshold := 0.95
	if exp.Spec.Promotion.WinProbabilityThreshold != "" {
		if parsed, err := strconv.ParseFloat(exp.Spec.Promotion.WinProbabilityThreshold, 64); err == nil {
			threshold = parsed
		}
	}
	minExposuresRequired := 100
	if exp.Spec.Promotion.MinExposuresPerVariation > 0 {
		minExposuresRequired = exp.Spec.Promotion.MinExposuresPerVariation
	}

	if primaryResult != nil {
		for k, vStats := range primaryResult.Variants {
			if vStats.N < 50 {
				minExposuresMet = false
			}

			val := 0.0
			if vStats.N > 0 {
				val = vStats.Sum / float64(vStats.N)
			}

			vSummary := flagsmithv1alpha1.VariationResultSummary{
				Key:       k,
				Exposures: vStats.N,
				Value:     val,
			}

			if primaryResult.Inference != nil {
				if inf, ok := primaryResult.Inference[k]; ok && inf != nil {
					vSummary.Delta = inf.Lift
					vSummary.CILow = inf.CILow
					vSummary.CIHigh = inf.CIHigh
					vSummary.WinProbability = inf.ChanceToWin

					if inf.ChanceToWin > maxWinProb && inf.ChanceToWin >= threshold && vStats.N >= minExposuresRequired {
						maxWinProb = inf.ChanceToWin
						winnerKey = k
						winningLift = inf.Lift
					}
				}
			}

			summary.Variations = append(summary.Variations, vSummary)
		}
	}

	// Check Sample Ratio Mismatch
	srmDetected := false
	if res.Results.Payload.SRMPValue != nil && *res.Results.Payload.SRMPValue < 0.001 {
		srmDetected = true
		summary.SRMWarning = true
		r.setCondition(exp, flagsmithv1alpha1.ConditionSampleRatioMismatch, metav1.ConditionTrue,
			"SampleRatioMismatchDetected", fmt.Sprintf("Sample ratio mismatch detected (p-value: %f)", *res.Results.Payload.SRMPValue), corev1.EventTypeWarning)
	} else {
		summary.SRMWarning = false
		r.setCondition(exp, flagsmithv1alpha1.ConditionSampleRatioMismatch, metav1.ConditionFalse,
			"NoSampleRatioMismatch", "No sample ratio mismatch detected", corev1.EventTypeNormal)
	}

	summary.UsersEnrolled = totalEnrolled
	summary.WinningVariation = winnerKey
	summary.WinProbability = maxWinProb
	summary.Lift = winningLift
	exp.Status.Results = summary

	// Derive Phase
	if !minExposuresMet {
		exp.Status.Phase = flagsmithv1alpha1.PhaseCollecting
		r.setCondition(exp, flagsmithv1alpha1.ConditionConclusive, metav1.ConditionFalse,
			"AwaitingExposures", "Collecting identities: each variation requires at least 50 identities", corev1.EventTypeNormal)
	} else if winnerKey != "" && !srmDetected {
		exp.Status.Phase = flagsmithv1alpha1.PhaseConcluded
		r.setCondition(exp, flagsmithv1alpha1.ConditionConclusive, metav1.ConditionTrue,
			"Concluded", fmt.Sprintf("Winning variation %q met probability threshold %.2f", winnerKey, threshold), corev1.EventTypeNormal)

		// Recommend mode: record recommendation in status
		exp.Status.Promotion.Recommended = winnerKey
		if r.Recorder != nil {
			r.Recorder.Event(exp, corev1.EventTypeNormal, "ExperimentConcluded", fmt.Sprintf("Experiment concluded; recommending promotion of winning variant %q (P(WIN)=%.2f, Lift=%.2f)", winnerKey, maxWinProb, winningLift))
		}
	} else {
		exp.Status.Phase = flagsmithv1alpha1.PhaseRunning
		r.setCondition(exp, flagsmithv1alpha1.ConditionConclusive, metav1.ConditionFalse,
			"Inconclusive", "Statistical evidence does not yet exceed thresholds", corev1.EventTypeNormal)
	}

	r.setCondition(exp, flagsmithv1alpha1.ConditionResultsFresh, metav1.ConditionTrue,
		"ResultsFresh", fmt.Sprintf("Results fresh as of %s", summary.AsOf), corev1.EventTypeNormal)
}

func (r *ExperimentReconciler) handleError(ctx context.Context, exp *flagsmithv1alpha1.Experiment, err error) (ctrl.Result, error) {
	if flagsmith.IsTransient(err) {
		return ctrl.Result{RequeueAfter: transientBackoff}, nil
	}

	r.setCondition(exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
		"TerminalError", err.Error(), corev1.EventTypeWarning)
	exp.Status.Phase = flagsmithv1alpha1.PhaseFailed
	_ = r.updateStatus(ctx, exp)
	return ctrl.Result{}, nil
}

func (r *ExperimentReconciler) readSecretKey(ctx context.Context, namespace string, ref flagsmithv1alpha1.SecretKeySelector) (string, error) {
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &secret); err != nil {
		return "", err
	}
	val, ok := secret.Data[ref.Key]
	if !ok || len(val) == 0 {
		return "", fmt.Errorf("key %q not found or empty in secret %q", ref.Key, ref.Name)
	}
	return string(val), nil
}

func (r *ExperimentReconciler) newClient(apiURL, apiKey string) (flagsmith.Client, error) {
	if r.ClientFactory != nil {
		return r.ClientFactory(apiURL, apiKey)
	}
	return flagsmith.NewHTTPClient(apiURL, apiKey)
}

func (r *ExperimentReconciler) setCondition(
	exp *flagsmithv1alpha1.Experiment,
	condType string,
	status metav1.ConditionStatus,
	reason, message string,
	eventType string,
) {
	prior := meta.FindStatusCondition(exp.Status.Conditions, condType)
	if prior == nil || prior.Status != status || prior.Reason != reason {
		if r.Recorder != nil {
			r.Recorder.Event(exp, eventType, reason, message)
		}
	}

	meta.SetStatusCondition(&exp.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: exp.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	})
}

func (r *ExperimentReconciler) updateStatus(ctx context.Context, exp *flagsmithv1alpha1.Experiment) error {
	exp.Status.ObservedGeneration = exp.Generation
	return r.Status().Update(ctx, exp)
}

// SetupWithManager sets up the controller with the Manager.
func (r *ExperimentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&flagsmithv1alpha1.Experiment{}).
		Complete(r)
}
