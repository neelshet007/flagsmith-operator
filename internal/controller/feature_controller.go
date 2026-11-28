package controller

import (
	"context"
	"fmt"
	"strings"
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
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

const (
	featureFinalizer = "flagsmith.operator.dev/finalizer"
	adoptAnnotation  = "flagsmith.operator.dev/adopt"
)

// FeatureReconciler reconciles a Feature object.
type FeatureReconciler struct {
	client.Client
	Scheme        *runtime.Scheme
	Recorder      record.EventRecorder
	ClientFactory ClientFactory
	LockChecker   flagsmith.LockChecker
}

// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=features,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=features/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=features/finalizers,verbs=update

// Reconcile reconciles a Feature custom resource.
func (r *FeatureReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var feat flagsmithv1alpha1.Feature
	if err := r.Get(ctx, req.NamespacedName, &feat); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// 1. Resolve FlagsmithConnection
	var conn flagsmithv1alpha1.FlagsmithConnection
	connKey := types.NamespacedName{Namespace: feat.Namespace, Name: feat.Spec.ConnectionRef.Name}
	if err := r.Get(ctx, connKey, &conn); err != nil {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonConnectionNotReady, fmt.Sprintf("FlagsmithConnection %q not found", feat.Spec.ConnectionRef.Name), corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &feat)
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	// Connection must be Authenticated
	authCond := meta.FindStatusCondition(conn.Status.Conditions, flagsmithv1alpha1.ConditionAuthenticated)
	if authCond == nil || authCond.Status != metav1.ConditionTrue {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonConnectionNotReady, "Referenced FlagsmithConnection is not authenticated", corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &feat)
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	// 2. Read Secret & initialize Flagsmith client
	apiKey, err := r.readSecretKey(ctx, conn.Namespace, conn.Spec.CredentialsSecretRef)
	if err != nil {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonConnectionNotReady, "Failed to read credentials secret from connection", corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &feat)
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	fsClient, err := r.newClient(conn.Spec.APIURL, apiKey)
	if err != nil {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonConnectionNotReady, fmt.Sprintf("Failed to initialize client: %v", err), corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &feat)
		return ctrl.Result{}, nil
	}

	projectID := conn.Status.ProjectID
	if projectID == 0 {
		projectID, err = fsClient.ResolveProject(ctx, conn.Spec.Project)
		if err != nil {
			r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
				flagsmithv1alpha1.ReasonConnectionNotReady, fmt.Sprintf("Failed to resolve project: %v", err), corev1.EventTypeWarning)
			_ = r.updateStatus(ctx, &feat)
			return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
		}
	}

	lockChecker := r.LockChecker
	if lockChecker == nil {
		lockChecker = flagsmith.NewAPILockChecker(fsClient)
	}

	// 3. Handle Deletion
	if !feat.ObjectMeta.DeletionTimestamp.IsZero() {
		return r.handleDeletion(ctx, &feat, fsClient, lockChecker, conn.Spec.EnvironmentKey, projectID)
	}

	// Ensure finalizer
	if !controllerutil.ContainsFinalizer(&feat, featureFinalizer) {
		controllerutil.AddFinalizer(&feat, featureFinalizer)
		if err := r.Update(ctx, &feat); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 4. Check for duplicate Feature CR owner in namespace
	if conflict, msg := r.checkDuplicateOwner(ctx, &feat); conflict {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionConflict, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonDuplicateFeatureName, msg, corev1.EventTypeWarning)
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonDuplicateFeatureName, msg, corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, &feat)
		return ctrl.Result{}, nil
	}

	// 5. Adoption or Creation
	if feat.Status.FlagsmithID == 0 {
		existing, err := fsClient.GetFeatureByName(ctx, projectID, feat.Spec.Name)
		if err != nil {
			return r.handleError(ctx, &feat, err)
		}

		if existing != nil {
			// Found pre-existing flag: check adoption annotation
			if feat.Annotations[adoptAnnotation] != "true" {
				msg := fmt.Sprintf("Pre-existing Flagsmith flag %q found in project; adoption requires annotation %q: \"true\"", feat.Spec.Name, adoptAnnotation)
				r.setCondition(&feat, flagsmithv1alpha1.ConditionConflict, metav1.ConditionTrue,
					flagsmithv1alpha1.ReasonAdoptionRefused, msg, corev1.EventTypeWarning)
				r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
					flagsmithv1alpha1.ReasonAdoptionRefused, msg, corev1.EventTypeWarning)
				_ = r.updateStatus(ctx, &feat)
				return ctrl.Result{}, nil
			}
			// Adopt flag
			feat.Status.FlagsmithID = existing.ID
			if feat.Status.VariationIDs == nil {
				feat.Status.VariationIDs = make(map[string]int)
			}
			for _, opt := range existing.MultivariateOptions {
				feat.Status.VariationIDs[opt.Key] = opt.ID
			}
			r.setCondition(&feat, flagsmithv1alpha1.ConditionConflict, metav1.ConditionFalse,
				flagsmithv1alpha1.ReasonInSync, "Adopted existing Flagsmith flag", corev1.EventTypeNormal)
		} else {
			// Not found: create flag in Flagsmith
			newFeat := &flagsmith.Feature{
				Name:           feat.Spec.Name,
				Type:           "MULTIVARIATE",
				InitialValue:   feat.Spec.Value,
				DefaultEnabled: feat.Spec.Enabled,
				Description:    feat.Spec.Description,
			}
			created, err := fsClient.CreateFeature(ctx, projectID, newFeat)
			if err != nil {
				return r.handleError(ctx, &feat, err)
			}
			feat.Status.FlagsmithID = created.ID

			// Create variations
			if feat.Status.VariationIDs == nil {
				feat.Status.VariationIDs = make(map[string]int)
			}
			for _, v := range feat.Spec.Variations {
				opt, optErr := fsClient.CreateMultivariateOption(ctx, projectID, created.ID, &flagsmith.MultivariateOption{
					Key:                         v.Key,
					Type:                        "unicode",
					StringValue:                 v.Value,
					DefaultPercentageAllocation: 0,
				})
				if optErr != nil {
					return r.handleError(ctx, &feat, optErr)
				}
				feat.Status.VariationIDs[v.Key] = opt.ID
			}

			if r.Recorder != nil {
				r.Recorder.Event(&feat, corev1.EventTypeNormal, "FeatureCreated", fmt.Sprintf("Created feature %q in Flagsmith (ID: %d)", feat.Spec.Name, created.ID))
			}
		}
	}

	// 6. Lock Handling
	isLocked, lockErr := lockChecker.IsFeatureLocked(ctx, conn.Spec.EnvironmentKey, feat.Status.FlagsmithID)
	if lockErr != nil && flagsmith.IsTransient(lockErr) {
		return ctrl.Result{RequeueAfter: transientBackoff}, nil
	}
	if !isLocked {
		isLocked = r.checkLocalExperimentLock(ctx, &feat)
	}

	feat.Status.LockedByExperiment = isLocked
	if isLocked {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionLockedByExperiment, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonLockedByExperiment, "Feature is locked by an active experiment; variations and allocations cannot be modified", corev1.EventTypeWarning)
		r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonLockedByExperiment, "Feature is locked by an active experiment", corev1.EventTypeWarning)

		if err := r.updateStatus(ctx, &feat); err != nil {
			return ctrl.Result{}, err
		}
		// A lock is a state, not an error; requeue after 60s without error logging
		return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
	}

	r.setCondition(&feat, flagsmithv1alpha1.ConditionLockedByExperiment, metav1.ConditionFalse,
		flagsmithv1alpha1.ReasonInSync, "Feature is not locked by an experiment", corev1.EventTypeNormal)

	// 7. Read current state from Flagsmith
	fsFeat, err := fsClient.GetFeature(ctx, projectID, feat.Status.FlagsmithID)
	if err != nil {
		if flagsmith.Classify(err) == flagsmith.ClassTerminal {
			// Flag was deleted externally in Flagsmith
			if feat.Spec.ManagementPolicy == flagsmithv1alpha1.ManagementPolicyObserve {
				r.setCondition(&feat, flagsmithv1alpha1.ConditionDrifted, metav1.ConditionTrue,
					flagsmithv1alpha1.ReasonStateDriftDetected, "Feature was deleted in Flagsmith", corev1.EventTypeWarning)
				r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
					flagsmithv1alpha1.ReasonStateDriftDetected, "Feature deleted externally", corev1.EventTypeWarning)
				_ = r.updateStatus(ctx, &feat)
				return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
			}

			// Enforce mode: recreate feature
			feat.Status.FlagsmithID = 0
			feat.Status.VariationIDs = nil
			return r.Reconcile(ctx, req)
		}
		return r.handleError(ctx, &feat, err)
	}

	fsState, err := fsClient.GetEnvironmentFeatureState(ctx, conn.Spec.EnvironmentKey, feat.Status.FlagsmithID)
	if err != nil {
		return r.handleError(ctx, &feat, err)
	}

	// 8. Diff desired vs observed
	driftDiffs, optMap, allocMap := r.diffState(&feat, fsFeat, fsState)
	feat.Status.VariationIDs = optMap
	feat.Status.Observed = flagsmithv1alpha1.ObservedFeatureState{
		Enabled:     fsState != nil && fsState.Enabled,
		Value:       getFeatureStateValueString(fsState),
		Allocations: allocMap,
	}

	hasDrift := len(driftDiffs) > 0

	if hasDrift {
		diffSummary := strings.Join(driftDiffs, "; ")
		if feat.Spec.ManagementPolicy == flagsmithv1alpha1.ManagementPolicyObserve {
			// Observe mode: NEVER write to Flagsmith!
			r.setCondition(&feat, flagsmithv1alpha1.ConditionDrifted, metav1.ConditionTrue,
				flagsmithv1alpha1.ReasonStateDriftDetected, fmt.Sprintf("Drift detected: %s", diffSummary), corev1.EventTypeWarning)
			r.setCondition(&feat, flagsmithv1alpha1.ConditionSynced, metav1.ConditionFalse,
				flagsmithv1alpha1.ReasonDriftDetected, "State drifted from desired spec", corev1.EventTypeWarning)
			r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionTrue,
				flagsmithv1alpha1.ReasonInSync, "Feature is tracked in Observe mode", corev1.EventTypeNormal)

			if err := r.updateStatus(ctx, &feat); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
		}

		// Enforce mode: reconcile variations in-place
		updatedOptMap, vErr := r.reconcileVariationsInPlace(ctx, fsClient, projectID, feat.Status.FlagsmithID, feat.Spec.Variations, fsFeat.MultivariateOptions)
		if vErr != nil {
			return r.handleError(ctx, &feat, vErr)
		}
		feat.Status.VariationIDs = updatedOptMap

		// Reconcile environment feature state (enabled, value, allocations)
		if fsState != nil {
			desiredFS := r.buildDesiredFeatureState(feat.Status.FlagsmithID, feat.Spec.Enabled, feat.Spec.Value, feat.Spec.Allocations, updatedOptMap, fsState)
			if _, sErr := fsClient.UpdateEnvironmentFeatureState(ctx, conn.Spec.EnvironmentKey, fsState.ID, desiredFS); sErr != nil {
				return r.handleError(ctx, &feat, sErr)
			}
		}

		r.setCondition(&feat, flagsmithv1alpha1.ConditionDrifted, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonDriftCorrected, "Drift corrected to match desired spec", corev1.EventTypeNormal)
		if r.Recorder != nil {
			r.Recorder.Event(&feat, corev1.EventTypeNormal, "DriftCorrected", fmt.Sprintf("Corrected drift: %s", diffSummary))
		}
	} else {
		r.setCondition(&feat, flagsmithv1alpha1.ConditionDrifted, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonInSync, "No drift detected", corev1.EventTypeNormal)
	}

	r.setCondition(&feat, flagsmithv1alpha1.ConditionSynced, metav1.ConditionTrue,
		flagsmithv1alpha1.ReasonInSync, "Feature is in sync with Flagsmith", corev1.EventTypeNormal)
	r.setCondition(&feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionTrue,
		flagsmithv1alpha1.ReasonInSync, "Feature is ready and synchronized", corev1.EventTypeNormal)
	r.setCondition(&feat, flagsmithv1alpha1.ConditionConflict, metav1.ConditionFalse,
		flagsmithv1alpha1.ReasonInSync, "No conflicts", corev1.EventTypeNormal)

	if err := r.updateStatus(ctx, &feat); err != nil {
		logger.Error(err, "Failed to update Feature status")
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
}

func (r *FeatureReconciler) handleDeletion(
	ctx context.Context,
	feat *flagsmithv1alpha1.Feature,
	fsClient flagsmith.Client,
	lockChecker flagsmith.LockChecker,
	envKey string,
	projectID int,
) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(feat, featureFinalizer) {
		return ctrl.Result{}, nil
	}

	if feat.Spec.DeletionPolicy == flagsmithv1alpha1.DeletionPolicyDelete && feat.Status.FlagsmithID > 0 {
		// Refuse delete while locked by experiment
		isLocked, _ := lockChecker.IsFeatureLocked(ctx, envKey, feat.Status.FlagsmithID)
		if !isLocked {
			isLocked = r.checkLocalExperimentLock(ctx, feat)
		}
		if isLocked {
			r.setCondition(feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
				flagsmithv1alpha1.ReasonDeleteRefusedLocked, "Cannot delete feature while locked by a running experiment", corev1.EventTypeWarning)
			_ = r.updateStatus(ctx, feat)
			return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
		}

		// Delete in Flagsmith
		if err := fsClient.DeleteFeature(ctx, projectID, feat.Status.FlagsmithID); err != nil {
			if flagsmith.Classify(err) != flagsmith.ClassTerminal {
				return ctrl.Result{RequeueAfter: transientBackoff}, err
			}
		}
	}

	// Remove finalizer
	controllerutil.RemoveFinalizer(feat, featureFinalizer)
	return ctrl.Result{}, r.Update(ctx, feat)
}

func (r *FeatureReconciler) checkDuplicateOwner(ctx context.Context, feat *flagsmithv1alpha1.Feature) (bool, string) {
	var list flagsmithv1alpha1.FeatureList
	if err := r.List(ctx, &list, client.InNamespace(feat.Namespace)); err != nil {
		return false, ""
	}

	for _, other := range list.Items {
		if other.UID != feat.UID &&
			other.Spec.ConnectionRef.Name == feat.Spec.ConnectionRef.Name &&
			other.Spec.Name == feat.Spec.Name &&
			other.Status.FlagsmithID != 0 {
			return true, fmt.Sprintf("Another Feature CR %q already owns Flagsmith feature %q", other.Name, feat.Spec.Name)
		}
	}
	return false, ""
}

func (r *FeatureReconciler) diffState(
	feat *flagsmithv1alpha1.Feature,
	fsFeat *flagsmith.Feature,
	fsState *flagsmith.FeatureState,
) ([]string, map[string]int, map[string]int) {
	var diffs []string
	optMap := make(map[string]int)
	allocMap := make(map[string]int)

	// Map existing options by key
	existingByKey := make(map[string]flagsmith.MultivariateOption)
	if fsFeat != nil {
		for _, o := range fsFeat.MultivariateOptions {
			optMap[o.Key] = o.ID
			existingByKey[o.Key] = o
		}
	}

	// Compare variations
	for _, v := range feat.Spec.Variations {
		ex, ok := existingByKey[v.Key]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("missing variation %q", v.Key))
		} else if ex.StringValue != v.Value {
			diffs = append(diffs, fmt.Sprintf("variation %q value mismatch (spec: %q, remote: %q)", v.Key, v.Value, ex.StringValue))
		}
	}

	// Check for removed variations
	specKeys := make(map[string]bool)
	for _, v := range feat.Spec.Variations {
		specKeys[v.Key] = true
	}
	for k := range existingByKey {
		if !specKeys[k] {
			diffs = append(diffs, fmt.Sprintf("extraneous variation %q in remote", k))
		}
	}

	// Compare feature state enabled & control value
	if fsState != nil {
		if fsState.Enabled != feat.Spec.Enabled {
			diffs = append(diffs, fmt.Sprintf("enabled mismatch (spec: %t, remote: %t)", feat.Spec.Enabled, fsState.Enabled))
		}
		observedVal := getFeatureStateValueString(fsState)
		if observedVal != feat.Spec.Value {
			diffs = append(diffs, fmt.Sprintf("value mismatch (spec: %q, remote: %q)", feat.Spec.Value, observedVal))
		}

		// Read remote allocations
		optIDToKey := make(map[int]string)
		for k, id := range optMap {
			optIDToKey[id] = k
		}
		for _, mv := range fsState.MultivariateFeatureStateValues {
			key, ok := optIDToKey[mv.MultivariateFeatureOption]
			if ok {
				allocMap[key] = int(mv.PercentageAllocation)
			}
		}

		// Compare allocations
		desiredAlloc := feat.Spec.Allocations
		if desiredAlloc == nil {
			desiredAlloc = make(map[string]int)
		}
		for k, desiredPct := range desiredAlloc {
			if allocMap[k] != desiredPct {
				diffs = append(diffs, fmt.Sprintf("allocation for %q mismatch (spec: %d%%, remote: %d%%)", k, desiredPct, allocMap[k]))
			}
		}
		for k, observedPct := range allocMap {
			if _, inSpec := desiredAlloc[k]; !inSpec && observedPct > 0 {
				diffs = append(diffs, fmt.Sprintf("extra remote allocation for %q (%d%%)", k, observedPct))
			}
		}
	} else {
		diffs = append(diffs, "environment feature state missing")
	}

	return diffs, optMap, allocMap
}

func (r *FeatureReconciler) reconcileVariationsInPlace(
	ctx context.Context,
	fsClient flagsmith.Client,
	projectID int,
	featureID int,
	desired []flagsmithv1alpha1.VariationSpec,
	current []flagsmith.MultivariateOption,
) (map[string]int, error) {
	currentByKey := make(map[string]flagsmith.MultivariateOption)
	for _, o := range current {
		currentByKey[o.Key] = o
	}

	desiredKeys := make(map[string]bool)
	resMap := make(map[string]int)

	// 1. Add or Update in place
	for _, d := range desired {
		desiredKeys[d.Key] = true
		ex, exists := currentByKey[d.Key]
		if !exists {
			created, err := fsClient.CreateMultivariateOption(ctx, projectID, featureID, &flagsmith.MultivariateOption{
				Key:                         d.Key,
				Type:                        "unicode",
				StringValue:                 d.Value,
				DefaultPercentageAllocation: 0,
			})
			if err != nil {
				return nil, err
			}
			resMap[d.Key] = created.ID
		} else {
			resMap[d.Key] = ex.ID
			if ex.StringValue != d.Value {
				_, err := fsClient.UpdateMultivariateOption(ctx, projectID, featureID, ex.ID, &flagsmith.MultivariateOption{
					Key:                         d.Key,
					Type:                        "unicode",
					StringValue:                 d.Value,
					DefaultPercentageAllocation: ex.DefaultPercentageAllocation,
				})
				if err != nil {
					return nil, err
				}
			}
		}
	}

	// 2. Delete extraneous options
	for _, c := range current {
		if !desiredKeys[c.Key] {
			if err := fsClient.DeleteMultivariateOption(ctx, projectID, featureID, c.ID); err != nil {
				return nil, err
			}
		}
	}

	return resMap, nil
}

func (r *FeatureReconciler) buildDesiredFeatureState(
	featureID int,
	enabled bool,
	val string,
	allocations map[string]int,
	optMap map[string]int,
	existingState *flagsmith.FeatureState,
) *flagsmith.FeatureState {
	existingOptIDs := make(map[int]int)
	if existingState != nil {
		for _, mv := range existingState.MultivariateFeatureStateValues {
			existingOptIDs[mv.MultivariateFeatureOption] = mv.ID
		}
	}

	var mvVals []flagsmith.MultivariateFeatureStateValue
	for k, pct := range allocations {
		optID, ok := optMap[k]
		if ok {
			mvVals = append(mvVals, flagsmith.MultivariateFeatureStateValue{
				ID:                        existingOptIDs[optID],
				MultivariateFeatureOption: optID,
				PercentageAllocation:      float64(pct),
			})
		}
	}

	return &flagsmith.FeatureState{
		Feature:                        featureID,
		Enabled:                        enabled,
		FeatureStateValue:              val,
		MultivariateFeatureStateValues: mvVals,
	}
}

func (r *FeatureReconciler) handleError(ctx context.Context, feat *flagsmithv1alpha1.Feature, err error) (ctrl.Result, error) {
	if flagsmith.IsLocked(err) {
		feat.Status.LockedByExperiment = true
		r.setCondition(feat, flagsmithv1alpha1.ConditionLockedByExperiment, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonLockedByExperiment, err.Error(), corev1.EventTypeWarning)
		r.setCondition(feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonLockedByExperiment, "Feature is locked by an active experiment", corev1.EventTypeWarning)
		_ = r.updateStatus(ctx, feat)
		return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
	}

	if flagsmith.IsTransient(err) {
		return ctrl.Result{RequeueAfter: transientBackoff}, nil
	}

	// Terminal error: set condition and wait for spec change
	r.setCondition(feat, flagsmithv1alpha1.ConditionReady, metav1.ConditionFalse,
		"TerminalError", err.Error(), corev1.EventTypeWarning)
	_ = r.updateStatus(ctx, feat)
	return ctrl.Result{}, nil
}

func (r *FeatureReconciler) readSecretKey(ctx context.Context, namespace string, ref flagsmithv1alpha1.SecretKeySelector) (string, error) {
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

func (r *FeatureReconciler) newClient(apiURL, apiKey string) (flagsmith.Client, error) {
	if r.ClientFactory != nil {
		return r.ClientFactory(apiURL, apiKey)
	}
	return flagsmith.NewHTTPClient(apiURL, apiKey)
}

func (r *FeatureReconciler) setCondition(
	feat *flagsmithv1alpha1.Feature,
	condType string,
	status metav1.ConditionStatus,
	reason, message string,
	eventType string,
) {
	prior := meta.FindStatusCondition(feat.Status.Conditions, condType)
	if prior == nil || prior.Status != status || prior.Reason != reason {
		if r.Recorder != nil {
			r.Recorder.Event(feat, eventType, reason, message)
		}
	}

	meta.SetStatusCondition(&feat.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: feat.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	})
}

func (r *FeatureReconciler) updateStatus(ctx context.Context, feat *flagsmithv1alpha1.Feature) error {
	feat.Status.ObservedGeneration = feat.Generation
	return r.Status().Update(ctx, feat)
}

func getFeatureStateValueString(st *flagsmith.FeatureState) string {
	if st == nil || st.FeatureStateValue == nil {
		return ""
	}
	switch v := st.FeatureStateValue.(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	default:
		return fmt.Sprintf("%v", v)
	}
}

// checkLocalExperimentLock checks if any Experiment CR in the namespace references this feature and is actively Running.
func (r *FeatureReconciler) checkLocalExperimentLock(ctx context.Context, feat *flagsmithv1alpha1.Feature) bool {
	var expList flagsmithv1alpha1.ExperimentList
	if err := r.List(ctx, &expList, client.InNamespace(feat.Namespace)); err != nil {
		return false
	}
	for _, exp := range expList.Items {
		if exp.Spec.FeatureRef.Name == feat.Name {
			if exp.Status.Phase == flagsmithv1alpha1.PhaseEnded {
				continue
			}
			if exp.Status.Phase == flagsmithv1alpha1.PhaseRunning ||
				exp.Status.Phase == flagsmithv1alpha1.PhaseCollecting ||
				exp.Status.Phase == flagsmithv1alpha1.PhaseConcluded {
				return true
			}
		}
	}
	return false
}

func (r *FeatureReconciler) findFeaturesForExperiment(ctx context.Context, obj client.Object) []reconcile.Request {
	exp, ok := obj.(*flagsmithv1alpha1.Experiment)
	if !ok || exp.Spec.FeatureRef.Name == "" {
		return nil
	}
	return []reconcile.Request{
		{
			NamespacedName: types.NamespacedName{
				Namespace: exp.Namespace,
				Name:      exp.Spec.FeatureRef.Name,
			},
		},
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *FeatureReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&flagsmithv1alpha1.Feature{}).
		Watches(
			&flagsmithv1alpha1.Experiment{},
			handler.EnqueueRequestsFromMapFunc(r.findFeaturesForExperiment),
		).
		Complete(r)
}
