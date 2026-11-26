#!/usr/bin/env python3
"""
Generates a Kubernetes Secret for Flagsmith credentials from a local env file or args.
Never hardcodes secrets. Output can be piped to `kubectl apply -f -`.
"""

import argparse
import base64
import os
import sys

def parse_env_file(path):
    env_vars = {}
    if not os.path.exists(path):
        return env_vars
    with open(path, "r", encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            env_vars[k.strip()] = v.strip()
    return env_vars

def main():
    parser = argparse.ArgumentParser(description="Create Kubernetes Secret for Flagsmith")
    parser.add_argument("--env-file", default="flagsmith/local.env", help="Path to env file")
    parser.add_argument("--name", default="flagsmith-credentials", help="Secret name")
    parser.add_argument("--namespace", default="default", help="Secret namespace")
    parser.add_argument("--key", default="apiKey", help="Secret data key")
    parser.add_argument("--api-key", default=None, help="Explicit API key override")
    args = parser.parse_args()

    api_key = args.api_key
    if not api_key:
        env_vars = parse_env_file(args.env_file)
        api_key = env_vars.get("FLAGSMITH_MASTER_API_KEY")

    if not api_key:
        print(f"Error: API key not found in {args.env_file} and not passed via --api-key", file=sys.stderr)
        sys.exit(1)

    encoded_key = base64.b64encode(api_key.encode("utf-8")).decode("utf-8")

    manifest = f"""apiVersion: v1
kind: Secret
metadata:
  name: {args.name}
  namespace: {args.namespace}
type: Opaque
data:
  {args.key}: {encoded_key}
"""
    print(manifest)

if __name__ == "__main__":
    main()
