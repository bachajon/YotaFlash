#!/usr/bin/env python3
"""Export the complete P5 ECU-category reference from Toyota.ddb.

This is a read-only catalog exporter. It does not infer CAN addresses and does
not produce executable diagnostic commands.
"""
from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path

from import_ddb import DDB, categories, variable_records


def export(path: Path, strings: Path, string_count: int) -> dict:
    raw = path.read_bytes()
    database = DDB(raw)
    all_categories = categories(database, variable_records(strings.read_bytes(), string_count))
    p5 = [record for record in all_categories if record.get("protocol_code") == 20]
    return {
        "schema_version": 1,
        "executable": False,
        "source_file": path.name,
        "source_sha256": hashlib.sha256(raw).hexdigest(),
        "source_total_ecu_categories": len(all_categories),
        "source_p5_category_count": len(p5),
        "scope": "Complete P5 ECU-category records exported from the manufacturer database. Names and database associations are references only; no route or request is implied.",
        "categories": p5,
        "limitations": [
            "ECU numbers are database identities and are not CAN addresses.",
            "No record authorizes probing, writing, clearing, or active-test execution.",
        ],
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("database", type=Path)
    parser.add_argument("--strings", type=Path, required=True)
    parser.add_argument("--string-count", type=int, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    args.output.write_text(json.dumps(export(args.database, args.strings, args.string_count), indent=2, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
