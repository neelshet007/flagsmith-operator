#!/usr/bin/env python3
"""
Traffic Generator for Flagsmith Landing Page Experimentation.
Drives realistic HTTP traffic against the landing app to record exposures and conversion clicks.
"""

import os
import re
import sys
import json
import random
import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import requests

VARIANT_REGEX = re.compile(r'data-variant=["\']([^"\']+)["\']')


def parse_variant_rates(rates_list, default_rates=None):
    rates = dict(default_rates or {})
    if not rates_list:
        return rates
    for item in rates_list:
        if "=" in item:
            k, v = item.split("=", 1)
            try:
                rates[k.strip()] = float(v.strip())
            except ValueError:
                print(f"Warning: Invalid rate format for {item}, expected key=float", file=sys.stderr)
    return rates


def generate_plan(users: int, seed: int, control_rate: float, variant_rates: dict):
    """
    Generate a deterministic list of (visitor_id, conversion_random_threshold).
    This guarantees that the exact same seed produces the exact same user IDs and conversion thresholds.
    """
    rng = random.Random(seed)
    plan = []
    for i in range(users):
        vid = f"usr_{seed}_{i:06d}"
        conv_thresh = rng.random()
        plan.append({
            "index": i,
            "visitor_id": vid,
            "conv_thresh": conv_thresh,
        })
    return plan


def simulate_visitor(session, app_url, item, control_rate, variant_rates):
    vid = item["visitor_id"]
    conv_thresh = item["conv_thresh"]

    # 1. GET / to record exposure
    get_headers = {"X-Visitor-Id": vid}
    resp = session.get(f"{app_url}/", headers=get_headers, timeout=10)
    if resp.status_code != 200:
        return {"error": f"GET status {resp.status_code}", "visitor_id": vid}

    # Extract variant from data-variant attribute
    match = VARIANT_REGEX.search(resp.text)
    variant = match.group(1) if match else "control"

    # 2. Determine ground-truth rate for this served variant
    true_rate = variant_rates.get(variant, control_rate)
    converted = conv_thresh < true_rate

    # 3. If converted, POST /signup-click
    if converted:
        post_headers = {"X-Visitor-Id": vid, "Content-Type": "application/json"}
        click_resp = session.post(
            f"{app_url}/signup-click",
            headers=post_headers,
            json={"visitor_id": vid},
            timeout=10,
        )
        if click_resp.status_code != 200:
            return {"error": f"POST status {click_resp.status_code}", "visitor_id": vid}

    return {
        "visitor_id": vid,
        "variant": variant,
        "converted": converted,
        "true_rate": true_rate,
    }


def run_traffic(app_url, users, seed, control_rate, variant_rates, concurrency=10, out_path=None):
    plan = generate_plan(users, seed, control_rate, variant_rates)

    visitors_per_arm = {}
    clicks_per_arm = {}
    total_clicks = 0
    errors = 0

    print("=================================================================")
    print("  FLAGS-MITH OPERATOR: REALISTIC HTTP TRAFFIC GENERATOR")
    print("=================================================================")
    print(f"Target App URL   : {app_url}")
    print(f"Total Visitors   : {users}")
    print(f"Random Seed      : {seed}")
    print(f"Concurrency      : {concurrency}")
    print(f"Control Rate     : {control_rate:.1%}")
    for k, v in variant_rates.items():
        print(f"Variant '{k}' Rate: {v:.1%}")
    print("-----------------------------------------------------------------")
    print("Driving HTTP visitor sessions...")

    # Thread-local sessions for connection pooling
    def worker(items_chunk):
        s = requests.Session()
        results = []
        for it in items_chunk:
            results.append(simulate_visitor(s, app_url, it, control_rate, variant_rates))
        return results

    chunk_size = max(1, len(plan) // concurrency)
    chunks = [plan[i:i + chunk_size] for i in range(0, len(plan), chunk_size)]

    with ThreadPoolExecutor(max_workers=concurrency) as executor:
        futures = [executor.submit(worker, c) for c in chunks]
        completed = 0
        for f in as_completed(futures):
            res_list = f.result()
            for r in res_list:
                if "error" in r:
                    errors += 1
                    continue
                var = r["variant"]
                visitors_per_arm[var] = visitors_per_arm.get(var, 0) + 1
                if r["converted"]:
                    clicks_per_arm[var] = clicks_per_arm.get(var, 0) + 1
                    total_clicks += 1
            completed += len(res_list)
            if completed % max(1, users // 10) == 0 or completed == users:
                pct = (completed / users) * 100
                print(f"  Progress: {completed}/{users} visitors ({pct:.0f}%) | Clicks: {total_clicks}")

    print("-----------------------------------------------------------------")
    print("Traffic Simulation Completed!")
    print(f"Total Completed Visitors : {users - errors}")
    print(f"Total Errors             : {errors}")
    print("Visitors per Arm         :")
    for arm, cnt in visitors_per_arm.items():
        clicks = clicks_per_arm.get(arm, 0)
        obs_rate = (clicks / cnt) if cnt > 0 else 0
        t_rate = variant_rates.get(arm, control_rate)
        print(f"  - {arm:<10}: {cnt:>5} visitors | {clicks:>4} clicks ({obs_rate:6.1%}) | True: {t_rate:.1%}")

    observed_rates = {
        arm: round(clicks_per_arm.get(arm, 0) / visitors_per_arm[arm], 4) if visitors_per_arm.get(arm, 0) > 0 else 0
        for arm in visitors_per_arm
    }
    all_true_rates = dict(variant_rates)
    all_true_rates["control"] = control_rate

    summary = {
        "seed": seed,
        "total_users": users,
        "unique_visitors_count": len(plan),
        "visitors_per_arm": visitors_per_arm,
        "clicks_per_arm": clicks_per_arm,
        "observed_rates": observed_rates,
        "true_rates": all_true_rates,
        "total_clicks": total_clicks,
        "errors": errors,
    }

    if out_path:
        out_dir = os.path.dirname(out_path)
        if out_dir:
            os.makedirs(out_dir, exist_ok=True)
        with open(out_path, "w") as f:
            json.dump(summary, f, indent=2)
        print(f"Summary written to       : {out_path}")
    print("=================================================================")

    return summary


def main():
    parser = argparse.ArgumentParser(description="Flagsmith Landing App Traffic Generator")
    parser.add_argument("--app-url", default="http://localhost:8080", help="Landing App HTTP URL")
    parser.add_argument("--users", type=int, default=3000, help="Total number of visitors to simulate")
    parser.add_argument("--control-rate", type=float, default=0.10, help="Ground-truth conversion rate for control")
    parser.add_argument("--variant-rate", action="append", default=[], help="Ground-truth rate for variant, e.g. benefit=0.15")
    parser.add_argument("--seed", type=int, default=42, help="Random seed for deterministic generation")
    parser.add_argument("--concurrency", type=int, default=10, help="Concurrent HTTP worker threads")
    parser.add_argument("--out", default="out/traffic-summary.json", help="Path to write traffic summary JSON")

    args = parser.parse_args()

    default_variant_rates = {"benefit": 0.15}
    variant_rates = parse_variant_rates(args.variant_rate, default_variant_rates)

    run_traffic(
        app_url=args.app_url.rstrip("/"),
        users=args.users,
        seed=args.seed,
        control_rate=args.control_rate,
        variant_rates=variant_rates,
        concurrency=args.concurrency,
        out_path=args.out,
    )


if __name__ == "__main__":
    main()
