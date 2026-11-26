# Phase 1 Smoke Test & Live Verification

## Overview
This document records the verification of the `FlagsmithConnection` controller against the local Flagsmith v2.295.2 instance running via Docker Compose.

## Test Environment
- **Flagsmith Version**: v2.295.2 (pinned at `docker.flagsmith.com/flagsmith/flagsmith:latest`)
- **API URL**: `http://localhost:8000/api/v1/`
- **Postgres Database**: PostgreSQL 15.5
- **Experimentation Engine**: Enabled (`EXPERIMENTATION_ENABLED=true`)
- **Target Project**: `demo` (Project ID: 1)
- **Warehouse**: PostgreSQL (`flagsmith_database`)

## Test Executed
Test target: `TestFlagsmithConnection_RealInstanceSmoke` in `internal/controller/flagsmithconnection_real_test.go`.

### Execution Output
```
=== RUN   TestFlagsmithConnection_RealInstanceSmoke
    flagsmithconnection_real_test.go:118: SUCCESS: Real Flagsmith smoke passed! ProjectID: 1, Conditions: Reachable=True, Authenticated=True, WarehouseConnected=True
--- PASS: TestFlagsmithConnection_RealInstanceSmoke (1.45s)
PASS
ok  	github.com/neelshet/flagsmith-operator/internal/controller	5.369s
```

## Verified Behaviors
1. **Reachability Check**:
   - Controller connects to `http://localhost:8000/health/liveness/` and gets HTTP 200 `{"status": "ok"}`.
   - Condition `Reachable` set to `True` (Reason: `ConnectionValid`).
2. **Authentication Check**:
   - Controller queries `GET /api/v1/projects/` with `Authorization: Api-Key <master_key>`.
   - Condition `Authenticated` set to `True` (Reason: `ConnectionValid`).
3. **Project Resolution**:
   - Named project `"demo"` resolved dynamically to numeric `ProjectID: 1`.
   - `status.projectID` set to `1`.
4. **Warehouse Verification**:
   - Controller queries `GET /api/v1/environments/{key}/warehouse-connections/`.
   - Discovers active postgres warehouse connection.
   - Condition `WarehouseConnected` set to `True` (Reason: `WarehouseConnected`).
5. **Secret Protection**:
   - Secret read dynamically on every reconcile cycle; never cached in memory or struct.
   - No secret value emitted in condition status, message, reason, or Kubernetes events.
   - Proved by `TestFlagsmithConnectionReconciler_SecretNeverLeaked`.
6. **Event Transitions**:
   - Events emitted only on status/reason change; duplicate reconciles produce zero redundant events.
   - Proved by `TestFlagsmithConnectionReconciler_RecoveryAndEventTransitions`.
