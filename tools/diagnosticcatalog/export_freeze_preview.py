#!/usr/bin/env python3
"""Export reviewed P5 snapshot joins and availability predicates, without ECU access."""
import argparse
import hashlib
import json
from pathlib import Path
import struct

from import_ddb import DDB, fixed_records, variable_records


def export(raw, preview, manufacturer):
    source_hash = hashlib.sha256(raw).hexdigest()
    if source_hash != preview['source_sha256']:
        raise ValueError('Snapshot and measurement source databases must match')
    variables_hash = hashlib.sha256(manufacturer).hexdigest()
    if variables_hash != preview['variables_source_sha256']:
        raise ValueError('Snapshot and measurement variable databases must match')
    table = DDB(manufacturer).table(0)
    if table.compression:
        raise ValueError('Shared variable table must be expanded separately')
    variables = variable_records(table.payload, table.count)
    db = DDB(raw)
    rows = dict(fixed_records(db, 0x3e, 64))
    data_ids = {}
    for _, row in fixed_records(db, 0x3d, 8):
        data_ids.setdefault(struct.unpack_from('<H', row, 2)[0], []).append(row)
    conditions = {}
    for index, row in fixed_records(db, 0x50, 12):
        conditions.setdefault(struct.unpack_from('<H', row)[0], []).append((index, row))
    # Explicit reviewed conversion scope; never derive snapshot IDs arithmetically.
    reviewed = {205, 211, 212, 214, 215, 252, 744, 1888, 264, 265, 266, 267,
                2, 3, 75, 76, 77, 78, 79, 80, 87, 88, 89, 90, 91, 92, 213}
    result = []
    seen = set()
    for parameter in preview['parameters']:
        if parameter['signal_key'] not in reviewed:
            continue
        row = rows[parameter['source_row']]
        key = struct.unpack_from('<H', row, 36)[0]
        live, snapshot = struct.unpack_from('<HH', row, 54)
        condition = struct.unpack_from('<H', row, 40)[0]
        bits = struct.unpack_from('<HH', row, 44)
        if key != parameter['signal_key'] or live != int(parameter['id'], 16) or not row[32] & 2 or bits != (parameter['first_bit'], parameter['last_bit']):
            raise ValueError('Snapshot source row does not match the reviewed signal')
        variants = data_ids.get(snapshot, [])
        if len(variants) != 1 or variants[0][6] not in (0, 1, 2) or not snapshot or key in seen:
            raise ValueError('Snapshot has an unresolved support mode, ID variant or duplicate signal')
        mode = variants[0][6]
        if mode == 1 and bits[1] < 8:
            raise ValueError('Snapshot mask precedes the response')
        entry = dict(id=f'{snapshot:04X}', signal_key=key,
            source_row=parameter['source_row'], support_mode=mode, condition_key=condition)
        if condition:
            matches = conditions.get(condition, [])
            if len(matches) != 1:
                raise ValueError('Snapshot condition is missing or ambiguous')
            index, predicate = matches[0]
            variable_id = struct.unpack_from('<H', predicate, 2)[0]
            first, last = struct.unpack_from('<HH', predicate, 6)
            if variable_id >= len(variables):
                raise ValueError('Snapshot condition variable is missing')
            value = variables[variable_id]
            if predicate[11] != 7 or len(value) != 2 or first > last or last-first >= 32 or value == b'\0\0':
                raise ValueError('Snapshot condition is not a reviewed P5 nonzero-bit predicate')
            entry.update(condition=dict(data_id=int.from_bytes(value, 'big'), first_bit=first, last_bit=last),
                         condition_source_row=index, condition_variable_id=variable_id)
        if selector := parameter.get('unit_lookup'):
            unit_row = rows[selector['source_row']]
            if (struct.unpack_from('<H', unit_row, 56)[0] != snapshot or
                    struct.unpack_from('<HH', unit_row, 44) != (selector['first_bit'], selector['last_bit']) or
                    struct.unpack_from('<H', unit_row, 50)[0] != selector['display_pattern_key'] or
                    not unit_row[32] & 2):
                raise ValueError('Snapshot unit selector does not match the reviewed layout')
        seen.add(key)
        result.append(entry)
    if len(result) != len(reviewed):
        raise ValueError('Missing reviewed snapshot parameters')
    return dict(schema_version=2, source_sha256=source_hash, variables_source_sha256=variables_hash, parameters=result)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('database', type=Path)
    p.add_argument('--preview', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--manufacturer', type=Path, required=True)
    args = p.parse_args()
    result = export(args.database.read_bytes(), json.loads(args.preview.read_text()), args.manufacturer.read_bytes())
    args.output.write_text(json.dumps(result, indent=2) + '\n')
    print(f"{len(result['parameters'])} reviewed snapshot joins")


if __name__ == '__main__':
    main()
