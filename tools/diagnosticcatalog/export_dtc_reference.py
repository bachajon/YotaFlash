#!/usr/bin/env python3
"""Export P5 DTC descriptions as reference data, never executable operations."""
import argparse
import hashlib
import json
from pathlib import Path
import struct

try:
    from import_ddb import DDB, fixed_records, text, variable_records
except ModuleNotFoundError:
    from tools.diagnosticcatalog.import_ddb import DDB, fixed_records, text, variable_records


def dtc_id(key):
    if not 0 <= key <= 0xffffff:
        raise ValueError('DTC key exceeds three bytes')
    hi, lo, ftb = key >> 16, (key >> 8) & 255, key & 255
    return f'{"PCBU"[hi >> 6]}{(hi >> 4) & 3}{hi & 15:X}{lo:02X}-{ftb:02X}'


def export(db, labels, source_hash, strings_hash, module):
    if not module or any(ch not in 'abcdefghijklmnopqrstuvwxyz0123456789_-' for ch in module):
        raise ValueError('Module must be a lowercase identifier')

    def label(key):
        if key >= len(labels):
            raise ValueError(f'Missing string reference {key}')
        return text(labels[key])

    records = []
    for index, raw in fixed_records(db, 0x41, 68):
        key, name, division, comment = struct.unpack_from('<4I', raw, 44)
        identifier = dtc_id(key)
        signature = text(raw[:44])
        if signature != identifier.replace('-', ''):
            raise ValueError(f'DTC row {index}: signature does not match its numeric key')
        # Preserve every row, including conditional variants of a shared key.
        # Applicability has not been reconstructed, so a consumer must not
        # pick the first duplicate or treat a conditional row as universal.
        records.append(dict(source_row=index, id=identifier, key=key,
            name=label(name), failure_type=label(division), comment=label(comment),
            label_ids=[name, division, comment],
            display_enabled=bool(raw[64]),
            exception_id=struct.unpack_from('<H', raw, 60)[0],
            exception_flag=raw[66], raw_bytes_62_65=raw[62:66].hex().upper(),
            raw_record=raw.hex().upper()))
    masks = []
    for index, raw in fixed_records(db, 0x42, 12):
        masks.append(dict(source_row=index, key=struct.unpack_from('<I', raw)[0],
            secondary_key=struct.unpack_from('<H', raw, 4)[0],
            exception_id=struct.unpack_from('<H', raw, 6)[0], exception_flag=raw[10],
            match_mask=raw[8], match_value=raw[9], raw_record=raw.hex().upper()))
    return dict(schema_version=1, executable=False, module=module,
        source_sha256=source_hash, expanded_strings_sha256=strings_hash,
        scope='Shared P5 description reference; not a list of supported vehicle faults.',
        limitations=[
            'Exact three-byte keys include the failure type; base-code matches are insufficient.',
            'Duplicate or conditional descriptions require unresolved applicability selection.',
            'A description does not establish a fault, its status, or freeze-frame availability.',
            'Status rows encode (status & match_mask) == match_value; category applicability remains separate.',
        ], records=records, status_masks=masks)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('database', type=Path)
    parser.add_argument('--module', required=True,
                        help='lowercase reference identifier for the P5 database')
    parser.add_argument('--strings', type=Path, required=True)
    parser.add_argument('--string-count', type=int, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    raw, strings = args.database.read_bytes(), args.strings.read_bytes()
    result = export(DDB(raw), variable_records(strings, args.string_count),
        hashlib.sha256(raw).hexdigest(), hashlib.sha256(strings).hexdigest(), args.module)
    args.output.write_text(json.dumps(result, indent=2, ensure_ascii=False) + '\n')
    print(f"{len(result['records'])} {args.module} DTC reference rows; no executable operations")


if __name__ == '__main__':
    main()
