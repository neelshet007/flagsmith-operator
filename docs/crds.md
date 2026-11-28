# Custom Resource Definition (CRD) Reference

The `flagsmith-operator` manages feature flags, multivariate rollouts, and statistical A/B experiments via three declarative Kubernetes Custom Resources in the `flagsmith.operator.dev/v1alpha1` API group:

1. [FlagsmithConnection](#1-flagsmithconnection)
2. [Feature](#2-feature)
3. [Experiment](#3-experiment)

---

## 1. FlagsmithConnection

The `FlagsmithConnection` resource establishes and validates connectivity between your Kubernetes cluster and a self-hosted Flagsmith instance.

### Group & Version
- **Group**: `flagsmith.operator.dev`
- **Version**: `v1alpha1`
- **Kind**: `FlagsmithConnection`
- **Scope**: `Namespaced`

### Specification (`spec`)

| Field | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `apiURL` | `string` | **Yes** | Base URL of the Flagsmith API (e.g., `http://flagsmith.internal:8000/api/v1/`). |
| `credentialsSecretRef` | `SecretKeyRef` | **Yes** | Reference to a Kubernetes Secret containing the Admin Master API key. |
| `credentialsSecretRef.name` | `string` | **Yes** | Secret name in the same namespace. |
| `credentialsSecretRef.key` | `string` | **Yes** | Key within the Secret holding the token (default: `apiKey`). |
| `project` | `string` | **Yes** | Project name or numerical ID in Flagsmith. |
| `environmentKey` | `string` | **Yes** | Environment API key used for client-side feature flag evaluation. |

### Status (`status`)

| Field | Type | Description |
| :--- | :--- | :--- |
| `projectID` | `integer` | Discovered numerical ID of the Flagsmith project. |
| `conditions` | `[]Condition` | Lifecycle conditions: `Reachable`, `Authenticated`, `WarehouseConnected`. |

### Example Manifest

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: FlagsmithConnection
metadata:
  name: demo-connection
  namespace: default
spec:
  apiURL: "http://flagsmith-service.flagsmith.svc.cluster.local:8000/api/v1/"
  credentialsSecretRef:
    name: flagsmith-credentials
    key: apiKey
  project: "demo"
  environmentKey: "dnPi5EmDp7puTkgJCBQqhd"
```

---

## 2. Feature

The `Feature` resource declaratively manages a feature flag, its remote config value, multivariate variations, and traffic percentage allocations.

### Specification (`spec`)

| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `connectionRef` | `LocalObjectReference` | **Required** | Reference to the `FlagsmithConnection` in the same namespace. |
| `name` | `string` | **Required** | Unique feature flag name in Flagsmith (snake_case recommended). |
| `description` | `string` | `""` | Human-readable description of the flag. |
| `enabled` | `boolean` | `false` | Whether the flag is enabled in the target environment. |
| `value` | `string` | `""` | Default value / control value for the feature. |
| `variations` | `[]Variation` | `[]` | List of multivariate variations (`key` and `value`). |
| `allocations` | `map[string]int` | `{}` | Traffic allocation percentages per variation key (sum <= 100). |
| `managementPolicy` | `string` | `Enforce` | `Enforce` (actively auto-reconcile drift) or `Observe` (read-only audit). |
| `deletionPolicy` | `string` | `Orphan` | `Orphan` (preserve flag on CR deletion) or `Delete` (delete remote flag). |

### Status (`status`)

| Field | Type | Description |
| :--- | :--- | :--- |
| `flagsmithID` | `integer` | Numerical ID of the feature flag in Flagsmith. |
| `variationIDs` | `map[string]int` | Numerical IDs for each configured multivariate option in Flagsmith. |
| `observed` | `FeatureState` | Actual observed state in Flagsmith (`enabled`, `value`, `allocations`). |
| `lockedByExperiment` | `boolean` | True if an active experiment locks allocations on Flagsmith. |
| `conditions` | `[]Condition` | Conditions: `Ready`, `Synced`, `Drifted`, `Conflict`, `LockedByExperiment`. |

### Example Manifest

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Feature
metadata:
  name: landing-headline
  namespace: default
spec:
  connectionRef:
    name: demo-connection
  name: landing_headline
  description: "Headline test for landing page"
  enabled: true
  value: "Ship Features Safely with GitOps"
  variations:
    - key: benefit
      value: "Eliminate Fear & Ship 10x Faster"
  allocations:
    benefit: 0
  managementPolicy: Enforce
  deletionPolicy: Orphan
```

---

## 3. Experiment

The `Experiment` resource configures, runs, and statistically evaluates A/B tests against a managed `Feature` flag.

### Specification (`spec`)

| Field | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `connectionRef` | `LocalObjectReference` | **Required** | Reference to the `FlagsmithConnection`. |
| `name` | `string` | **Required** | Experiment name in Flagsmith. |
| `featureRef` | `LocalObjectReference` | **Required** | Reference to the managed `Feature` CR. |
| `metrics` | `[]Metric` | **Required** | Metrics to track (`name`, `type: CONVERSION`). |
| `variations` | `[]ExperimentVariation` | **Required** | Variations and initial traffic splits (`key`, `allocation`). |
| `baseline` | `string` | **Required** | Key of the control / baseline variation. |
| `targetConfidence` | `float` | `0.95` | Statistical confidence threshold (e.g., 0.95 for 95% confidence). |
| `minSampleSize` | `integer` | `100` | Minimum participants per variant before declaring significance. |
| `durationDays` | `integer` | `14` | Planned duration of the experiment in days. |
| `recommendation` | `string` | `Recommend` | `Recommend` (gated via GitOps / annotations) or `AutoPromote`. |

### Annotations for Promotion
- `flagsmith.operator.dev/approved-variant`: When set on an experiment in `Recommend` mode, promotes the specified variant to 100% rollout.

### Status (`status`)

| Field | Type | Description |
| :--- | :--- | :--- |
| `phase` | `string` | `Pending`, `Running`, `Completed`, `Cancelled`. |
| `flagsmithID` | `integer` | Numerical experiment ID in Flagsmith. |
| `startTime` | `string` | RFC3339 timestamp when experiment started. |
| `endTime` | `string` | RFC3339 timestamp when experiment concluded. |
| `results` | `ExperimentResults` | Conversion numbers, sample sizes, credible intervals, win probabilities. |
| `recommendedVariation` | `string` | Winning variant key recommended by statistical engine. |
| `promotionStatus` | `string` | `PendingApproval`, `Promoted`, `Rejected`. |
| `conditions` | `[]Condition` | Conditions: `Ready`, `Running`, `Significant`, `SRMDetected`, `WinnerFound`. |

### Example Manifest

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Experiment
metadata:
  name: landing-headline-ab
  namespace: default
spec:
  connectionRef:
    name: demo-connection
  name: landing_headline_ab_test
  featureRef:
    name: landing-headline
  metrics:
    - name: clicked_cta
      type: CONVERSION
  variations:
    - key: control
      allocation: 50
    - key: benefit
      allocation: 50
  baseline: control
  targetConfidence: 0.95
  minSampleSize: 300
  recommendation: Recommend
```
