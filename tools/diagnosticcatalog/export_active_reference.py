#!/usr/bin/env python3
"""Export routine-table records as a non-executable diagnostic reference."""
import argparse
import hashlib
import json
from pathlib import Path
from import_ddb import DDB, fixed_records

def export(path: Path, strings: Path | None = None, string_count: int | None = None):
    raw = path.read_bytes()
    db = DDB(raw)
    tables = []
    for kind, width in ((0x47, 64), (0x48, 12)):
        rows = []
        for source_row, record in fixed_records(db, kind, width):
            row = {"source_row": source_row, "raw_record": record.hex().upper()}
            # These are deliberately labelled storage fields, not inferred
            # semantic identifiers. They make later trace correlation possible.
            row["u16_le"] = [int.from_bytes(record[i:i+2], "little") for i in range(0, len(record), 2)]
            rows.append(row)
        tables.append({"table": f"0x{kind:02X}", "record_width": width, "records": rows})
    result = {"schema_version": 1, "executable": False,
            "source_file": path.name,
            "source_sha256": hashlib.sha256(raw).hexdigest(),
            "scope": "P5 routine database records; storage fields only, not executable operations.",
            "limitations": ["Routine names and request semantics are unresolved.",
                            "Raw fields must be correlated with a complete native trace.",
                            "No row authorizes sending a request."], "tables": tables}
    if strings is not None:
        if string_count is None:
            raise ValueError('string_count is required with strings')
        expanded = strings.read_bytes()
        result["expanded_strings_sha256"] = hashlib.sha256(expanded).hexdigest()
        result["expanded_string_count"] = string_count
        result["label_resolution"] = "The expanded string table is provenance only; routine row label fields are not inferred."
    return result

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("database", type=Path)
    parser.add_argument("--strings", type=Path)
    parser.add_argument("--string-count", type=int)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    args.output.write_text(json.dumps(export(args.database, args.strings, args.string_count), indent=2) + "\n")

if __name__ == "__main__":
    main()
