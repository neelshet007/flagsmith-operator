import pytest
from hack.traffic.traffic import generate_plan, parse_variant_rates


def test_plan_determinism():
    plan1 = generate_plan(users=500, seed=42, control_rate=0.10, variant_rates={"benefit": 0.15})
    plan2 = generate_plan(users=500, seed=42, control_rate=0.10, variant_rates={"benefit": 0.15})

    assert len(plan1) == 500
    assert len(plan2) == 500
    for i in range(500):
        assert plan1[i]["visitor_id"] == plan2[i]["visitor_id"]
        assert plan1[i]["conv_thresh"] == plan2[i]["conv_thresh"]


def test_different_seeds_produce_different_plans():
    plan_a = generate_plan(users=100, seed=42, control_rate=0.10, variant_rates={"benefit": 0.15})
    plan_b = generate_plan(users=100, seed=99, control_rate=0.10, variant_rates={"benefit": 0.15})

    assert plan_a[0]["visitor_id"] != plan_b[0]["visitor_id"]
    assert plan_a[0]["conv_thresh"] != plan_b[0]["conv_thresh"]


def test_parse_variant_rates():
    rates = parse_variant_rates(["benefit=0.22", "gamma=0.08"], default_rates={"benefit": 0.15})
    assert rates["benefit"] == 0.22
    assert rates["gamma"] == 0.08
