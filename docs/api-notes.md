# Flagsmith API Notes & Contract Reference

This document records the empirical API contract and verified behavior of Flagsmith discovered against a live self-hosted instance.

## Pinned Versions

- **Flagsmith Platform Version**: `2.295.2` (Image: `docker.flagsmith.com/flagsmith/flagsmith:latest`)
- **Database Engine**: PostgreSQL `15.5-alpine`
- **Django Core**: `5.2.18`
- **Flagsmith Python SDK**: `6.7.0`

---

## Authentication & Headers

| Consumer | Header | Example |
| --- | --- | --- |
| Management API (Operator) | `Authorization: Api-Key <key>` | `Authorization: Api-Key <master-api-key>` |
| SDK Client | `X-Environment-Key: <key>` | `X-Environment-Key: <environment-api-key>` |

Management API keys are Organization Master API Keys created in Flagsmith.

---

## API Endpoints & Request/Response Contracts

### 1. Warehouse Connections

Self-hosted experimentation requires a configured warehouse connection in the target environment.

- **Endpoint**: `GET /api/v1/environments/{environment_api_key}/warehouse-connections/`
- **Behavior**: Returns `[]` if no warehouse is connected.
- **Warehouse Type Enum**: `flagsmith`, `postgres`, `snowflake`, `clickhouse`, `databricks`.
- **Status Enum**: `created`, `pending_connection`, `connected`, `errored`.
- **Self-Hosted Local Config**: When `EXPERIMENTATION_ENABLED=true` in docker-compose, local events are stored in the Flagsmith PostgreSQL database using:
  ```json
  {
    "warehouse_type": "postgres",
    "name": "Local Postgres Warehouse",
    "config": {
      "source": "flagsmith_database"
    }
  }
  ```

### 2. Feature Flags & Multivariate Variations

#### Create Feature
- **Endpoint**: `POST /api/v1/projects/{project_id}/features/`
- **Payload**:
  ```json
  {
    "name": "checkout_button",
    "type": "MULTIVARIATE",
    "initial_value": "blue",
    "default_enabled": true,
    "description": "Checkout button colour"
  }
  ```
- **Feature Type Enum**: `STANDARD`, `MULTIVARIATE`.

#### Add Keyed Multivariate Variation
- **Endpoint**: `POST /api/v1/projects/{project_id}/features/{feature_id}/mv-options/`
- **Payload**:
  ```json
  {
    "type": "unicode",
    "string_value": "green",
    "key": "green",
    "default_percentage_allocation": 0,
    "feature": 1
  }
  ```
- **Type Enum**: `int`, `unicode`, `bool` (string values use `unicode`).
- **Key Requirement**: Every variation used in an experiment must have a unique, non-empty `key` matching `^[-a-zA-Z0-9_]+$`.

#### Feature Environment States & Allocations
- **Lookup**: `GET /api/v1/environments/{environment_api_key}/featurestates/?feature={feature_id}`
- **Update**: `PUT /api/v1/environments/{environment_api_key}/featurestates/{id}/`
- **Multivariate Allocations Payload**:
  ```json
  {
    "feature": 1,
    "enabled": true,
    "multivariate_feature_state_values": [
      {
        "multivariate_feature_option": 1,
        "percentage_allocation": 100.0
      }
    ]
  }
  ```

---

### 3. Experiment Metrics

- **List / Search**: `GET /api/v1/environments/{environment_api_key}/experiment-metrics/?q={name}`
- **Create**: `POST /api/v1/environments/{environment_api_key}/experiment-metrics/`
- **Payload**:
  ```json
  {
    "name": "checkout_completed",
    "aggregation": "occurrence",
    "direction": "up",
    "definition": {
      "version": 1,
      "event": "checkout_completed"
    }
  }
  ```
- **Aggregation Enum**:
  - `occurrence`: event happened at least once per identity
  - `count`: total count of event occurrences
  - `sum`: sum of event numeric values
  - `mean`: average of event numeric values
- **Direction Enum**:
  - `up`: Higher is better
  - `down`: Lower is better
  - `informational`: Informational only

---

### 4. Experiments Lifecycle

#### Create Experiment (Draft)
- **Endpoint**: `POST /api/v1/environments/{environment_api_key}/experiments/`
- **Status on creation**: `created`
- **Payload**:
  ```json
  {
    "feature": 1,
    "name": "checkout-button-test",
    "hypothesis": "A green button lifts completed checkouts by at least 15%",
    "metrics": [
      {
        "metric": 1,
        "expected_direction": "increase"
      }
    ],
    "experiment_rollout": {
      "enabled": true,
      "rollout_percentage": 100,
      "feature_state_value": {
        "type": "string",
        "value": "blue"
      },
      "multivariate_feature_state_values": [
        {
          "multivariate_feature_option": 1,
          "percentage_allocation": 50
        }
      ]
    }
  }
  ```
- **Expected Direction Enum**: `increase`, `decrease`, `not_increase`, `not_decrease`.
- **Note**: Inside `feature_state_value`, `type` is `"string"` (not `"unicode"`).

#### Start Experiment
- **Endpoint**: `POST /api/v1/environments/{environment_api_key}/experiments/{id}/start/`
- **Status after start**: `running`
- **Locking rule**: Once started, the feature's variation configuration is locked in Flagsmith; only rollout percentage can be modified while running.

#### Edit Rollout Percentage While Running
- **Endpoint**: `PATCH /api/v1/environments/{environment_api_key}/experiments/{id}/rollout/`
- **Payload**: `{"rollout_percentage": 75}`

#### Refresh Results
- **Endpoint**: `POST /api/v1/environments/{environment_api_key}/experiments/{id}/results/refresh/`
- **Response**: HTTP 202 Accepted.
- **Rate Limit**: Refreshes at most once every 5 minutes (`0:05:00`).

#### Read Results
- **Endpoint**: `GET /api/v1/environments/{environment_api_key}/experiments/{id}/results/`
- **Structure**:
  ```json
  {
    "results": {
      "as_of": "2026-11-26T13:26:30Z",
      "last_error_at": null,
      "refresh_requested_at": "2026-11-26T13:26:27Z",
      "is_final": false,
      "payload": {
        "srm_p_value": null,
        "metrics": [
          {
            "metric_id": 1,
            "variants": {
              "control": { "n": 57, "sum": 0.0, "sum_squares": 0.0 },
              "green": { "n": 30, "sum": 0.0, "sum_squares": 0.0 }
            },
            "inference": {
              "green": {
                "lift": 0.41,
                "ci_low": 0.12,
                "ci_high": 0.68,
                "chance_to_win": 0.97
              }
            }
          }
        ],
        "exposures_timeseries": {
          "points": [
            {
              "bucket": "2026-11-26T13:00:00+00:00",
              "new_identities": { "control": 57, "green": 30 }
            }
          ],
          "granularity": "hour"
        }
      }
    }
  }
  ```

#### Decision Thresholds
- Minimum identities per variant before statistical inference: `50`
- Minimum conversions per variant for occurrence metrics: `5`
- Minimum total identities for Sample Ratio Mismatch (SRM) check: `100`

#### Complete / End Experiment (Promotion)
- **Endpoint**: `POST /api/v1/environments/{environment_api_key}/experiments/{id}/complete/`
- **Payload**:
  ```json
  {
    "rollout_decision": "variant",
    "rollout_variant": 1
  }
  ```
- **Rollout Decision Enum**: `control`, `variant`, `disable`.
- **Behavior**: Flagsmith terminates the experiment (status `completed`), unlocks the feature, and automatically updates the environment feature state to give 100% allocation to the chosen variant. Ended experiments cannot be restarted.

---

## SDK Traffic Ingestion

- **Events Endpoint**: `POST /api/v1/events/` (with header `X-Environment-Key`)
- **Python SDK Configuration**:
  ```python
  from flagsmith import Flagsmith
  from flagsmith.analytics import EventProcessorConfig

  client = Flagsmith(
      environment_key=env_key,
      api_url="http://localhost:8000/api/v1/",
      enable_events=True,
      event_processor_config=EventProcessorConfig(
          events_api_url="http://localhost:8000/api/",
          max_buffer_items=1000,
          flush_interval_seconds=1.0,
      )
  )

  # Exposure
  flag = client.get_experiment_flag("checkout_button", user_id)
  variant = flag.value

  # Conversion
  client.track_event("checkout_completed", identifier=user_id)
  client.flush_events()
  ```

---

## Phase 2 Empirical Findings

1. **In-Place Multivariate Option Updates**:
   - `PUT /api/v1/projects/{project_id}/features/{feature_id}/mv-options/{option_id}/` updates an option in place without wiping or re-creating its ID.
   - Deleting an option: `DELETE /api/v1/projects/{project_id}/features/{feature_id}/mv-options/{option_id}/`.
   - The operator updates options in place by key and never executes replace-all, protecting existing environment allocations.

2. **Active Experiment Discovery & Lock Signal**:
   - Endpoint: `GET /api/v1/environments/{environment_api_key}/experiments/`
   - Active lock state: an experiment with `status == "running"` targeting the feature ID.
   - Conflicting write rejection: attempting to modify multivariate options or environment allocations on a feature with an active experiment returns HTTP 400 (`ClassLocked`).
   - Deletion safety: Flagsmith allows cascading delete of a feature even with a running experiment; the operator actively enforces `DeleteRefusedWhileLocked` to prevent accidental destruction of running experiments.

---

## Phase 4 Empirical Findings

1. **End Experiment (Completion) Contract**:
   - Endpoint: `POST /api/v1/environments/{environment_api_key}/experiments/{id}/complete/`
   - Payload:
     ```json
     {
       "rollout_decision": "variant",
       "rollout_variant": <variant_id>
     }
     ```
   - Behavior: Flagsmith changes status to `completed`, unlocks the feature, and automatically updates the environment feature state to give 100% allocation to the chosen variant. Results become permanently frozen.
   - Idempotency: Calling complete on an already completed experiment returns HTTP 400 with `detail: "Experiment is not in 'running' state"`. The operator client detects this and treats it idempotently as success.

2. **Winner-Rollout Mechanism**:
   - Setting `spec.allocations = {<winner>: 100}` on the Feature CR updates Flagsmith multivariate feature state values to 100% allocation for that variant.
   - When verified against the SDK identity endpoint (`GET /api/v1/identities/?identifier=<id>`), 100% (200/200) of identities evaluate to the winning variation with reason `SPLIT; weight=100.0`.
   - Feature State Update Requirement: When updating multivariate feature state values via `PUT /environments/{key}/featurestates/{id}/`, existing `id` values of each `multivariate_feature_state_value` must be preserved to update in place rather than attempting duplicate creations.

3. **Event Ingestion Schema for Live Experimentation**:
   - Endpoint: `POST /api/v1/events/` with header `X-Environment-Key: <key>`.
   - Payload must be wrapped in a root object: `{"events": [ ... ]}`.
   - Event schema:
     ```json
     {
       "event": "$flag_exposure",
       "feature_name": "checkout_button",
       "identifier": "user_123",
       "value": "green",
       "timestamp": 1732700000000
     }
     ```
   - Timestamp must be in millisecond precision and must be $\ge$ `experiment.started_at` and within the last 10 days for Django's `compute_experiment_results` task to include it.

4. **GitOps Caveat & Recommend Mode**:
   - In GitOps setups (Argo CD or Flux with self-healing enabled), mutating `Feature.spec.allocations` directly on the cluster causes GitOps controllers to detect drift against the Git repository and revert the change back to the original spec.
   - For GitOps environments, `spec.promotion.mode: Recommend` generates `status.promotion.suggestedPatch` (a YAML snippet of the winning allocation) without mutating `Feature.spec`, enabling automated pull request generation (e.g. via Renovate or GitOps bot) or manual Git commit approval.
   - Pre-set approval annotation (`flagsmith.operator.dev/approve-rollout: <winner>`) is supported: if set in advance of experiment conclusion, promotion executes immediately upon statistically significant conclusion if and only if the specified winner matches the actual statistical winner.



