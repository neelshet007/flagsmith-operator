#!/usr/bin/env python3
"""
Phase 0 Discovery Script for Flagsmith Operator.
Executes the full experiment lifecycle against a live local Flagsmith instance:
1. Verifies warehouse connection
2. Creates a multivariate feature with keyed variations
3. Creates an experiment metric
4. Creates an experiment in Draft (created) state
5. Starts the experiment (Running)
6. Generates traffic using Flagsmith SDK (evaluates flags & records events)
7. Triggers results refresh and reads results
8. Completes the experiment (rollout decision to winning variant)
9. Saves scrubbed JSON fixtures to testdata/flagsmith/
"""

import json
import os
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
    """Scrub sensitive keys and tokens from dict/list structures."""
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
    scrubbed_data = scrub(data)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(scrubbed_data, f, indent=2)
    print(f"  [SAVED] {filename}")

def main():
    print("=== Step 1: Check Warehouse Connections ===")
    url = f"{API_URL}environments/{ENV_KEY}/warehouse-connections/"
    r = requests.get(url, headers=HEADERS)
    print(f"GET warehouse-connections: {r.status_code}")
    wh_data = r.json()
    save_fixture("warehouse_connections_get.json", wh_data)
    if not wh_data:
        print("Creating warehouse connection...")
        r = requests.post(url, headers=HEADERS, json={"warehouse_type": "flagsmith"})
        wh_data = [r.json()]
        save_fixture("warehouse_connection_create_resp.json", r.json())
    print(f"Warehouse connections count: {len(wh_data)}")

    print("\n=== Step 2: Create Multivariate Feature with Keyed Variations ===")
    feat_url = f"{API_URL}projects/{PROJECT_ID}/features/"
    # Check if feature already exists
    r = requests.get(feat_url, headers=HEADERS)
    existing_feats = [f for f in r.json().get("results", []) if f["name"] == "checkout_button"]
    if existing_feats:
        feat = existing_feats[0]
        print(f"Feature already exists: id={feat['id']}")
    else:
        feat_payload = {
            "name": "checkout_button",
            "type": "MULTIVARIATE",
            "initial_value": "blue",
            "default_enabled": True,
            "description": "Checkout button colour test"
        }
        save_fixture("feature_create_req.json", feat_payload)
        r = requests.post(feat_url, headers=HEADERS, json=feat_payload)
        print(f"POST feature status: {r.status_code}")
        feat = r.json()
        save_fixture("feature_create_resp.json", feat)
    feat_id = feat["id"]

    # Read feature details
    r = requests.get(f"{feat_url}{feat_id}/", headers=HEADERS)
    save_fixture("feature_get_resp.json", r.json())

    # Check/Create multivariate option 'green'
    mv_url = f"{API_URL}projects/{PROJECT_ID}/features/{feat_id}/mv-options/"
    r = requests.get(mv_url, headers=HEADERS)
    existing_opts = [o for o in r.json().get("results", []) if o.get("key") == "green"]
    if existing_opts:
        opt = existing_opts[0]
        print(f"Multivariate option 'green' already exists: id={opt['id']}")
    else:
        opt_payload = {
            "type": "unicode",
            "string_value": "green",
            "key": "green",
            "default_percentage_allocation": 0,
            "feature": feat_id,
        }
        save_fixture("multivariate_option_create_req.json", opt_payload)
        r = requests.post(mv_url, headers=HEADERS, json=opt_payload)
        print(f"POST mv-option status: {r.status_code}")
        opt = r.json()
        save_fixture("multivariate_option_create_resp.json", opt)
    mv_id = opt["id"]
    print(f"Feature ID: {feat_id}, Multivariate Option ID: {mv_id}")

    print("\n=== Step 3: Create Experiment Metric ===")
    metric_url = f"{API_URL}environments/{ENV_KEY}/experiment-metrics/"
    r = requests.get(metric_url, headers=HEADERS)
    save_fixture("metrics_list_resp.json", r.json())
    existing_metrics = [m for m in r.json().get("results", []) if m["name"] == "checkout_completed"]
    if existing_metrics:
        metric = existing_metrics[0]
        print(f"Metric already exists: id={metric['id']}")
    else:
        metric_payload = {
            "name": "checkout_completed",
            "aggregation": "occurrence",
            "direction": "up",
            "definition": {
                "version": 1,
                "event": "checkout_completed"
            }
        }
        save_fixture("metric_create_req.json", metric_payload)
        r = requests.post(metric_url, headers=HEADERS, json=metric_payload)
        print(f"POST metric status: {r.status_code}")
        metric = r.json()
        save_fixture("metric_create_resp.json", metric)
    metric_id = metric["id"]
    print(f"Metric ID: {metric_id}")

    print("\n=== Step 4: Create Experiment ===")
    exp_url = f"{API_URL}environments/{ENV_KEY}/experiments/"
    r = requests.get(exp_url, headers=HEADERS)
    existing_exps = [e for e in r.json().get("results", []) if e["name"] == "checkout-button-test"]
    if existing_exps:
        exp = existing_exps[0]
        print(f"Experiment already exists: id={exp['id']}, status={exp.get('status')}")
    else:
        exp_payload = {
            "feature": feat_id,
            "name": "checkout-button-test",
            "hypothesis": "A green button lifts completed checkouts by at least 15%",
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
        print(f"POST experiment status: {r.status_code}")
        if r.status_code not in (200, 201):
            print("Error creating experiment:", r.text)
            sys.exit(1)
        exp = r.json()
        save_fixture("experiment_create_resp.json", exp)
    exp_id = exp["id"]
    print(f"Experiment ID: {exp_id}, Status: {exp.get('status')}")

    print("\n=== Step 5: Start Experiment ===")
    if exp.get("status") == "created":
        start_url = f"{exp_url}{exp_id}/start/"
        r = requests.post(start_url, headers=HEADERS)
        print(f"POST start status: {r.status_code}")
        save_fixture("experiment_start_resp.json", r.json() if r.text else {"status": "running"})
        r = requests.get(f"{exp_url}{exp_id}/", headers=HEADERS)
        exp = r.json()
    save_fixture("experiment_get_resp.json", exp)
    print(f"Experiment status after start: {exp.get('status')}")

    print("\n=== Step 6: Generate Traffic via Flagsmith SDK ===")
    event_config = EventProcessorConfig(
        events_api_url=EVENTS_URL,
        max_buffer_items=1,
        flush_interval_seconds=0.1
    )
    client = Flagsmith(
        environment_key=ENV_KEY,
        api_url=API_URL,
        enable_events=True,
        event_processor_config=event_config
    )

    import random
    random.seed(42)
    users_count = 120
    green_exposures = 0
    control_exposures = 0
    conversions = 0

    print(f"Sending traffic for {users_count} users...")
    for i in range(users_count):
        user_id = f"user_{i}"
        flag = client.get_experiment_flag("checkout_button", user_id)
        val = flag.value
        # Check variant served
        is_green = (val == "green")
        if is_green:
            green_exposures += 1
            # 60% conversion rate for green
            if random.random() < 0.60:
                client.track_event("checkout_completed", identifier=user_id)
                conversions += 1
        else:
            control_exposures += 1
            # 15% conversion rate for control
            if random.random() < 0.15:
                client.track_event("checkout_completed", identifier=user_id)
                conversions += 1

    client.flush_events()
    client.close()
    print(f"Traffic finished: Control exposures={control_exposures}, Green exposures={green_exposures}, Conversions={conversions}")

    print("\n=== Step 7: Trigger Results Refresh and Read Results ===")
    refresh_url = f"{exp_url}{exp_id}/results/refresh/"
    r = requests.post(refresh_url, headers=HEADERS)
    print(f"POST results/refresh/ status: {r.status_code}")
    save_fixture("experiment_results_refresh_resp.json", r.json() if r.text else {"refreshed": True})

    results_url = f"{exp_url}{exp_id}/results/"
    r = requests.get(results_url, headers=HEADERS)
    print(f"GET results status: {r.status_code}")
    results = r.json()
    save_fixture("experiment_results_get_resp.json", results)
    print(f"Results summary: {json.dumps(results, indent=2)}")

    print("\n=== Step 8: Complete Experiment ===")
    complete_url = f"{exp_url}{exp_id}/complete/"
    complete_payload = {
        "rollout_decision": "variant",
        "rollout_variant": mv_id
    }
    save_fixture("experiment_complete_req.json", complete_payload)
    r = requests.post(complete_url, headers=HEADERS, json=complete_payload)
    print(f"POST complete status: {r.status_code}")
    complete_resp = r.json()
    save_fixture("experiment_complete_resp.json", complete_resp)

    # Check feature state in Development environment after completion
    fs_url = f"{API_URL}environments/{ENV_KEY}/featurestates/?feature={feat_id}"
    r = requests.get(fs_url, headers=HEADERS)
    save_fixture("feature_state_after_promotion_resp.json", r.json())
    print("Feature state after completion:")
    print(json.dumps(r.json(), indent=2))

    print("\n=== Phase 0 Discovery Complete! ===")

if __name__ == "__main__":
    main()
