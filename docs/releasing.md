# Release Process

This guide describes the release process and maintainer checklist for publishing new versions of `flagsmith-operator`.

---

## 1. Versioning Scheme

`flagsmith-operator` adheres to [Semantic Versioning 2.0.0](https://semver.org/):
- **Major (`vX.0.0`)**: Breaking CRD schema changes or breaking changes to operator promotion semantics.
- **Minor (`v0.X.0`)**: New features, support for new Flagsmith capabilities, or backwards-compatible CRD additions.
- **Patch (`v0.0.X`)**: Bug fixes, security patches, performance enhancements, and dependency updates.

---

## 2. Pre-Release Checklist

Before tagging a release, run all verification targets locally:

```bash
# 1. Ensure working tree is clean
git status

# 2. Run Go and Python unit tests
make test
make app-test

# 3. Regenerate CRDs and RBAC manifests
make manifests

# 4. Generate the consolidated installation manifest
make build-installer

# 5. Verify git diff is clean (manifests match code)
git diff --exit-code config/ dist/
```

---

## 3. Cutting a Release

Releases are published automatically via GitHub Actions whenever a semantic version tag is pushed.

### Step 1: Create and Push Tag
```bash
# Example for v1.0.0
git tag -a v1.0.0 -m "Release v1.0.0: Production-ready Flagsmith Kubernetes Operator"
git push origin v1.0.0
```

### Step 2: Automated Pipeline Execution
The [`.github/workflows/release.yml`](../.github/workflows/release.yml) workflow will:
1. Run the test suite.
2. Build the multi-stage distroless container image.
3. Push images to GitHub Container Registry (`ghcr.io/<org>/flagsmith-operator:v1.0.0` and `:latest`).
4. Generate `dist/install.yaml` with the tagged image reference.
5. Create a GitHub Release with auto-generated release notes and attach `dist/install.yaml` as a downloadable asset.

---

## 4. Post-Release Verification

Verify that external users can install the newly published release:

```bash
# Test remote installation from release asset URL:
kubectl apply -f https://github.com/<org>/flagsmith-operator/releases/download/v1.0.0/install.yaml

# Verify controller deployment status:
kubectl -n flagsmith-operator-system rollout status deployment flagsmith-operator-controller-manager
```

---

## 5. Rollback Procedure

If a critical issue is identified after release:
1. Mark the GitHub Release as a Pre-release or draft, or publish a hotfix patch (e.g., `v1.0.1`).
2. Advise users to revert to the previous stable release manifest:
   ```bash
   kubectl apply -f https://github.com/<org>/flagsmith-operator/releases/download/v0.9.0/install.yaml
   ```
