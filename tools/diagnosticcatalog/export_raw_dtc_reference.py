#!/usr/bin/env python3
"""Export raw DTC keys from a Techstream DDB without guessing descriptions."""
from __future__ import annotations

import argparse
import hashlib
import json
import struct
from pathlib import Path

try:
    from import_ddb import DDB, fixed_records
except ModuleNotFoundError:
    from tools.diagnosticcatalog.import_ddb import DDB, fixed_records


def dtc_id(key: int) -> str:
    if not 0 <= key <= 0xFFFFFF:
        raise ValueError("DTC key exceeds three bytes")
    hi, lo, ftb = key >> 16, (key >> 8) & 0xFF, key & 0xFF
    return f"{'PCBU'[hi >> 6]}{(hi >> 4) & 3}{hi & 15:X}{lo:02X}-{ftb:02X}"


def export(path: Path, module: str) -> dict:
    raw = path.read_bytes()
    records = []
    for index, record in fixed_records(DDB(raw), 0x41, 68):
        key, name, division, comment = struct.unpack_from("<4I", record, 44)
        records.append({
            "source_row": index,
            "id": dtc_id(key),
            "key": key,
            "label_ids": [name, division, comment],
            "raw_record": record.hex().upper(),
        })
    return {
        "schema_version": 1,
        "executable": False,
        "module": module,
        "source_file": path.name,
        "source_sha256": hashlib.sha256(raw).hexdigest(),
        "scope": "Raw DTC key inventory from a Techstream database; descriptions and applicability remain unresolved.",
        "records": records,
        "limitations": [
            "Label IDs require the matching expanded language table.",
            "A raw DTC row does not establish that the connected vehicle supports or reports the fault.",
            "No record authorizes reading, clearing, writing, or active-test execution.",
        ],
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("database", type=Path)
    parser.add_argument("--module", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    args.output.write_text(json.dumps(export(args.database, args.module), indent=2) + "\n")


if __name__ == "__main__":
    main()
