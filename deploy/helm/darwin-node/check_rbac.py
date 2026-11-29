#!/usr/bin/env python3
"""Render the darwin-node chart and check the skew-cordon node verbs.

The supervisor version-skew cordon JSON-patches the Node object
(spec.unschedulable and darwin-node.io/cordoned-by), not nodes/status.
The ServiceAccount ClusterRole therefore needs patch and update on
nodes. rbac.identity=node still renders no bindings: that identity is
authorized by the API server's Node authorizer.

Requires helm 3 on PATH (or ~/.local/bin).
"""

import os
import subprocess
import sys

try:
    import yaml
except ImportError:
    sys.stderr.write("PyYAML is required\n")
    sys.exit(2)

CHART = os.path.dirname(os.path.abspath(__file__))
NODE_VERBS = {"get", "create", "update", "patch"}
STATUS_VERBS = {"update", "patch"}
RBAC_KINDS = {"ClusterRole", "Role", "ClusterRoleBinding", "RoleBinding"}


def helm_bin():
    for path in os.environ.get("PATH", "").split(os.pathsep):
        candidate = os.path.join(path, "helm")
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    local = os.path.expanduser("~/.local/bin/helm")
    if os.path.isfile(local) and os.access(local, os.X_OK):
        return local
    sys.stderr.write("helm 3 is not on PATH\n")
    sys.exit(2)


def run(args, check=True):
    proc = subprocess.run(
        [helm_bin(), *args],
        cwd=CHART,
        text=True,
        capture_output=True,
    )
    if check and proc.returncode != 0:
        sys.stderr.write(proc.stdout)
        sys.stderr.write(proc.stderr)
        raise SystemExit(f"helm {' '.join(args)} exited {proc.returncode}")
    return proc


def docs(text):
    out = []
    for doc in yaml.safe_load_all(text):
        if isinstance(doc, dict) and doc.get("kind"):
            out.append(doc)
    return out


def rule(rules, resource):
    hits = [r for r in rules if resource in (r.get("resources") or [])]
    if len(hits) != 1:
        raise SystemExit(f"want exactly one {resource} rule, found {len(hits)}: {hits}")
    hit = hits[0]
    if hit.get("resources") != [resource]:
        raise SystemExit(f"{resource} rule resources {hit.get('resources')}")
    groups = hit.get("apiGroups") or []
    if groups != [""]:
        raise SystemExit(f"{resource} apiGroups {groups}")
    return set(hit.get("verbs") or [])


def main():
    run(["lint", CHART])

    default = docs(run(["template", "darwin-node", CHART]).stdout)
    leaked = [d["kind"] for d in default if d["kind"] in RBAC_KINDS]
    if leaked:
        raise SystemExit(f"rbac.identity=node rendered {leaked}")

    empty = run(
        [
            "template",
            "darwin-node",
            CHART,
            "--set",
            "rbac.identity=serviceaccount",
            "--set",
            "rbac.namespaces=",
        ],
        check=False,
    )
    blob = empty.stdout + empty.stderr
    if empty.returncode == 0 or "rbac.namespaces" not in blob:
        raise SystemExit(f"empty namespaces should fail closed, got {empty.returncode}: {blob}")

    rendered = docs(
        run(
            [
                "template",
                "darwin-node",
                CHART,
                "--set",
                "rbac.identity=serviceaccount",
                "--set",
                "rbac.namespaces={build,ci}",
            ]
        ).stdout
    )
    roles = [d for d in rendered if d.get("kind") == "ClusterRole"]
    if len(roles) != 1:
        raise SystemExit(f"want one ClusterRole, found {len(roles)}")
    rules = roles[0].get("rules") or []
    nodes = rule(rules, "nodes")
    if nodes != NODE_VERBS:
        raise SystemExit(
            "nodes verbs %s, want %s (skew cordon JSON-patches the node object, not nodes/status)"
            % (sorted(nodes), sorted(NODE_VERBS))
        )
    status = rule(rules, "nodes/status")
    if status != STATUS_VERBS:
        raise SystemExit(f"nodes/status verbs {sorted(status)}, want {sorted(STATUS_VERBS)}")
    print("ok: nodes %s; nodes/status %s" % (sorted(nodes), sorted(status)))


if __name__ == "__main__":
    main()
