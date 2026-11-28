# In-Cluster Deployment & Verification Smoke Test

This document records the verification of the in-cluster packaging and deployment for `flagsmith-operator` running inside Kubernetes (Kind cluster) against an open-source, self-hosted Flagsmith instance.

---

## 1. Container Image Build

The operator is packaged using a multi-stage Dockerfile:
- **Builder**: `golang:1.23-alpine`, statically compiling with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`.
- **Runtime**: `gcr.io/distroless/static:nonroot` (`USER 65532:65532`).
- **Image Content Size**: **26.6 MB** (ultra-minimal attack surface).

Command:
```bash
make docker-build
```

Verification:
```console
$ docker images flagsmith-operator:latest
REPOSITORY           TAG       IMAGE ID       DISK USAGE   CONTENT SIZE
flagsmith-operator   latest    5204a3962336   90.2MB       26.6MB
```

---

## 2. Security Hardening Configuration

The Deployment manifest (`config/manager/manager.yaml`) enforces production-grade Kubernetes pod security standards:
- **Non-root Execution**: `runAsNonRoot: true`, `runAsUser: 65532`
- **Filesystem Protection**: `readOnlyRootFilesystem: true`
- **Privilege Escalation**: `allowPrivilegeEscalation: false`
- **Linux Capabilities**: `drop: ["ALL"]`
- **Seccomp Profile**: `RuntimeDefault`
- **Probes**: Liveness (`/healthz`) and Readiness (`/readyz`) on port 8081
- **Resource Constraints**: Limits: `cpu: 500m`, `memory: 128Mi`; Requests: `cpu: 10m`, `memory: 64Mi`
- **High Availability**: Leader election enabled via `--leader-elect` with lease lock in `flagsmith-operator-system`.

---

## 3. In-Cluster Installation (`make deploy`)

The operator was deployed into the local Kind cluster:
```console
$ kind load docker-image flagsmith-operator:latest --name flagsmith-cluster
Image: "flagsmith-operator:latest" with ID "sha256:5204a3962336aa57cd2085d06a2701ce3a3ddf4746696f5b6a9ec43304c06fcd" not yet present on node "flagsmith-cluster-control-plane", loading...

$ make deploy
kubectl apply -k config/default
namespace/flagsmith-operator-system created
customresourcedefinition.apiextensions.k8s.io/experiments.flagsmith.operator.dev unchanged
customresourcedefinition.apiextensions.k8s.io/features.flagsmith.operator.dev unchanged
customresourcedefinition.apiextensions.k8s.io/flagsmithconnections.flagsmith.operator.dev unchanged
serviceaccount/flagsmith-operator-controller-manager created
clusterrole.rbac.authorization.k8s.io/flagsmith-operator-manager-role created
clusterrolebinding.rbac.authorization.k8s.io/flagsmith-operator-manager-rolebinding created
deployment.apps/flagsmith-operator-controller-manager created
```

---

## 4. Pod Health & Leader Election Verification

Pod status and probe verification:
```console
$ kubectl -n flagsmith-operator-system get pods,deploy
NAME                                                         READY   STATUS    RESTARTS   AGE
pod/flagsmith-operator-controller-manager-6cc95c4845-j5smx   1/1     Running   0          45s

NAME                                                    READY   UP-TO-DATE   AVAILABLE   AGE
deployment.apps/flagsmith-operator-controller-manager   1/1     1            1           45s
```

Controller Manager Startup Logs:
```console
$ kubectl -n flagsmith-operator-system logs -l control-plane=controller-manager
2026-11-28T15:30:25Z	INFO	setup	starting manager
2026-11-28T15:30:25Z	INFO	starting server	{"name": "health probe", "addr": "[::]:8081"}
I1128 15:30:25.220760       1 leaderelection.go:254] attempting to acquire leader lease flagsmith-operator-system/flagsmith-operator-leader-elect...
I1128 15:30:25.241590       1 leaderelection.go:268] successfully acquired lease flagsmith-operator-system/flagsmith-operator-leader-elect
2026-11-28T15:30:25Z	DEBUG	events	flagsmith-operator-controller-manager became leader	{"type": "Normal", "reason": "LeaderElection"}
2026-11-28T15:30:25Z	INFO	Starting EventSource	{"controller": "flagsmithconnection", ...}
2026-11-28T15:30:25Z	INFO	Starting Controller	{"controller": "flagsmithconnection"}
2026-11-28T15:30:25Z	INFO	Starting Controller	{"controller": "experiment"}
2026-11-28T15:30:25Z	INFO	Starting Controller	{"controller": "feature"}
2026-11-28T15:30:26Z	INFO	Starting workers	{"controller": "experiment", "worker count": 1}
2026-11-28T15:30:26Z	INFO	Starting workers	{"controller": "flagsmithconnection", "worker count": 1}
2026-11-28T15:30:26Z	INFO	Starting workers	{"controller": "feature", "worker count": 1}
```

---

## 5. Live In-Cluster Reconciliation Test

A test `FlagsmithConnection` and `Feature` CR were applied inside the cluster targeting the self-hosted Flagsmith container on the Kind bridge network (`http://172.18.0.3:8000/api/v1/`).

### FlagsmithConnection Status
```yaml
status:
  conditions:
  - lastTransitionTime: "2026-11-28T15:31:06Z"
    message: Flagsmith API is reachable
    reason: ConnectionValid
    status: "True"
    type: Reachable
  - lastTransitionTime: "2026-11-28T15:31:07Z"
    message: Authenticated successfully with Flagsmith
    reason: ConnectionValid
    status: "True"
    type: Authenticated
  projectID: 1
```

### Feature Status
```yaml
status:
  conditions:
  - message: Feature is not locked by an experiment
    reason: InSync
    status: "False"
    type: LockedByExperiment
  - message: Feature is ready and synchronized
    reason: InSync
    status: "True"
    type: Ready
  - message: No drift detected
    reason: InSync
    status: "False"
    type: Drifted
  - message: Feature is in sync with Flagsmith
    reason: InSync
    status: "True"
    type: Synced
  - message: No conflicts
    reason: InSync
    status: "False"
    type: Conflict
  flagsmithID: 118
  lockedByExperiment: false
  observed:
    allocations:
      variant_b: 0
    enabled: true
    value: hello-from-pod
  variationIDs:
    variant_b: 118
```

---

## 6. Single-Manifest Distribution (`dist/install.yaml`)

Generated via `make build-installer`:
```bash
make build-installer
```
Result: `dist/install.yaml` (38,895 bytes) contains all CRDs, Namespace, ServiceAccount, ClusterRole, ClusterRoleBinding, and hardened Controller Manager Deployment. Any Kubernetes user can install the operator with a single command:
```bash
kubectl apply -f https://raw.githubusercontent.com/.../dist/install.yaml
# Or locally:
kubectl apply -f dist/install.yaml
```

---

## 7. Clean Uninstall (`make undeploy`)

Verified teardown of all in-cluster components:
```console
$ make undeploy
kubectl delete -k config/default
namespace "flagsmith-operator-system" deleted
customresourcedefinition.apiextensions.k8s.io "experiments.flagsmith.operator.dev" deleted
customresourcedefinition.apiextensions.k8s.io "features.flagsmith.operator.dev" deleted
customresourcedefinition.apiextensions.k8s.io "flagsmithconnections.flagsmith.operator.dev" deleted
serviceaccount "flagsmith-operator-controller-manager" deleted
clusterrole.rbac.authorization.k8s.io "flagsmith-operator-manager-role" deleted
clusterrolebinding.rbac.authorization.k8s.io "flagsmith-operator-manager-rolebinding" deleted
deployment.apps "flagsmith-operator-controller-manager" deleted
```
