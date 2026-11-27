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
	"k8s.io/client-go/util/retry"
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
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=features,verbs=get;list;watch;update;patch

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

	// Terminal Ended check: if experiment has ended, it cannot be restarted
	if exp.Status.Phase == flagsmithv1alpha1.PhaseEnded {
		if exp.Spec.DesiredState == flagsmithv1alpha1.DesiredStateRunning {
			r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionFalse,
				"TerminalEnded", "Experiment has ended and cannot be restarted; create a new Experiment CR rather than restarting an ended experiment", corev1.EventTypeWarning)
			_ = r.updateStatus(ctx, &exp)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, nil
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
		// Only call EndExperiment if it was actually provisioned/started in Flagsmith
		if exp.Status.FlagsmithExperimentID != 0 &&
			(exp.Status.Phase == flagsmithv1alpha1.PhaseRunning || exp.Status.Phase == flagsmithv1alpha1.PhaseCollecting || exp.Status.Phase == flagsmithv1alpha1.PhaseConcluded || exp.Status.Phase == flagsmithv1alpha1.PhaseProvisioned) {
			if err := fsClient.EndExperiment(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID, &flagsmith.EndExperimentRequest{RolloutDecision: "control"}); err != nil {
				return r.handleError(ctx, &exp, err)
			}
		}
		exp.Status.Phase = flagsmithv1alpha1.PhaseEnded
		now := metav1.Now()
		if exp.Status.Promotion.EndedAt == nil {
			exp.Status.Promotion.EndedAt = &now
		}
		r.setCondition(&exp, flagsmithv1alpha1.ConditionProvisioned, metav1.ConditionTrue,
			"ExperimentEnded", "Experiment ended manually", corev1.EventTypeNormal)
		if r.Recorder != nil {
			r.Recorder.Event(&exp, corev1.EventTypeNormal, "ExperimentEnded", fmt.Sprintf("Experiment %q ended manually", exp.Name))
		}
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

		// Handle dynamic rollout percentage update while Running
		if exp.Spec.RolloutPercentage > 0 {
			if err := fsClient.UpdateExperimentRollout(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID, exp.Spec.RolloutPercentage); err != nil {
				r.setCondition(&exp, flagsmithv1alpha1.ConditionRolloutChangeNotApplied, metav1.ConditionTrue,
					"UpdateRolloutFailed", fmt.Sprintf("Failed to update rollout percentage: %v", err), corev1.EventTypeWarning)
			} else {
				r.setCondition(&exp, flagsmithv1alpha1.ConditionRolloutChangeNotApplied, metav1.ConditionFalse,
					"RolloutUpdated", fmt.Sprintf("Rollout percentage updated to %d%%", exp.Spec.RolloutPercentage), corev1.EventTypeNormal)
			}
		}

		refreshInterval := defaultRefreshInterval
		if exp.Spec.ResultsRefreshInterval != nil && exp.Spec.ResultsRefreshInterval.Duration >= minRefreshInterval {
			refreshInterval = exp.Spec.ResultsRefreshInterval.Duration
		}

		// Trigger results refresh
		if refErr := fsClient.RefreshExperimentResults(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID); refErr != nil {
			if flagsmith.IsTransient(refErr) {
				logger.Info("Results refresh throttled by Flagsmith, waiting interval")
			} else {
				return r.handleError(ctx, &exp, refErr)
			}
		}

		// Fetch latest results
		rawResults, err := fsClient.GetExperimentResults(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID)
		if err != nil {
			return r.handleError(ctx, &exp, err)
		}

		var winnerKey string
		var isFresh, srmDetected, minExposuresMet bool
		if rawResults != nil {
			winnerKey, isFresh, srmDetected, minExposuresMet = r.processResults(&exp, rawResults, refreshInterval)
		}

		// Promotion reconciliation
		if exp.Spec.Promotion.Mode == flagsmithv1alpha1.PromotionModePromote ||
			exp.Status.Phase == flagsmithv1alpha1.PhaseConcluded ||
			exp.Status.Promotion.Step != "" {
			promoteRes, err := r.reconcilePromotion(ctx, &exp, &feat, &conn, fsClient, winnerKey, isFresh, srmDetected, minExposuresMet)
			if err != nil || promoteRes.Requeue || promoteRes.RequeueAfter > 0 {
				return promoteRes, err
			}
			if exp.Status.Phase == flagsmithv1alpha1.PhaseEnded {
				return ctrl.Result{}, nil
			}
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

func (r *ExperimentReconciler) processResults(exp *flagsmithv1alpha1.Experiment, res *flagsmith.ExperimentResults, refreshInterval time.Duration) (string, bool, bool, bool) {
	summary := &flagsmithv1alpha1.ExperimentResultsSummary{
		AsOf: res.Results.AsOf,
	}

	// Calculate freshness
	isFresh := true
	if res.Results.AsOf != "" {
		if asOfTime, err := time.Parse(time.RFC3339, res.Results.AsOf); err == nil {
			if time.Since(asOfTime) > refreshInterval*2 {
				isFresh = false
			}
		}
	}
	if isFresh {
		r.setCondition(exp, flagsmithv1alpha1.ConditionResultsFresh, metav1.ConditionTrue,
			"ResultsFresh", fmt.Sprintf("Results fresh as of %s", res.Results.AsOf), corev1.EventTypeNormal)
	} else {
		r.setCondition(exp, flagsmithv1alpha1.ConditionResultsFresh, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonStaleResults, fmt.Sprintf("Results are stale (as of %s)", res.Results.AsOf), corev1.EventTypeWarning)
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
			if vStats.N < 50 || vStats.N < minExposuresRequired {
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
			"AwaitingExposures", "Collecting identities: each variation requires minimum exposures", corev1.EventTypeNormal)
	} else if winnerKey != "" && !srmDetected {
		exp.Status.Phase = flagsmithv1alpha1.PhaseConcluded
		r.setCondition(exp, flagsmithv1alpha1.ConditionConclusive, metav1.ConditionTrue,
			"Concluded", fmt.Sprintf("Winning variation %q met probability threshold %.2f", winnerKey, threshold), corev1.EventTypeNormal)
	} else {
		exp.Status.Phase = flagsmithv1alpha1.PhaseRunning
		r.setCondition(exp, flagsmithv1alpha1.ConditionConclusive, metav1.ConditionFalse,
			"Inconclusive", "Statistical evidence does not yet exceed thresholds", corev1.EventTypeNormal)
	}

	return winnerKey, isFresh, srmDetected, minExposuresMet
}

func (r *ExperimentReconciler) reconcilePromotion(
	ctx context.Context,
	exp *flagsmithv1alpha1.Experiment,
	feat *flagsmithv1alpha1.Feature,
	conn *flagsmithv1alpha1.FlagsmithConnection,
	fsClient flagsmith.Client,
	winnerKey string,
	isFresh bool,
	srmDetected bool,
	minExposuresMet bool,
) (ctrl.Result, error) {
	// Mode Recommend:
	if exp.Spec.Promotion.Mode == flagsmithv1alpha1.PromotionModeRecommend || exp.Spec.Promotion.Mode == "" {
		if winnerKey != "" {
			exp.Status.Promotion.Recommended = winnerKey
			exp.Status.Promotion.SuggestedPatch = fmt.Sprintf("spec:\n  allocations:\n    %s: 100\n", winnerKey)
			r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
				flagsmithv1alpha1.ReasonModeRecommend, "Promotion mode is Recommend; suggested patch generated for manual or GitOps rollout", corev1.EventTypeNormal)
			if r.Recorder != nil && exp.Status.Promotion.Step == "" {
				r.Recorder.Event(exp, corev1.EventTypeNormal, "WinnerRecommended",
					fmt.Sprintf("Winner %q recommended for rollout (win probability %.2f)", winnerKey, exp.Status.Results.WinProbability))
			}
		}
		return ctrl.Result{}, nil
	}

	// Mode Promote:
	// Evaluate all safety gates:

	// c. NO Sample Ratio Mismatch (SRM blocks promotion regardless of approval or conclusive state)
	if srmDetected || (exp.Status.Results != nil && exp.Status.Results.SRMWarning) {
		msg := "Sample ratio mismatch detected (SRM p < 0.001); promotion blocked for safety. Verify traffic routing before acting on results"
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonSampleRatioMismatch, msg, corev1.EventTypeWarning)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonSampleRatioMismatch, "Sample ratio mismatch", corev1.EventTypeWarning)
		return ctrl.Result{}, nil
	}

	// a. Phase is Concluded (exposures >= minExposuresPerVariation and win prob >= threshold)
	if !minExposuresMet {
		msg := fmt.Sprintf("Collecting data: minimum %d exposures per variation required before promotion", exp.Spec.Promotion.MinExposuresPerVariation)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonBelowMinExposures, msg, corev1.EventTypeNormal)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonBelowMinExposures, "Below minimum exposures", corev1.EventTypeNormal)
		return ctrl.Result{}, nil
	}

	if exp.Status.Phase != flagsmithv1alpha1.PhaseConcluded || winnerKey == "" {
		msg := "Collecting data: no variation has reached statistical significance yet"
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonNotConcluded, msg, corev1.EventTypeNormal)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonNotConcluded, "Not concluded", corev1.EventTypeNormal)
		return ctrl.Result{}, nil
	}

	// b. Results fresh
	if !isFresh {
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonStaleResults, "Experiment results are stale; waiting for next scheduled results evaluation", corev1.EventTypeNormal)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonStaleResults, "Stale results", corev1.EventTypeNormal)
		return ctrl.Result{}, nil
	}

	// d. Approval annotation
	approvedVar, hasApproval := exp.Annotations[flagsmithv1alpha1.AnnotationApproveRollout]
	if !hasApproval || approvedVar == "" {
		thresh := exp.Spec.Promotion.WinProbabilityThreshold
		if thresh == "" {
			thresh = "0.95"
		}
		winProb := 0.0
		if exp.Status.Results != nil {
			winProb = exp.Status.Results.WinProbability
		}
		msg := fmt.Sprintf("Winner %q reached %.2f win probability (threshold %s). To approve rollout run: kubectl annotate experiment %s %s=%s",
			winnerKey, winProb, thresh, exp.Name, flagsmithv1alpha1.AnnotationApproveRollout, winnerKey)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonNoApproval, msg, corev1.EventTypeNormal)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonNoApproval, "Awaiting approval annotation", corev1.EventTypeNormal)
		if r.Recorder != nil {
			r.Recorder.Event(exp, corev1.EventTypeNormal, "ApprovalRequired", msg)
		}
		return ctrl.Result{}, nil
	}

	if approvedVar != winnerKey {
		msg := fmt.Sprintf("Approval mismatch: annotated for %q but statistical winner is %q. To approve run: kubectl annotate experiment %s %s=%s --overwrite",
			approvedVar, winnerKey, exp.Name, flagsmithv1alpha1.AnnotationApproveRollout, winnerKey)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonApprovalMismatch, msg, corev1.EventTypeWarning)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonApprovalMismatch, "Approval mismatch", corev1.EventTypeWarning)
		if r.Recorder != nil {
			r.Recorder.Event(exp, corev1.EventTypeWarning, "ApprovalMismatch", msg)
		}
		return ctrl.Result{}, nil
	}

	// e. Referenced Feature checks
	if feat == nil {
		msg := fmt.Sprintf("Referenced Feature %q not found in namespace %s; verify Feature resource exists", exp.Spec.FeatureRef.Name, exp.Namespace)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonFeatureNotFound, msg, corev1.EventTypeWarning)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonFeatureNotFound, "Feature not found", corev1.EventTypeWarning)
		return ctrl.Result{}, nil
	}

	if feat.Spec.ManagementPolicy != flagsmithv1alpha1.ManagementPolicyEnforce {
		msg := fmt.Sprintf("Referenced Feature %q has %q managementPolicy; update Feature to spec.managementPolicy: Enforce to allow promotion", feat.Name, feat.Spec.ManagementPolicy)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonFeatureNotEnforce, msg, corev1.EventTypeWarning)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonFeatureNotEnforce, "Feature not in Enforce mode", corev1.EventTypeWarning)
		return ctrl.Result{}, nil
	}

	winnerOptID, ok := feat.Status.VariationIDs[winnerKey]
	if !ok || winnerOptID == 0 {
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonFeatureVariationMissing, fmt.Sprintf("Winning variation key %q not found in Feature variation IDs", winnerKey), corev1.EventTypeWarning)
		r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonFeatureVariationMissing, "Winning variation missing from Feature", corev1.EventTypeWarning)
		return ctrl.Result{}, nil
	}

	// All safety checks passed!
	r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionFalse,
		flagsmithv1alpha1.ReasonPromoted, "All promotion safety gates passed", corev1.EventTypeNormal)
	r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionApproved, metav1.ConditionTrue,
		flagsmithv1alpha1.ReasonPromoted, fmt.Sprintf("Promotion approved for winning variation %q", winnerKey), corev1.EventTypeNormal)

	// Crash-Safe State Machine
	if exp.Status.Promotion.Step == "" {
		exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepApproved
		exp.Status.Promotion.Winner = winnerKey
		if err := r.updateStatus(ctx, exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Step 1: Ending experiment in Flagsmith
	if exp.Status.Promotion.Step == flagsmithv1alpha1.PromotionStepApproved || exp.Status.Promotion.Step == flagsmithv1alpha1.PromotionStepEnding {
		exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepEnding
		endReq := &flagsmith.EndExperimentRequest{
			RolloutDecision: "variant",
			RolloutVariant:  &winnerOptID,
		}
		if err := fsClient.EndExperiment(ctx, conn.Spec.EnvironmentKey, exp.Status.FlagsmithExperimentID, endReq); err != nil {
			return r.handleError(ctx, exp, err)
		}
		now := metav1.Now()
		exp.Status.Promotion.EndedAt = &now
		exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepEnded
		if err := r.updateStatus(ctx, exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Step 2: Patch Feature CR allocations to 100% winner
	if exp.Status.Promotion.Step == flagsmithv1alpha1.PromotionStepEnded {
		patchErr := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			var currentFeat flagsmithv1alpha1.Feature
			if err := r.Get(ctx, types.NamespacedName{Namespace: exp.Namespace, Name: exp.Spec.FeatureRef.Name}, &currentFeat); err != nil {
				return err
			}
			currentFeat.Spec.Allocations = map[string]int{winnerKey: 100}
			return r.Update(ctx, &currentFeat)
		})
		if patchErr != nil {
			r.setCondition(exp, flagsmithv1alpha1.ConditionPromotionBlocked, metav1.ConditionTrue,
				"FeaturePatchFailed", fmt.Sprintf("Failed to patch Feature allocations: %v", patchErr), corev1.EventTypeWarning)
			_ = r.updateStatus(ctx, exp)
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		now := metav1.Now()
		exp.Status.Promotion.PatchedAt = &now
		exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepFeaturePatched
		if err := r.updateStatus(ctx, exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Step 3: Done
	if exp.Status.Promotion.Step == flagsmithv1alpha1.PromotionStepFeaturePatched {
		now := metav1.Now()
		exp.Status.Promotion.At = &now
		exp.Status.Promotion.Step = flagsmithv1alpha1.PromotionStepDone
		exp.Status.Phase = flagsmithv1alpha1.PhaseEnded
		if r.Recorder != nil {
			r.Recorder.Event(exp, corev1.EventTypeNormal, "ExperimentPromoted",
				fmt.Sprintf("Winner %q promoted to 100%% allocation; Feature allocations updated", winnerKey))
		}
		if err := r.updateStatus(ctx, exp); err != nil {
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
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
