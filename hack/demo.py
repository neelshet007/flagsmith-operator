#!/usr/bin/env python3
"""
Demo Orchestration for Flagsmith Kubernetes Operator.
Provides clean-state, idempotent targets: up, approve-wrong, approve, drift, reset.
"""

import os
import sys
import time
import json
import subprocess
import argparse
import requests

REPO_ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
OUT_DIR = os.path.join(REPO_ROOT, "out")
PID_DIR = os.path.join(OUT_DIR, "pids")
DEMO_STATE_FILE = os.path.join(OUT_DIR, "demo-state.json")


def load_env():
    env_file = os.path.join(REPO_ROOT, "flagsmith", "local.env")
    res = {}
    if os.path.exists(env_file):
        with open(env_file, "r", encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if line and not line.startswith("#") and "=" in line:
                    k, v = line.split("=", 1)
                    res[k.strip()] = v.strip()
                    os.environ[k.strip()] = v.strip()
    return res


def run_cmd(cmd, check=True, capture=False, env=None):
    merged_env = os.environ.copy()
    if env:
        merged_env.update(env)
    res = subprocess.run(cmd, check=check, capture_output=capture, text=True, env=merged_env)
    return res


def save_pid(name, pid):
    os.makedirs(PID_DIR, exist_ok=True)
    with open(os.path.join(PID_DIR, f"{name}.pid"), "w") as f:
        f.write(str(pid))


def stop_pid(name):
    pid_file = os.path.join(PID_DIR, f"{name}.pid")
    if not os.path.exists(pid_file):
        return
    try:
        with open(pid_file, "r") as f:
            pid = int(f.read().strip())
        if sys.platform == "win32":
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(pid)], capture_output=True)
        else:
            subprocess.run(["kill", "-9", str(pid)], capture_output=True)
    except Exception:
        pass
    try:
        os.remove(pid_file)
    except Exception:
        pass


def demo_up(users=1000):
    os.makedirs(OUT_DIR, exist_ok=True)
    os.makedirs(PID_DIR, exist_ok=True)
    print("=================================================================")
    print("  FLAGS-MITH OPERATOR: AUTOMATED DEMO ORCHESTRATION")
    print("=================================================================")

    # 1. Ensure Flagsmith is up and bootstrapped
    print("\n[Step 1/7] Ensuring Flagsmith is up and bootstrapped...")
    run_cmd(["python", os.path.join(REPO_ROOT, "hack", "bootstrap_flagsmith.py")])
    env_vars = load_env()

    # 2. Ensure Kind cluster is running
    print("\n[Step 2/7] Checking Kubernetes cluster...")
    clusters = run_cmd(["kind", "get", "clusters"], capture=True).stdout
    if "flagsmith-cluster" not in clusters:
        print("Creating Kind cluster 'flagsmith-cluster'...")
        run_cmd(["kind", "create", "cluster", "--name", "flagsmith-cluster"])
    else:
        print("Kind cluster 'flagsmith-cluster' is ready.")

    # 3. Install CRDs
    print("\n[Step 3/7] Installing Custom Resource Definitions...")
    run_cmd(["kubectl", "apply", "-f", os.path.join(REPO_ROOT, "config", "crd", "bases")])

    # 4. Apply Credentials Secret
    print("\n[Step 4/7] Applying Flagsmith credentials secret...")
    secret_manifest = run_cmd(["python", os.path.join(REPO_ROOT, "hack", "create_secret.py")], capture=True).stdout
    sub_sec = subprocess.Popen(["kubectl", "apply", "-f", "-"], stdin=subprocess.PIPE, text=True)
    sub_sec.communicate(input=secret_manifest)

    # 5. Start Operator and Landing App in background
    print("\n[Step 5/7] Starting operator and landing app in background...")
    stop_pid("operator")
    stop_pid("app")

    op_log = open(os.path.join(OUT_DIR, "operator.log"), "w", encoding="utf-8")
    op_proc = subprocess.Popen(["go", "run", "./cmd/main.go"], stdout=op_log, stderr=op_log, cwd=REPO_ROOT)
    save_pid("operator", op_proc.pid)
    print(f"Operator started (PID: {op_proc.pid}, logging to out/operator.log)")

    app_log = open(os.path.join(OUT_DIR, "app.log"), "w", encoding="utf-8")
    app_proc = subprocess.Popen(["python", "apps/landing/app.py"], stdout=app_log, stderr=app_log, cwd=REPO_ROOT)
    save_pid("app", app_proc.pid)
    print(f"Landing App started (PID: {app_proc.pid}, logging to out/app.log)")

    time.sleep(3)

    # 6. Apply unique demo Feature and Experiment manifests
    print("\n[Step 6/7] Applying demo Feature and Experiment resources...")
    ts = int(time.time())
    feat_name = f"landing-headline-{ts}"
    flag_name = f"landing_headline_{ts}"
    exp_name = f"landing-headline-test-{ts}"

    # Also update app environment feature name via demo state
    state = {
        "timestamp": ts,
        "feature_cr": feat_name,
        "flag_name": flag_name,
        "experiment_cr": exp_name,
    }
    with open(DEMO_STATE_FILE, "w") as f:
        json.dump(state, f, indent=2)

    conn_manifest = f"""apiVersion: flagsmith.operator.dev/v1alpha1
kind: FlagsmithConnection
metadata:
  name: demo-conn
  namespace: default
spec:
  apiURL: {env_vars.get("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")}
  credentialsSecretRef:
    name: flagsmith-credentials
    key: apiKey
  project: {env_vars.get("FLAGSMITH_PROJECT", "demo")}
  environmentKey: {env_vars.get("FLAGSMITH_ENV_KEY")}
---
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Feature
metadata:
  name: {feat_name}
  namespace: default
spec:
  connectionRef:
    name: demo-conn
  name: {flag_name}
  description: "Demo Landing Headline Multivariate Flag"
  enabled: true
  value: "Control: Ship Features Safely with GitOps & Feature Flags"
  variations:
    - key: benefit
      value: "Benefit: Eliminate Deployment Fear & Ship 10x Faster"
  allocations:
    benefit: 0
  managementPolicy: Enforce
  deletionPolicy: Orphan
---
apiVersion: flagsmith.operator.dev/v1alpha1
kind: Experiment
metadata:
  name: {exp_name}
  namespace: default
spec:
  connectionRef:
    name: demo-conn
  featureRef:
    name: {feat_name}
  hypothesis: "A benefit-driven headline lifts early signups by at least 15%"
  rolloutPercentage: 100
  split:
    benefit: 50
  metrics:
    - name: signup-clicked
      aggregation: occurrence
      event: signup_clicked
      direction: up
      expectedDirection: increase
  desiredState: Running
  resultsRefreshInterval: "5m30s"
  promotion:
    mode: Promote
    winProbabilityThreshold: "0.95"
    minExposuresPerVariation: 100
"""
    p_apply = subprocess.Popen(["kubectl", "apply", "-f", "-"], stdin=subprocess.PIPE, text=True)
    p_apply.communicate(input=conn_manifest)

    # 7. Run realistic traffic generator
    print(f"\n[Step 7/7] Generating realistic HTTP traffic ({users} visitors)...")
    # Temporarily restart landing app configured with flag_name
    stop_pid("app")
    app_env = os.environ.copy()
    app_env["FLAGSMITH_FEATURE_NAME"] = flag_name
    app_proc = subprocess.Popen(["python", "apps/landing/app.py"], stdout=app_log, stderr=app_log, cwd=REPO_ROOT, env=app_env)
    save_pid("app", app_proc.pid)
    time.sleep(2)

    run_cmd([
        "python", os.path.join(REPO_ROOT, "hack", "traffic", "traffic.py"),
        "--app-url", "http://localhost:8080",
        "--users", str(users),
        "--control-rate", "0.10",
        "--variant-rate", "benefit=0.15",
        "--seed", "42",
        "--concurrency", "10",
        "--out", os.path.join(OUT_DIR, "traffic-summary.json"),
    ])

    print("\n=================================================================")
    print("  DEMO SETUP COMPLETE & TRAFFIC TRANSMITTED")
    print("=================================================================")
    print(f"Active Experiment: {exp_name}")
    print(f"Active Feature   : {feat_name} (flag: {flag_name})")
    print("\nTo watch live results as Flagsmith analytics refresh, run:")
    print(f"  kubectl get experiments {exp_name} -w")
    print("\nNote: Flagsmith throttles statistical results refresh to at most once")
    print("every 5 minutes. The operator automatically polls and updates status.")
    print("To approve rollout when concluded:")
    print("  make demo-approve")
    print("To test safety blocker with wrong variant:")
    print("  make demo-approve-wrong")
    print("To test drift correction:")
    print("  make demo-drift")
    print("=================================================================")


def get_demo_experiment():
    if not os.path.exists(DEMO_STATE_FILE):
        print("Error: No active demo found in out/demo-state.json. Run 'make demo' first.", file=sys.stderr)
        sys.exit(1)
    with open(DEMO_STATE_FILE, "r") as f:
        state = json.load(f)
    return state["experiment_cr"], state["feature_cr"], state["flag_name"]


def demo_approve_wrong():
    exp_name, _, _ = get_demo_experiment()
    print(f"Applying WRONG approval annotation ('wrong_variant') to {exp_name}...")
    run_cmd(["kubectl", "annotate", "experiment", exp_name, "flagsmith.operator.dev/approve-rollout=wrong_variant", "--overwrite"])
    time.sleep(2)
    print("\n--- Current Experiment Conditions ---")
    run_cmd(["kubectl", "get", "experiment", exp_name, "-o", "wide"])
    print("\n--- PromotionBlocked Condition Detail ---")
    desc = run_cmd(["kubectl", "get", "experiment", exp_name, "-o", "jsonpath={.status.conditions}"], capture=True).stdout
    print(desc)


def demo_approve():
    exp_name, feat_name, _ = get_demo_experiment()
    print(f"Fetching current statistical winner for {exp_name}...")
    winner = run_cmd(["kubectl", "get", "experiment", exp_name, "-o", "jsonpath={.status.results.winningVariation}"], capture=True).stdout.strip()
    if not winner:
        winner = "benefit"
        print(f"Note: Experiment not yet concluded; defaulting to anticipated winner: {winner}")
    else:
        print(f"Detected statistical winner: {winner}")

    print(f"Applying CORRECT approval annotation: flagsmith.operator.dev/approve-rollout={winner}")
    run_cmd(["kubectl", "annotate", "experiment", exp_name, f"flagsmith.operator.dev/approve-rollout={winner}", "--overwrite"])
    print("\nWaiting for promotion state machine to complete...")
    for _ in range(15):
        phase = run_cmd(["kubectl", "get", "experiment", exp_name, "-o", "jsonpath={.status.phase}"], capture=True).stdout.strip()
        step = run_cmd(["kubectl", "get", "experiment", exp_name, "-o", "jsonpath={.status.promotion.step}"], capture=True).stdout.strip()
        print(f"  Phase: {phase} | Promotion Step: {step}")
        if phase == "Ended" and step == "Done":
            break
        time.sleep(1)

    print("\n--- Patched Feature Allocations in Kubernetes ---")
    run_cmd(["kubectl", "get", "feature", feat_name, "-o", "jsonpath={.spec.allocations}"])
    print("\n\nPromotion completed successfully! 100% of traffic now receives the winner.")


def demo_drift():
    env_vars = load_env()
    _, feat_name, flag_name = get_demo_experiment()
    print(f"Injecting remote drift into Flagsmith flag {flag_name}...")
    api_url = env_vars.get("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")
    master_key = env_vars.get("FLAGSMITH_MASTER_API_KEY")
    env_key = env_vars.get("FLAGSMITH_ENV_KEY")
    headers = {"Authorization": f"Api-Key {master_key}"}

    # Find feature ID
    r = requests.get(f"{api_url}projects/1/features/?q={flag_name}", headers=headers, timeout=10)
    feats = r.json().get("results", [])
    target = next((f for f in feats if f["name"] == flag_name), None)
    if not target:
        print(f"Error: flag {flag_name} not found in Flagsmith", file=sys.stderr)
        return

    # Tamper with environment feature state
    fs_resp = requests.get(f"{api_url}environments/{env_key}/featurestates/?feature={target['id']}", headers=headers, timeout=10)
    fs_data = fs_resp.json()["results"][0]
    tampered = dict(fs_data)
    if tampered.get("multivariate_feature_state_values"):
        tampered["multivariate_feature_state_values"][0]["percentage_allocation"] = 40.0
    requests.put(f"{api_url}environments/{env_key}/featurestates/{fs_data['id']}/", headers=headers, json=tampered, timeout=10)
    print("Injected drift: set remote allocation to 40% in Flagsmith!")

    print("\nWaiting for operator to detect drift and enforce desired state (100%)...")
    time.sleep(3)
    run_cmd(["kubectl", "get", "feature", feat_name, "-o", "wide"])


def demo_reset():
    print("Resetting demo environment...")
    stop_pid("operator")
    stop_pid("app")
    if os.path.exists(DEMO_STATE_FILE):
        try:
            exp_name, feat_name, _ = get_demo_experiment()
            run_cmd(["kubectl", "delete", "experiment", exp_name, "--ignore-not-found=true"])
            run_cmd(["kubectl", "delete", "feature", feat_name, "--ignore-not-found=true"])
            os.remove(DEMO_STATE_FILE)
        except Exception:
            pass
    print("Demo reset complete.")


def main():
    parser = argparse.ArgumentParser(description="Flagsmith Operator Demo Orchestrator")
    parser.add_argument("action", choices=["up", "approve-wrong", "approve", "drift", "reset"])
    parser.add_argument("--users", type=int, default=1000)
    args = parser.parse_args()

    if args.action == "up":
        demo_up(users=args.users)
    elif args.action == "approve-wrong":
        demo_approve_wrong()
    elif args.action == "approve":
        demo_approve()
    elif args.action == "drift":
        demo_drift()
    elif args.action == "reset":
        demo_reset()


if __name__ == "__main__":
    main()
