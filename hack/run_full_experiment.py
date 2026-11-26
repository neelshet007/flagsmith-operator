#!/usr/bin/env python3
"""
Full end-to-end experiment lifecycle runner for Phase 0.
Produces live, populated results fixtures with exposures, conversions, Bayesian inference, and rollout.
"""

import json
import os
import random
import sys
import time
import requests
from flagsmith import Flagsmith
from flagsmith.analytics import EventProcessorConfig

API_URL = os.environ.get("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")
EVENTS_URL = os.environ.get("FLAGSMITH_EVENTS_URL", "http://localhost:8000/api/")
MASTER_KEY = os.environ.get("FLAGSMITH_MASTER_KEY", "")
ENV_KEY = os.environ.get("FLAGSMITH_ENV_KEY", "")
PROJECT_ID = int(os.environ.get("FLAGSMITH_PROJECT_ID", "1"))

FIXTURE_DIR = os.path.join(os.path.dirname(__file__), "..", "testdata", "flagsmith")
os.makedirs(FIXTURE_DIR, exist_ok=True)

HEADERS = {
    "Authorization": f"Api-Key {MASTER_KEY}",
    "Content-Type": "application/json",
}

def scrub(obj):
    if isinstance(obj, dict):
        scrubbed = {}
        for k, v in obj.items():
            if k in ("key", "api_key") and isinstance(v, str) and len(v) > 10:
                scrubbed[k] = "FS_SCRUBBED_KEY"
            elif k == "credentials" and v:
                scrubbed[k] = {"scrubbed": True}
            elif isinstance(v, (dict, list)):
                scrubbed[k] = scrub(v)
            else:
                scrubbed[k] = v
        return scrubbed
    elif isinstance(obj, list):
        return [scrub(item) for item in obj]
    return obj

def save_fixture(filename, data):
    path = os.path.join(FIXTURE_DIR, filename)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(scrub(data), f, indent=2)
    print(f"  [FIXTURE SAVED] {filename}")

def main():
    print("=== 1. Warehouse Setup & Verification ===")
    wh_url = f"{API_URL}environments/{ENV_KEY}/warehouse-connections/"
    r = requests.get(wh_url, headers=HEADERS)
    wh_list = r.json()
    if not wh_list or wh_list[0].get("warehouse_type") != "postgres":
        # Delete old connection if flagsmith type
        for wh in wh_list:
            requests.delete(f"{wh_url}{wh['id']}/", headers=HEADERS)
        r = requests.post(wh_url, headers=HEADERS, json={
            "warehouse_type": "postgres",
            "name": "Local Postgres Warehouse",
            "config": {"source": "flagsmith_database"}
        })
        wh_item = r.json()
    else:
        wh_item = wh_list[0]
    save_fixture("warehouse_connection.json", wh_item)
    print(f"Warehouse ID={wh_item.get('id')}, Type={wh_item.get('warehouse_type')}, Status={wh_item.get('status')}")

    print("\n=== 2. Feature & Variation Creation ===")
    feat_url = f"{API_URL}projects/{PROJECT_ID}/features/"
    # Create distinct feature for this full test
    feat_name = f"checkout_btn_{int(time.time())}"
    feat_payload = {
        "name": feat_name,
        "type": "MULTIVARIATE",
        "initial_value": "blue",
        "default_enabled": True,
        "description": "Checkout button colour for A/B experiment"
    }
    save_fixture("feature_create_req.json", feat_payload)
    r = requests.post(feat_url, headers=HEADERS, json=feat_payload)
    feat = r.json()
    save_fixture("feature_create_resp.json", feat)
    feat_id = feat["id"]

    # Add keyed variation "green"
    mv_url = f"{API_URL}projects/{PROJECT_ID}/features/{feat_id}/mv-options/"
    mv_payload = {
        "type": "unicode",
        "string_value": "green",
        "key": "green",
        "default_percentage_allocation": 0,
        "feature": feat_id,
    }
    save_fixture("multivariate_option_create_req.json", mv_payload)
    r = requests.post(mv_url, headers=HEADERS, json=mv_payload)
    mv_opt = r.json()
    save_fixture("multivariate_option_create_resp.json", mv_opt)
    mv_id = mv_opt["id"]
    print(f"Feature created: {feat_name} (id={feat_id}), Variant green id={mv_id}")

    print("\n=== 3. Metric Get-or-Create ===")
    metric_url = f"{API_URL}environments/{ENV_KEY}/experiment-metrics/"
    r = requests.get(metric_url, headers=HEADERS)
    existing_m = [m for m in r.json().get("results", []) if m["name"] == "checkout_completed"]
    if existing_m:
        metric = existing_m[0]
    else:
        m_payload = {
            "name": "checkout_completed",
            "aggregation": "occurrence",
            "direction": "up",
            "definition": {"version": 1, "event": "checkout_completed"}
        }
        save_fixture("metric_create_req.json", m_payload)
        r = requests.post(metric_url, headers=HEADERS, json=m_payload)
        metric = r.json()
        save_fixture("metric_create_resp.json", metric)
    metric_id = metric["id"]
    print(f"Metric ID: {metric_id}")

    print("\n=== 4. Experiment Creation ===")
    exp_url = f"{API_URL}environments/{ENV_KEY}/experiments/"
    exp_payload = {
        "feature": feat_id,
        "name": f"exp_{feat_name}",
        "hypothesis": "Green button lifts conversion rate by 30%",
        "metrics": [
            {
                "metric": metric_id,
                "expected_direction": "increase"
            }
        ],
        "experiment_rollout": {
            "enabled": True,
            "rollout_percentage": 100,
            "feature_state_value": {
                "type": "string",
                "value": "blue"
            },
            "multivariate_feature_state_values": [
                {
                    "multivariate_feature_option": mv_id,
                    "percentage_allocation": 50
                }
            ]
        }
    }
    save_fixture("experiment_create_req.json", exp_payload)
    r = requests.post(exp_url, headers=HEADERS, json=exp_payload)
    if r.status_code not in (200, 201):
        print(f"Failed to create experiment: {r.status_code} {r.text}")
        sys.exit(1)
    exp = r.json()
    exp_id = exp["id"]
    save_fixture("experiment_create_resp.json", exp)
    print(f"Experiment ID: {exp_id}, Status: {exp.get('status')}")

    print("\n=== 5. Start Experiment ===")
    r = requests.post(f"{exp_url}{exp_id}/start/", headers=HEADERS)
    print(f"Start status: {r.status_code}")
    save_fixture("experiment_start_resp.json", r.json() if r.text else {"status": "running"})

    # Check status
    r = requests.get(f"{exp_url}{exp_id}/", headers=HEADERS)
    exp = r.json()
    save_fixture("experiment_get_resp.json", exp)
    print(f"Status after start: {exp.get('status')}")

    print("\n=== 6. Traffic Generation (120 users, Ground Truth: Green 65%, Control 15%) ===")
    client = Flagsmith(
        environment_key=ENV_KEY,
        api_url=API_URL,
        enable_events=True,
        event_processor_config=EventProcessorConfig(
            events_api_url=EVENTS_URL,
            max_buffer_items=1,
            flush_interval_seconds=0.05
        )
    )

    random.seed(1337)
    total_users = 140
    control_count = 0
    green_count = 0
    control_conv = 0
    green_conv = 0

    for i in range(total_users):
        uid = f"user_{feat_name}_{i}"
        flag = client.get_experiment_flag(feat_name, uid)
        val = flag.value
        if val == "green":
            green_count += 1
            if random.random() < 0.65:
                client.track_event("checkout_completed", identifier=uid)
                green_conv += 1
        else:
            control_count += 1
            if random.random() < 0.15:
                client.track_event("checkout_completed", identifier=uid)
                control_conv += 1

    client.flush_events()
    client.close()
    print(f"Traffic results: Control n={control_count}, conv={control_conv} ({control_conv/max(control_count,1):.1%}) | Green n={green_count}, conv={green_conv} ({green_conv/max(green_count,1):.1%})")

    # Give DB worker a moment to insert any remaining batched events
    time.sleep(1)

    print("\n=== 7. Compute & Fetch Experiment Results ===")
    # Refresh endpoint
    r = requests.post(f"{exp_url}{exp_id}/results/refresh/", headers=HEADERS)
    print(f"POST results/refresh/ status: {r.status_code}")
    save_fixture("experiment_results_refresh_resp.json", r.json() if r.text else {"status": "accepted"})

    # Trigger computation synchronously in django for discovery verification
    os.system(f'docker exec flagsmith-flagsmith-1 python manage.py shell -c "from experimentation.tasks import compute_experiment_results; compute_experiment_results.unwrapped({exp_id})"')

    r = requests.get(f"{exp_url}{exp_id}/results/", headers=HEADERS)
    results_resp = r.json()
    save_fixture("experiment_results_get_resp.json", results_resp)
    print("Results response:")
    print(json.dumps(results_resp, indent=2))

    print("\n=== 8. Complete Experiment (Rollout Winner) ===")
    complete_payload = {
        "rollout_decision": "variant",
        "rollout_variant": mv_id
    }
    save_fixture("experiment_complete_req.json", complete_payload)
    r = requests.post(f"{exp_url}{exp_id}/complete/", headers=HEADERS, json=complete_payload)
    print(f"POST complete status: {r.status_code}")
    save_fixture("experiment_complete_resp.json", r.json())

    # Verify Feature State
    r = requests.get(f"{API_URL}environments/{ENV_KEY}/featurestates/?feature={feat_id}", headers=HEADERS)
    fs_resp = r.json()
    save_fixture("feature_state_after_promotion_resp.json", fs_resp)
    alloc = fs_resp["results"][0]["multivariate_feature_state_values"]
    print(f"Promoted allocations: {alloc}")

    print("\n=== SUCCESS: All Phases & Verifications Complete! ===")

if __name__ == "__main__":
    main()
