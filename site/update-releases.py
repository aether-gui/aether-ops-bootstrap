#!/usr/bin/env python3
"""Update the site's releases.json with a new or updated release entry.

Designed to run on the CI runner after publishing artifacts. Reads the
current releases.json from the dist site via SSH, merges in the new
entry, and writes it back.

Usage:
  python3 site/update-releases.py \
    --dist-host "$DIST_HOST" \
    --site-root /var/www/tools.jointpathfinding.com/aether-ops \
    --type iso \
    --version 2026.12.02.1 \
    --channel dev \
    --sha256 abc123... \
    --size "7.4 GB" \
    --filename "aether-ops-2026.12.02.1-amd64.iso" \
    --download "downloads/iso/2026.12.02.1/aether-ops-2026.12.02.1-amd64.iso" \
    --checksum "downloads/iso/2026.12.02.1/aether-ops-2026.12.02.1-amd64.iso.sha256" \
    --bootstrap-version 2026.12.02.dev \
    --base-ubuntu 24.04.2 \
    --latest
"""
import argparse
import json
import subprocess
import sys
from datetime import datetime, timezone


def ssh_read(host, path):
    r = subprocess.run(
        ["ssh", host, f"cat {path}"],
        capture_output=True, text=True
    )
    if r.returncode != 0:
        return None
    return r.stdout


def ssh_write(host, path, content):
    subprocess.run(
        ["ssh", host, f"cat > {path}"],
        input=content, text=True, check=True
    )


def main():
    p = argparse.ArgumentParser(description="Update site releases.json")
    p.add_argument("--dist-host", required=True)
    p.add_argument("--site-root", required=True)
    p.add_argument("--type", required=True, choices=["iso", "bundle"])
    p.add_argument("--version", required=True)
    p.add_argument("--channel", required=True, choices=["dev", "release"])
    p.add_argument("--sha256", required=True)
    p.add_argument("--size", required=True)
    p.add_argument("--filename", required=True)
    p.add_argument("--download", required=True)
    p.add_argument("--checksum", required=True)
    p.add_argument("--bootstrap-version", default="")
    p.add_argument("--base-ubuntu", default="")
    p.add_argument("--latest", action="store_true")
    p.add_argument("--change", action="append", default=[],
                   help="Change description (repeatable)")
    p.add_argument("--component", action="append", default=[],
                   help="Component in key=value format (repeatable)")
    p.add_argument("--supply-chain", action="append", default=[],
                   help="Supply chain artifact in label=path format (repeatable)")
    args = p.parse_args()

    json_path = f"{args.site_root}/assets/releases.json"
    raw = ssh_read(args.dist_host, json_path)
    if raw:
        data = json.loads(raw)
    else:
        data = {"releases": []}

    releases = data.get("releases", [])

    entry = {
        "version": args.version,
        "type": args.type,
        "channel": args.channel,
        "date": datetime.now(timezone.utc).strftime("%Y-%m-%d"),
        "size": args.size,
        "filename": args.filename,
        "download": args.download,
        "checksum": args.checksum,
        "sha256": args.sha256,
        "components": {},
        "changes": [],
    }

    if args.bootstrap_version:
        entry["bootstrap"] = args.bootstrap_version
    if args.base_ubuntu:
        entry["base_ubuntu"] = args.base_ubuntu

    for comp in args.component:
        k, _, v = comp.partition("=")
        if k and v:
            entry["components"][k] = v

    for change in args.change:
        entry["changes"].append({"text": change})

    supply_chain = []
    for sc in args.supply_chain:
        label, _, path = sc.partition("=")
        if label and path:
            supply_chain.append({"label": label, "path": path})
    if supply_chain:
        entry["supply_chain"] = supply_chain

    if args.latest:
        for r in releases:
            if r.get("type") == args.type:
                r.pop("latest", None)
        entry["latest"] = True

    idx = next(
        (i for i, r in enumerate(releases)
         if r.get("version") == args.version and r.get("type") == args.type),
        None,
    )
    if idx is not None:
        releases[idx] = entry
    else:
        same_type = [i for i, r in enumerate(releases) if r.get("type") == args.type]
        if same_type:
            releases.insert(same_type[0], entry)
        else:
            releases.append(entry)

    data["releases"] = releases
    out = json.dumps(data, indent=2) + "\n"
    ssh_write(args.dist_host, json_path, out)
    print(f"Updated {json_path}: {args.type} {args.version} ({args.channel})")


if __name__ == "__main__":
    main()
