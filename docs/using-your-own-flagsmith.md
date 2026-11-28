# Using Your Own Self-Hosted Flagsmith

This guide explains how to connect `flagsmith-operator` to your existing, self-hosted open-source Flagsmith instance without cloud dependencies, paid tiers, or proprietary tooling.

---

## Prerequisites

Before deploying the operator against your Flagsmith instance, ensure your environment meets these requirements:

1. **Flagsmith Version**: Open-source Flagsmith v2.295.2 or newer (or equivalent container image `docker.flagsmith.com/flagsmith/flagsmith:latest`).
2. **Experimentation Enabled** (Optional, required only for A/B testing):
   If you plan to use `Experiment` custom resources, your Flagsmith instance must be configured with analytics and the asynchronous task processor enabled in its environment:
   ```yaml
   EXPERIMENTATION_ENABLED: 'true'
   USE_POSTGRES_FOR_ANALYTICS: 'true'
   TASK_RUN_METHOD: TASK_PROCESSOR
   ```
   A dedicated `flagsmith_processor` service must be running alongside the API service to process asynchronous analytics ingestion and experiment statistical refreshes.
3. **Database Warehouse**: If using experiments, ensure an analytics warehouse connection (such as Postgres) is configured for your organization in Flagsmith.

---

## Step 1: Obtain Your Admin Master API Key

The operator requires an Admin Master API key (`ser.<secret>`) to interact with the Flagsmith Management API.

1. In the Flagsmith dashboard, navigate to **Settings** > **Master API Keys** (or **Organisation Settings** > **API Keys**).
2. Click **Create Master API Key**.
3. Name the key (e.g., `kubernetes-operator`) and grant it administrative access.
4. Copy the secret key (format: `ser.xxxxxxxx...`).

You will also need:
- The **Project Name** or identifier (e.g., `production` or `demo`).
- The **Environment API Key** for client-side evaluation (found in **Project Settings** > **Environments** > **API Keys**, e.g., `dnPi5EmDp7puTkgJCBQqhd`).

---

## Step 2: Create Kubernetes Secret

Store your Master API Key in a Kubernetes Secret in the same namespace as your CRDs:

```bash
kubectl create secret generic flagsmith-credentials \
  --namespace default \
  --from-literal=apiKey="ser.YOUR_MASTER_API_KEY_HERE"
```

Or via declarative YAML:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: flagsmith-credentials
  namespace: default
type: Opaque
stringData:
  apiKey: "ser.YOUR_MASTER_API_KEY_HERE"
```

---

## Step 3: Configure `FlagsmithConnection`

Declare a `FlagsmithConnection` custom resource pointing to your self-hosted Flagsmith instance:

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: FlagsmithConnection
metadata:
  name: production-connection
  namespace: default
spec:
  apiURL: "http://flagsmith.internal.company.com:8000/api/v1/"
  credentialsSecretRef:
    name: flagsmith-credentials
    key: apiKey
  project: "production"
  environmentKey: "YOUR_ENVIRONMENT_KEY"
```

### In-Cluster DNS vs. External Endpoints
- **Same Kubernetes Cluster**: If Flagsmith runs inside the same Kubernetes cluster, use the Service DNS name:
  `apiURL: "http://flagsmith-service.flagsmith.svc.cluster.local:8000/api/v1/"`
- **External / On-Premise**: Provide the fully qualified internal URL. Ensure the operator pod has network egress to the host and port.
- **Kind / Local Docker**: When using Kind, connect the Flagsmith container to the Kind Docker bridge network:
  `docker network connect kind flagsmith-flagsmith-1`
  and set `apiURL` to `http://flagsmith-flagsmith-1:8000/api/v1/` or `http://host.docker.internal:8000/api/v1/`.

Verify connection health:
```bash
kubectl get flagsmithconnections production-connection
```
Output:
```console
NAME                    REACHABLE   AUTHENTICATED   WAREHOUSE   AGE
production-connection   True        True            True        30s
```

---

## Step 4: Declare Feature Flags

Declare your feature flags and multivariate variations via the `Feature` CRD:

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Feature
metadata:
  name: checkout-experience
  namespace: default
spec:
  connectionRef:
    name: production-connection
  name: checkout_v2
  description: "Checkout redesign A/B rollout"
  enabled: true
  value: "control_flow"
  variations:
    - key: one_click
      value: "one_click_checkout"
  allocations:
    one_click: 0
  managementPolicy: Enforce
  deletionPolicy: Orphan
```

### Key Policy Fields:
- **`managementPolicy: Enforce`**: The operator continuously synchronizes state to Flagsmith and automatically corrects out-of-band drift.
- **`managementPolicy: Observe`**: The operator only inspects and reports remote state without mutating Flagsmith.
- **`deletionPolicy: Orphan`**: If the Kubernetes `Feature` CR is deleted, the remote flag in Flagsmith remains untouched.
- **`deletionPolicy: Delete`**: Deleting the Kubernetes resource deletes the remote feature in Flagsmith.

---

## Step 5: Run A/B Experiments & GitOps Automation

Declare an experiment to measure user conversion and statistically evaluate variants:

```yaml
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Experiment
metadata:
  name: checkout-v2-experiment
  namespace: default
spec:
  connectionRef:
    name: production-connection
  name: checkout_v2_conversion_test
  featureRef:
    name: checkout-experience
  metrics:
    - name: checkout_completed
      type: CONVERSION
  variations:
    - key: control
      allocation: 50
    - key: one_click
      allocation: 50
  baseline: control
  targetConfidence: 0.95
  minSampleSize: 500
  recommendation: Recommend
```

### GitOps Approval Workflow (Human-in-the-Loop)
With `recommendation: Recommend`, the operator never alters the production flag or repository without human sign-off:
1. When statistical significance is reached, the operator sets `.status.recommendedVariation: "one_click"` and `.status.phase: "Completed"`.
2. A human operator reviews the evidence in `kubectl describe experiment checkout-v2-experiment`.
3. To promote, apply the approval annotation:
   ```bash
   kubectl annotate experiment checkout-v2-experiment \
     flagsmith.operator.dev/approved-variant="one_click"
   ```
   *(Safety Note: If an unrecommended variant is approved, the operator rejects the promotion with a safety event and refuses rollout).*

---

## Troubleshooting Common Issues

| Problem | Root Cause | Solution |
| :--- | :--- | :--- |
| **SDK events going to Flagsmith Cloud instead of self-hosted instance** | Client SDK default endpoint points to `https://edge.api.flagsmith.com`. | In client applications (e.g. Python SDK), explicitly set both `api_url` and `events_api_url`:<br>`Flagsmith(environment_key="...", api_url="http://<host>:8000/api/v1/", events_api_url="http://<host>:8000/api/v1/")`. |
| **`WarehouseConnected: False` condition** | Analytics warehouse is unconfigured or Postgres analytics table is missing. | Verify `USE_POSTGRES_FOR_ANALYTICS: 'true'` in compose/environment. Run warehouse bootstrap script or configure organization warehouse in Flagsmith dashboard. |
| **`Feature is locked by an ongoing experiment`** | Flagsmith locks feature allocations during active experimentation. | Do not manually edit allocations while an experiment is `Running`. The operator respects this lock. Stop or complete the experiment first. |
| **Rate limiting on experiment results refresh (`HTTP 429`)** | Flagsmith open-source enforces a refresh throttle (default 4 hours) on `/api/v1/organisations/.../experiments/.../results/refresh/`. | The operator handles 429 by falling back to cached results without failure. For test environments, mock or adjust server-side throttling. |
| **Sample Ratio Mismatch (SRM) detected** | Uneven traffic routing or non-random hashing across identities. | Inspect client traffic generator. Ensure user IDs are evenly distributed and identity hashing is deterministic across variant buckets. |
| **Pod fails with `leases.coordination.k8s.io is forbidden`** | Missing RBAC permissions for leader election. | Apply updated RBAC manifests (`config/rbac/role.yaml` or `dist/install.yaml`) which include get/list/watch/create/update on `coordination.k8s.io/leases`. |
