#!/usr/bin/env python3
"""
Bootstrap script for local self-hosted Flagsmith.
Ensures admin user, project, environment, master API key, and warehouse connection are configured,
and outputs credentials to gitignored flagsmith/local.env.
"""

import os
import sys
import time
import subprocess
import requests


def wait_for_flagsmith(url="http://localhost:8000/health/liveness/", timeout=60):
    start = time.time()
    print(f"Waiting for Flagsmith at {url} to be healthy...", flush=True)
    while time.time() - start < timeout:
        try:
            resp = requests.get(url, timeout=2)
            if resp.status_code == 200:
                print("Flagsmith is healthy!", flush=True)
                return True
        except Exception:
            pass
        time.sleep(2)
    return False


def test_existing_credentials(env_path):
    if not os.path.exists(env_path):
        return None
    env_vars = {}
    with open(env_path, "r", encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                k, v = line.split("=", 1)
                env_vars[k.strip()] = v.strip()

    api_url = env_vars.get("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")
    api_key = env_vars.get("FLAGSMITH_MASTER_API_KEY")
    if not api_key:
        return None

    try:
        r = requests.get(f"{api_url}projects/", headers={"Authorization": f"Api-Key {api_key}"}, timeout=5)
        if r.status_code == 200:
            print(f"Existing credentials in {env_path} are valid.", flush=True)
            return env_vars
    except Exception:
        pass
    return None


DJANGO_BOOTSTRAP_CODE = """
import os, sys
from users.models import FFAdminUser
from organisations.models import Organisation, UserOrganisation
from projects.models import Project
from environments.models import Environment
from api_keys.models import MasterAPIKey

# 1. Admin user
user, created = FFAdminUser.objects.get_or_create(email="admin@example.com", defaults={"first_name": "Admin", "last_name": "User", "is_staff": True, "is_superuser": True})
if created or not user.has_usable_password():
    user.set_password("password123")
    user.save()

# 2. Organisation
org = Organisation.objects.first()
if not org:
    org = Organisation.objects.create(name="Default Organisation")
UserOrganisation.objects.get_or_create(user=user, organisation=org, defaults={"role": "ADMIN"})

# 3. Project
project, _ = Project.objects.get_or_create(name="demo", organisation=org)

# 4. Environment
env, _ = Environment.objects.get_or_create(name="development", project=project)

# 5. Master API Key
key_obj = MasterAPIKey.objects.filter(organisation=org).first()
if not key_obj:
    key_obj, raw_key = MasterAPIKey.objects.create_key(name="admin-key", organisation=org)
else:
    raw_key = os.getenv("CURRENT_KEY", "")

# 6. Warehouse connection for experimentation
try:
    from experimentation.models import WarehouseConnection
    wc, _ = WarehouseConnection.objects.get_or_create(
        environment=env,
        defaults={
            "warehouse_type": "postgres",
            "name": "Local Postgres Warehouse",
            "config": {"source": "flagsmith_database"},
            "status": "connected",
        }
    )
except Exception as e:
    pass

print(f"ENV_KEY={env.api_key}")
print(f"PROJECT_NAME={project.name}")
print(f"RAW_KEY={raw_key}")
"""


def bootstrap_via_docker(env_path):
    print("Bootstrapping Flagsmith configuration via docker-compose...", flush=True)
    existing_key = ""
    if os.path.exists(env_path):
        with open(env_path, "r", encoding="utf-8") as f:
            for line in f:
                if line.startswith("FLAGSMITH_MASTER_API_KEY="):
                    existing_key = line.split("=", 1)[1].strip()

    cmd = [
        "docker", "exec", "-e", f"CURRENT_KEY={existing_key}",
        "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c",
        DJANGO_BOOTSTRAP_CODE
    ]
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        print(f"Error during Django bootstrap: {res.stderr}\n{res.stdout}", file=sys.stderr)
        sys.exit(1)

    env_key = None
    project_name = "demo"
    raw_key = None

    for line in res.stdout.splitlines():
        line = line.strip()
        if line.startswith("ENV_KEY="):
            env_key = line.split("=", 1)[1]
        elif line.startswith("PROJECT_NAME="):
            project_name = line.split("=", 1)[1]
        elif line.startswith("RAW_KEY="):
            raw_key = line.split("=", 1)[1]

    if not raw_key and existing_key:
        raw_key = existing_key

    if not raw_key:
        # Create a fresh key
        create_key_code = """
from organisations.models import Organisation
from api_keys.models import MasterAPIKey
org = Organisation.objects.first()
key_obj, raw_key = MasterAPIKey.objects.create_key(name=f"admin-key-{int(__import__('time').time())}", organisation=org)
print(f"FRESH_KEY={raw_key}")
"""
        cmd_key = ["docker", "exec", "flagsmith-flagsmith-1", "python", "manage.py", "shell", "-c", create_key_code]
        res_key = subprocess.run(cmd_key, capture_output=True, text=True)
        for line in res_key.stdout.splitlines():
            if line.strip().startswith("FRESH_KEY="):
                raw_key = line.strip().split("=", 1)[1]

    os.makedirs(os.path.dirname(os.path.abspath(env_path)), exist_ok=True)
    with open(env_path, "w", encoding="utf-8") as f:
        f.write("FLAGSMITH_API_URL=http://localhost:8000/api/v1/\n")
        f.write(f"FLAGSMITH_MASTER_API_KEY={raw_key}\n")
        f.write(f"FLAGSMITH_PROJECT={project_name}\n")
        f.write(f"FLAGSMITH_ENV_KEY={env_key}\n")

    print(f"Bootstrap complete! Credentials written to {env_path}", flush=True)


def main():
    repo_root = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    env_path = os.path.join(repo_root, "flagsmith", "local.env")

    if not wait_for_flagsmith():
        print("Error: Flagsmith failed to become healthy within timeout", file=sys.stderr)
        sys.exit(1)

    if test_existing_credentials(env_path):
        return

    bootstrap_via_docker(env_path)


if __name__ == "__main__":
    main()
