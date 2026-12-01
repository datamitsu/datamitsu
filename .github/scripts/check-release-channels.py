#!/usr/bin/env python3
"""Check every npm channel before any publisher receives write permissions."""

import runpy
import sys
from pathlib import Path

P = runpy.run_path(str(Path(__file__).with_name("promote-npm-unstable.py")))


def check(mode, version, fetch=None):
    if mode not in {"stable", "rc", "unstable", "prerelease"}:
        raise ValueError("unsupported publication mode")
    fetch = fetch or P["CHECK"].build_opener(P["CHECK"].RejectRedirect()).open
    names = [f"@datamitsu/{Path(file).stem}" for file in P["CHECK"].archive_names()]
    if mode in {"stable", "rc"}:
        target = P["_stable_version"](version)
        if target is None or target[1] != (mode == "rc"):
            raise ValueError("invalid release version")
        for name in names:
            latest, nxt = P["stable_tag"](name, fetch)
            stable = P["_stable_version"](latest)
            rc = P["_stable_version"](nxt)
            if not stable or stable[1] or (mode == "stable" and stable > target):
                raise ValueError(f"unknown or newer latest for {name}: {latest}")
            if mode == "rc" and (not rc or not rc[1]) and not P["preview_order"](nxt):
                raise ValueError(f"unknown next for {name}: {nxt}")
            if mode == "rc" and rc and rc > target:
                raise ValueError(f"newer RC for {name}: {nxt}")
        return
    channel = "unstable" if mode == "unstable" else "next"
    pointers = {name: P["unstable_tag"](name, fetch, channel) for name in names}
    if mode == "unstable" and any(
        P["LEGACY"].fullmatch(current or "") for current in pointers.values()
    ):
        if set(pointers.values()) != {P["CUTOVER"]}:
            raise ValueError(
                "The nine unstable tags do not match the confirmed cutover"
            )
        return
    if mode == "prerelease" and P["retained_rc"](pointers):
        return
    order = P["candidate_order"]()
    uniform = len(set(pointers.values())) == 1
    orders = {}
    for name, current in pointers.items():
        prefix = "0.0.0-" + ("unstable" if mode == "unstable" else "preview") + "."
        if not current or not current.startswith(prefix):
            raise ValueError(f"unknown {channel} pointer for {name}: {current}")
        if current not in orders:
            orders[current] = P["resolve_run_order"](current, fetch, reconciled=uniform)
        prior = orders[current]
        if (
            prior[0] != order[0]
            or prior > order
            or (prior == order and current != version)
        ):
            raise ValueError(f"cannot advance {name} from {current}")


if __name__ == "__main__":
    check(*sys.argv[1:])
