#!/usr/bin/env python3
"""Classify short UDS writes in a J2534 text log without executing them.

This deliberately reports evidence boundaries rather than inferring an active
test from service 0x31. In Toyota captures, 31 01 10 03 is the flash-loader
transition and must remain separate from active-test records.
"""
from __future__ import annotations

import argparse
import json
import re
from pathlib import Path

WRITE = re.compile(r"(?P<time>\d\d:\d\d:\d\d\.\d+).*PassThruWriteMsgs:.*size (?P<size>\d+) \[(?P<bytes>[^]]+)\]")


def classify(path: Path) -> dict:
    lines = path.read_text(errors="replace").splitlines()
    records = []
    for index, line in enumerate(lines):
        match = WRITE.search(line)
        if not match:
            continue
        raw = bytes.fromhex(match.group("bytes"))
        # WiCAN J2534 log records carry four transport/header bytes before UDS.
        if len(raw) < 5:
            continue
        payload = raw[4:]
        # Long records are transfer payloads, not standalone UDS requests.
        if len(payload) > 16:
            records.append((index, match, payload, True))
            continue
        records.append((index, match, payload, False))
    events = []
    for index, match, payload, _ in records:
        if len(payload) > 16:
            continue
        if payload[:4] == bytes.fromhex("31 01 10 03"):
            transfer_evidence = any(long_record and later > index and later <= index + 300
                                    for later, _, _, long_record in records)
            events.append({"time": match.group("time"), "service": "31", "payload": payload.hex(" ").upper(),
                           "classification": "flash-loader-transition" if transfer_evidence else "unresolved-routine-control",
                           "transfer_evidence": transfer_evidence, "executable": False})
        elif payload[:1] == b"\x31":
            events.append({"time": match.group("time"), "service": "31", "payload": payload.hex(" ").upper(),
                           "classification": "unresolved-routine-control", "executable": False})
    return {"schema_version": 1, "executable": False, "source_file": path.name,
            "events": events,
            "active_test_lifecycle_proven": False,
            "limitations": ["Text J2534 records do not establish semantic routine identity.",
                            "31 01 10 03 is classified as a loader transition only when followed by transfer evidence within 300 log records.",
                            "No event authorizes sending a request."]}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("log", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    args.output.write_text(json.dumps(classify(args.log), indent=2) + "\n")


if __name__ == "__main__":
    main()
