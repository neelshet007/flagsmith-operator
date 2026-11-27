package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ExperimentDesiredState defines the user's intent for the experiment lifecycle.
// +kubebuilder:validation:Enum=Draft;Running;Ended
type ExperimentDesiredState string

const (
	DesiredStateDraft   ExperimentDesiredState = "Draft"
	DesiredStateRunning ExperimentDesiredState = "Running"
	DesiredStateEnded   ExperimentDesiredState = "Ended"
)

// MetricAggregation defines how event occurrences are aggregated in Flagsmith.
// +kubebuilder:validation:Enum=occurrence;count;sum;mean
type MetricAggregation string

const (
	AggregationOccurrence MetricAggregation = "occurrence"
	AggregationCount      MetricAggregation = "count"
	AggregationSum        MetricAggregation = "sum"
	AggregationMean       MetricAggregation = "mean"
)

// MetricDirection defines whether an increase or decrease is positive in Flagsmith.
// +kubebuilder:validation:Enum=up;down;informational
type MetricDirection string

const (
	DirectionUp            MetricDirection = "up"
	DirectionDown          MetricDirection = "down"
	DirectionInformational MetricDirection = "informational"
)

// MetricExpectedDirection defines the hypothesis direction.
// +kubebuilder:validation:Enum=increase;decrease;not_increase;not_decrease
type MetricExpectedDirection string

const (
	ExpectedDirectionIncrease    MetricExpectedDirection = "increase"
	ExpectedDirectionDecrease    MetricExpectedDirection = "decrease"
	ExpectedDirectionNotIncrease MetricExpectedDirection = "not_increase"
	ExpectedDirectionNotDecrease MetricExpectedDirection = "not_decrease"
)

// PromotionMode defines the operator's automation mode upon concluding an experiment.
// +kubebuilder:validation:Enum=Recommend;Promote
type PromotionMode string

const (
	PromotionModeRecommend PromotionMode = "Recommend"
	PromotionModePromote   PromotionMode = "Promote"
)

// ExperimentMetricSpec defines a metric measured during the experiment.
type ExperimentMetricSpec struct {
	// Name is the human-readable identifier for the metric.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Aggregation defines the metric calculation method.
	// +kubebuilder:validation:Required
	Aggregation MetricAggregation `json:"aggregation"`

	// Event is the case-sensitive event name sent by SDK client.track_event(). Immutable once Running.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Event string `json:"event"`

	// Direction indicates whether higher is better (up) or lower is better (down).
	// +kubebuilder:default=up
	// +optional
	Direction MetricDirection `json:"direction,omitempty"`

	// ExpectedDirection defines the experiment hypothesis for this metric.
	// +kubebuilder:default=increase
	// +optional
	ExpectedDirection MetricExpectedDirection `json:"expectedDirection,omitempty"`
}

// PromotionSpec configures automatic decision rules and promotion behavior.
type PromotionSpec struct {
	// Mode determines whether the operator only recommends or automatically promotes.
	// +kubebuilder:default=Recommend
	// +optional
	Mode PromotionMode `json:"mode,omitempty"`

	// WinProbabilityThreshold is the minimum win probability required to declare a winner (e.g. "0.95").
	// +kubebuilder:default="0.95"
	// +optional
	WinProbabilityThreshold string `json:"winProbabilityThreshold,omitempty"`

	// MinExposuresPerVariation is the minimum identities enrolled per variation before concluding.
	// +kubebuilder:default=100
	// +optional
	MinExposuresPerVariation int `json:"minExposuresPerVariation,omitempty"`
}

// ExperimentSpec defines the desired state of Experiment.
// +kubebuilder:validation:XValidation:rule="oldSelf.desiredState == 'Draft' ? true : (oldSelf.desiredState == 'Running' ? self.desiredState != 'Draft' : self.desiredState == 'Ended')",message="desiredState may only move Draft -> Running -> Ended"
// +kubebuilder:validation:XValidation:rule="oldSelf.desiredState != 'Running' || self.featureRef == oldSelf.featureRef",message="featureRef is immutable once Running"
// +kubebuilder:validation:XValidation:rule="self.split.values().sum() <= 100",message="split percentage allocations sum must not exceed 100"
type ExperimentSpec struct {
	// ConnectionRef references the FlagsmithConnection resource.
	// +kubebuilder:validation:Required
	ConnectionRef corev1.LocalObjectReference `json:"connectionRef"`

	// FeatureRef references the Feature resource in the same namespace.
	// +kubebuilder:validation:Required
	FeatureRef corev1.LocalObjectReference `json:"featureRef"`

	// Hypothesis describes the expected business outcome of this experiment.
	// +optional
	Hypothesis string `json:"hypothesis,omitempty"`

	// RolloutPercentage is the share of users entering the experiment (1-100). Editable while Running.
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	RolloutPercentage int `json:"rolloutPercentage,omitempty"`

	// Split maps variation keys to percentage shares. Control arm gets the remainder (100 - sum).
	// +kubebuilder:validation:Required
	Split map[string]int `json:"split"`

	// Metrics defines the metrics tracked. The first metric is the primary metric.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Metrics []ExperimentMetricSpec `json:"metrics"`

	// DesiredState controls the experiment lifecycle. Transitions one-way: Draft -> Running -> Ended.
	// +kubebuilder:default=Draft
	// +optional
	DesiredState ExperimentDesiredState `json:"desiredState,omitempty"`

	// ResultsRefreshInterval controls how often results are refreshed from Flagsmith (minimum 5m).
	// +kubebuilder:default="5m30s"
	// +optional
	ResultsRefreshInterval *metav1.Duration `json:"resultsRefreshInterval,omitempty"`

	// Promotion configures statistical evaluation thresholds and promotion mode.
	// +optional
	Promotion PromotionSpec `json:"promotion,omitempty"`
}

// ExperimentPhase defines the derived operational phase of an experiment.
// +kubebuilder:validation:Enum=Pending;Provisioned;Running;Collecting;Concluded;Ended;Failed
type ExperimentPhase string

const (
	PhasePending     ExperimentPhase = "Pending"
	PhaseProvisioned ExperimentPhase = "Provisioned"
	PhaseRunning     ExperimentPhase = "Running"
	PhaseCollecting  ExperimentPhase = "Collecting"
	PhaseConcluded   ExperimentPhase = "Concluded"
	PhaseEnded       ExperimentPhase = "Ended"
	PhaseFailed      ExperimentPhase = "Failed"
)

// Condition types for Experiment.
const (
	ConditionProvisioned             = "Provisioned"
	ConditionResultsFresh            = "ResultsFresh"
	ConditionSampleRatioMismatch     = "SampleRatioMismatch"
	ConditionConclusive              = "Conclusive"
	ConditionPromotionApproved       = "PromotionApproved"
	ConditionPromotionBlocked        = "PromotionBlocked"
	ConditionRolloutChangeNotApplied = "RolloutChangeNotApplied"
)

// Reasons for PromotionBlocked condition.
const (
	ReasonNoApproval              = "NoApproval"
	ReasonApprovalMismatch        = "ApprovalMismatch"
	ReasonNotConcluded            = "NotConcluded"
	ReasonSampleRatioMismatch     = "SampleRatioMismatch"
	ReasonStaleResults            = "StaleResults"
	ReasonBelowMinExposures       = "BelowMinExposures"
	ReasonFeatureNotEnforce       = "FeatureNotEnforce"
	ReasonFeatureNotFound         = "FeatureNotFound"
	ReasonModeRecommend           = "ModeRecommend"
	ReasonFeatureVariationMissing = "FeatureVariationMissing"
	ReasonPromoted                = "Promoted"
)

// AnnotationApproveRollout is the annotation required to approve promotion of a winning variation.
const AnnotationApproveRollout = "flagsmith.operator.dev/approve-rollout"

// PromotionStep tracks progress of the crash-safe promotion state machine.
// +kubebuilder:validation:Enum=Approved;Ending;Ended;FeaturePatched;Done
type PromotionStep string

const (
	PromotionStepApproved       PromotionStep = "Approved"
	PromotionStepEnding         PromotionStep = "Ending"
	PromotionStepEnded          PromotionStep = "Ended"
	PromotionStepFeaturePatched PromotionStep = "FeaturePatched"
	PromotionStepDone           PromotionStep = "Done"
)

// VariationResultSummary records statistical observations for a specific variant.
type VariationResultSummary struct {
	// Key is the variation key (or "control").
	Key string `json:"key"`

	// Exposures is the total number of enrolled identities observed for this arm.
	Exposures int `json:"exposures"`

	// Value is the measured conversion rate or mean metric value.
	Value float64 `json:"value"`

	// Delta is the relative lift compared to control.
	// +optional
	Delta float64 `json:"delta,omitempty"`

	// CILow is the lower bound of the credible interval.
	// +optional
	CILow float64 `json:"ciLow,omitempty"`

	// CIHigh is the upper bound of the credible interval.
	// +optional
	CIHigh float64 `json:"ciHigh,omitempty"`

	// WinProbability is the posterior probability that this arm beats control (0.0 - 1.0).
	// +optional
	WinProbability float64 `json:"winProbability,omitempty"`
}

// ExperimentResultsSummary maps statistical results from Flagsmith.
type ExperimentResultsSummary struct {
	// AsOf is the timestamp of the latest results computation in Flagsmith.
	// +optional
	AsOf string `json:"asOf,omitempty"`

	// UsersEnrolled is the total unique identities exposed to this experiment.
	// +optional
	UsersEnrolled int `json:"usersEnrolled,omitempty"`

	// WinningVariation is the variation key currently leading or declared winner.
	// +optional
	WinningVariation string `json:"winningVariation,omitempty"`

	// WinProbability is the primary winning probability.
	// +optional
	WinProbability float64 `json:"winProbability,omitempty"`

	// Lift is the relative improvement over control for the winning variation.
	// +optional
	Lift float64 `json:"lift,omitempty"`

	// SRMWarning indicates if a Sample Ratio Mismatch was detected.
	// +optional
	SRMWarning bool `json:"srmWarning,omitempty"`

	// Variations breaks down stats per arm.
	// +optional
	Variations []VariationResultSummary `json:"variations,omitempty"`
}

// PromotionStatus records the promotion outcome.
type PromotionStatus struct {
	// Step tracks progress through the promotion state machine: Approved, Ending, Ended, FeaturePatched, Done.
	// +optional
	Step PromotionStep `json:"step,omitempty"`

	// Winner is the variation key promoted or recommended.
	// +optional
	Winner string `json:"winner,omitempty"`

	// EndedAt records when the experiment was completed in Flagsmith.
	// +optional
	EndedAt *metav1.Time `json:"endedAt,omitempty"`

	// PatchedAt records when the Feature CR spec.allocations was patched to 100% winner.
	// +optional
	PatchedAt *metav1.Time `json:"patchedAt,omitempty"`

	// At is the timestamp when promotion was completed.
	// +optional
	At *metav1.Time `json:"at,omitempty"`

	// Recommended is the variation key recommended for rollout in Recommend mode.
	// +optional
	Recommended string `json:"recommended,omitempty"`

	// SuggestedPatch is a ready-to-apply YAML snippet for GitOps users to patch the Feature CR.
	// +optional
	SuggestedPatch string `json:"suggestedPatch,omitempty"`
}

// ExperimentStatus defines the observed state of Experiment.
type ExperimentStatus struct {
	// Phase is the derived operational phase of the experiment.
	// +kubebuilder:default=Pending
	// +optional
	Phase ExperimentPhase `json:"phase,omitempty"`

	// FlagsmithExperimentID is the numeric ID of the experiment in Flagsmith.
	// +optional
	FlagsmithExperimentID int `json:"flagsmithExperimentID,omitempty"`

	// MetricIDs maps metric names to their numeric Flagsmith metric IDs.
	// +optional
	MetricIDs map[string]int `json:"metricIDs,omitempty"`

	// Results contains the latest statistical results parsed from Flagsmith.
	// +optional
	Results *ExperimentResultsSummary `json:"results,omitempty"`

	// Promotion records the promotion or recommendation decision.
	// +optional
	Promotion PromotionStatus `json:"promotion,omitempty"`

	// Conditions represent observations of the experiment state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="STATE",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="WINNER",type="string",JSONPath=".status.results.winningVariation"
// +kubebuilder:printcolumn:name="P(WIN)",type="number",JSONPath=".status.results.winProbability"
// +kubebuilder:printcolumn:name="LIFT",type="number",JSONPath=".status.results.lift"
// +kubebuilder:printcolumn:name="ENROLLED",type="integer",JSONPath=".status.results.usersEnrolled"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"

// Experiment is the Schema for the experiments API.
type Experiment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ExperimentSpec   `json:"spec,omitempty"`
	Status ExperimentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ExperimentList contains a list of Experiment.
type ExperimentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Experiment `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Experiment{}, &ExperimentList{})
}
