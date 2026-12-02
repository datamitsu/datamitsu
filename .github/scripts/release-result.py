"""Decide promotion from mandatory destination outcomes, not a green aggregate."""

import json
import os
import sys

COMMON = {"npm", "images", "parser"}
TAGGED = COMMON | {"images-dockerhub", "github-release", "pypi", "rubygems"}
ALL = TAGGED | {"setup-action", "install-manifests", "editor"}
ROUTES = {
    "verify": set(),
    "unstable": COMMON,
    "prerelease": COMMON | {"github-release"},
    "rc": TAGGED,
    "stable": ALL,
}


def check(mode, results):
    expected = ROUTES[mode]
    prerequisites = {
        "plan": "success",
        "build": "success",
        "admit": "success",
    }
    wanted = {
        name: "success" if name in expected else "skipped" for name in ALL
    } | prerequisites
    actual = {name: data["result"] for name, data in results.items()}
    if actual != wanted:
        incomplete = [
            f"{name}: expected {wanted.get(name)}, got {actual.get(name)}"
            for name in sorted(wanted.keys() | actual.keys())
            if actual.get(name) != wanted.get(name)
        ]
        raise ValueError("Promotion held. " + "; ".join(incomplete))


if __name__ == "__main__":
    check(sys.argv[1], json.loads(os.environ["RESULTS"]))
