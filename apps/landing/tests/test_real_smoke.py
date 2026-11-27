import os
import time
import subprocess
import requests
import pytest
from apps.landing import app as landing_app


def load_env():
    env_file = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "..", "flagsmith", "local.env"))
    res = {}
    if os.path.exists(env_file):
        with open(env_file, "r") as f:
            for line in f:
                line = line.strip()
                if line and not line.startswith("#") and "=" in line:
                    k, v = line.split("=", 1)
                    res[k] = v
                    os.environ[k] = v
    return res


@pytest.mark.skipif(not os.path.exists(os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "..", "flagsmith", "local.env"))),
                    reason="Requires local Flagsmith instance")
def test_real_instance_landing_experiment_traffic():
    env_vars = load_env()
    api_url = env_vars.get("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")
    master_key = env_vars.get("FLAGSMITH_MASTER_API_KEY")
    env_key = env_vars.get("FLAGSMITH_ENV_KEY")
    project_name = env_vars.get("FLAGSMITH_PROJECT", "demo")

    headers = {"Authorization": f"Api-Key {master_key}"}

    # 1. Resolve project ID
    proj_resp = requests.get(f"{api_url}projects/", headers=headers, timeout=10)
    assert proj_resp.status_code == 200, f"Projects error: {proj_resp.text}"
    projects = proj_resp.json()
    project_id = next(p["id"] for p in projects if p["name"] == project_name)

    # 2. Find or create feature landing_headline
    feat_resp = requests.get(f"{api_url}projects/{project_id}/features/?q=landing_headline", headers=headers, timeout=10)
    assert feat_resp.status_code == 200
    results = feat_resp.json().get("results", [])
    feature = next((f for f in results if f["name"] == "landing_headline"), None)

    if not feature:
        create_resp = requests.post(
            f"{api_url}projects/{project_id}/features/",
            headers=headers,
            json={
                "name": "landing_headline",
                "type": "MULTIVARIATE",
                "initial_value": "Control: Ship Features Safely with GitOps & Feature Flags",
                "default_enabled": True,
                "description": "Landing page headline A/B test",
            },
            timeout=10,
        )
        assert create_resp.status_code in (200, 201), f"Feature create failed: {create_resp.text}"
        feature = create_resp.json()

    feature_id = feature["id"]

    # Ensure multivariate option 'benefit' exists
    mv_opts = feature.get("multivariate_options", [])
    benefit_opt = next((o for o in mv_opts if o.get("key") == "benefit"), None)
    if not benefit_opt:
        mv_resp = requests.post(
            f"{api_url}projects/{project_id}/features/{feature_id}/mv-options/",
            headers=headers,
            json={
                "type": "unicode",
                "string_value": "Benefit: Eliminate Deployment Fear & Ship 10x Faster",
                "key": "benefit",
                "default_percentage_allocation": 0,
                "feature": feature_id,
            },
            timeout=10,
        )
        assert mv_resp.status_code in (200, 201), f"MV option create failed: {mv_resp.text}"
        benefit_opt = mv_resp.json()

    benefit_opt_id = benefit_opt["id"]

    # 3. Find or create metric signup_clicked
    m_resp = requests.get(f"{api_url}environments/{env_key}/experiment-metrics/?q=signup_clicked", headers=headers, timeout=10)
    assert m_resp.status_code == 200
    metrics = m_resp.json().get("results", [])
    metric = next((m for m in metrics if m["name"] == "signup_clicked"), None)
    if not metric:
        cm_resp = requests.post(
            f"{api_url}environments/{env_key}/experiment-metrics/",
            headers=headers,
            json={
                "name": "signup_clicked",
                "aggregation": "occurrence",
                "direction": "up",
                "definition": {"version": 1, "event": "signup_clicked"},
            },
            timeout=10,
        )
        assert cm_resp.status_code in (200, 201), f"Metric create failed: {cm_resp.text}"
        metric = cm_resp.json()

    metric_id = metric["id"]

    # 4. Check for existing running experiment or create new one
    def get_feat_id(exp_dict):
        f = exp_dict.get("feature")
        return f.get("id") if isinstance(f, dict) else f

    exp_resp = requests.get(f"{api_url}environments/{env_key}/experiments/", headers=headers, timeout=10)
    assert exp_resp.status_code == 200
    experiments = exp_resp.json().get("results", [])
    active_exp = next((e for e in experiments if get_feat_id(e) == feature_id and e.get("status") in ("running", "created")), None)

    if not active_exp:
        exp_name = f"landing_test_{int(time.time())}"
        create_exp_resp = requests.post(
            f"{api_url}environments/{env_key}/experiments/",
            headers=headers,
            json={
                "feature": feature_id,
                "name": exp_name,
                "hypothesis": "A benefit-driven headline increases early signup clicks by at least 15%",
                "metrics": [{"metric": metric_id, "expected_direction": "increase"}],
                "experiment_rollout": {
                    "enabled": True,
                    "rollout_percentage": 100,
                    "feature_state_value": {
                        "type": "string",
                        "value": "Control: Ship Features Safely with GitOps & Feature Flags",
                    },
                    "multivariate_feature_state_values": [
                        {
                            "multivariate_feature_option": benefit_opt_id,
                            "percentage_allocation": 50,
                        }
                    ],
                },
            },
            timeout=10,
        )
        assert create_exp_resp.status_code in (200, 201), f"Experiment create failed: {create_exp_resp.text}"
        new_exp = create_exp_resp.json()
        exp_id = new_exp["id"]

        # Start experiment
        start_resp = requests.post(f"{api_url}environments/{env_key}/experiments/{exp_id}/start/", headers=headers, timeout=10)
        assert start_resp.status_code in (200, 201), f"Experiment start failed: {start_resp.text}"
    else:
        exp_id = active_exp["id"]
        if active_exp.get("status") == "created":
            start_resp = requests.post(f"{api_url}environments/{env_key}/experiments/{exp_id}/start/", headers=headers, timeout=10)
            assert start_resp.status_code in (200, 201), f"Experiment start failed: {start_resp.text}"

    # 5. Initialize Flask test client with real Flagsmith SDK
    landing_app.set_flagsmith_client(None)  # forces fresh init from env
    app_client = landing_app.app.test_client()

    ts_prefix = int(time.time() * 1000)
    num_visitors = 50
    clicks_sent = 0

    print(f"\n[REAL INSTANCE SMOKE] Sending {num_visitors} visits and clicks through landing app...")

    for i in range(num_visitors):
        vid = f"landing_sim_{ts_prefix}_{i}"
        resp = app_client.get("/", headers={"X-Visitor-Id": vid})
        assert resp.status_code == 200

        # Simulate 60% conversion rate
        if i % 3 != 0:
            click_resp = app_client.post("/signup-click", headers={"X-Visitor-Id": vid})
            assert click_resp.status_code == 200
            assert click_resp.get_json()["recorded"] is True
            clicks_sent += 1

    # Flush all events from client buffer and allow background worker to post to Flagsmith
    fs_client = landing_app.get_flagsmith_client()
    if fs_client:
        fs_client.flush_events()
    time.sleep(2)

    # 6. Trigger Django results computation
    cmd = [
        "docker", "exec", "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c",
        f"from experimentation.tasks import compute_experiment_results; compute_experiment_results.unwrapped({exp_id})"
    ]
    calc_res = subprocess.run(cmd, capture_output=True, text=True)
    assert calc_res.returncode == 0, f"Django computation failed: {calc_res.stderr} {calc_res.stdout}"

    # 7. Verify results in Flagsmith
    results_resp = requests.get(f"{api_url}environments/{env_key}/experiments/{exp_id}/results/", headers=headers, timeout=10)
    assert results_resp.status_code == 200, f"Results fetch failed: {results_resp.text}"
    res_data = results_resp.json().get("results", {})
    payload = res_data.get("payload", {})
    metrics_res = payload.get("metrics", [])
    assert len(metrics_res) > 0, "Expected experiment metric results to be computed"

    metric_data = metrics_res[0]
    variants = metric_data.get("variants", {})

    total_enrolled = sum(v.get("n", 0) for v in variants.values())
    total_conversions = sum(v.get("sum", 0) for v in variants.values())

    print(f"\n[REAL INSTANCE SMOKE SUCCESS] Experiment ID {exp_id}: Enrolled={total_enrolled}, Conversions={total_conversions}")
    assert total_enrolled >= num_visitors, f"Expected at least {num_visitors} enrolled, got {total_enrolled}"
    assert total_conversions >= clicks_sent, f"Expected at least {clicks_sent} conversions, got {total_conversions}"
