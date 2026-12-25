#!/usr/bin/env python3
"""Extract reviewed P5 data-list table joins without executing ECU requests."""
import argparse
import hashlib
import json
from pathlib import Path
import struct

from import_ddb import DDB, fixed_records, text, variable_records


def export(db, labels, source_hash, strings_hash, variables=None, variables_hash=None):
    def label(key):
        if key >= len(labels):
            raise ValueError(f'Missing string reference {key}')
        return text(labels[key])

    # Keep row identity and all variants: duplicate keys must not be silently
    # collapsed into an arbitrary conversion or label.
    units, physical, data_ids, conditions, patterns = {}, {}, {}, {}, {}
    for index, raw in fixed_records(db, 0x0e, 24):
        label_id, value = struct.unpack_from('<II', raw)
        key = struct.unpack_from('<H', raw, 12)[0]
        patterns.setdefault(key, []).append(dict(source_row=index,
            label_id=label_id, name=label(label_id), value=value,
            exception_id=struct.unpack_from('<H', raw, 16)[0],
            exception_flag=raw[23], raw_record=raw.hex().upper()))
    for index, raw in fixed_records(db, 0x0f, 12):
        label_id, key = struct.unpack_from('<IH', raw)
        units.setdefault(key, []).append(dict(source_row=index, label_id=label_id,
            name=label(label_id), raw_record=raw.hex().upper()))
    for index, raw in fixed_records(db, 0x0d, 24):
        multiplier, divisor, offset, key, unit = struct.unpack_from('<iiiHH', raw)
        physical.setdefault(key, []).append(dict(source_row=index,
            multiplier=multiplier, divisor=divisor, offset=offset,
            sign_mode=raw[20], decimal_places=raw[21], unit_key=unit,
            unit_variants=units.get(unit, []), raw_record=raw.hex().upper()))
    for index, raw in fixed_records(db, 0x3d, 8):
        key = struct.unpack_from('<H', raw, 2)[0]
        data_ids.setdefault(key, []).append(dict(source_row=index,
            support_mode=raw[6], raw_record=raw.hex().upper()))
    for index, raw in fixed_records(db, 0x3f, 16):
        key, variable_id = struct.unpack_from('<HH', raw)
        first, last, expected = struct.unpack_from('<HHH', raw, 6)
        condition = dict(source_row=index, variable_id=variable_id,
            first_bit=first, last_bit=last, expected_value=expected,
            protocol_kind=raw[13], predicate_kind=raw[14],
            resolution='unresolved_variable', raw_record=raw.hex().upper())
        if variables is not None:
            if variable_id >= len(variables):
                raise ValueError(f'Condition row {index}: missing variable {variable_id}')
            value = variables[variable_id]
            condition['variable_bytes'] = value.hex().upper()
            # P5 support predicates use two bytes from the manufacturer-wide
            # variable table, not table zero in the ECU-specific container.
            if raw[13] == 7 and raw[14] == 0 and len(value) == 2 and first <= last and last-first < 32:
                condition.update(resolution='p5_nonzero_bits', data_id=int.from_bytes(value, 'big'))
            else:
                condition['resolution'] = 'unreviewed_predicate'
        conditions.setdefault(key, []).append(condition)

    signals = []
    for index, raw in fixed_records(db, 0x3e, 64):
        label_id = struct.unpack_from('<I', raw, 24)[0]
        key, condition = struct.unpack_from('<HH', raw, 36)
        conversion, first, last = struct.unpack_from('<HHH', raw, 42)
        did = struct.unpack_from('<H', raw, 54)[0]
        pattern = struct.unpack_from('<H', raw, 50)[0]
        if conversion not in physical:
            raise ValueError(f'Signal row {index}: missing physical record {conversion}')
        if condition and condition not in conditions:
            raise ValueError(f'Signal row {index}: missing support condition {condition}')
        if last < first:
            raise ValueError(f'Signal row {index}: reversed bit range')
        signals.append(dict(source_row=index, signal_key=key,
            label_id=label_id, name=label(label_id), data_id=did,
            first_bit=first, last_bit=last, physical_key=conversion,
            physical_variants=physical[conversion],
            data_id_variants=data_ids.get(did, []) if did else [],
            data_id_resolution='table_reference' if did in data_ids else 'unresolved_reference',
            support_condition_key=condition,
            support_condition_variants=conditions.get(condition, []) if condition else [],
            display_pattern_key=pattern,
            display_pattern_variants=patterns.get(pattern, []) if pattern else [],
            display_pattern_resolution=('none' if not pattern else
                'table_reference' if pattern in patterns else 'unresolved_reference'),
            sort_key=struct.unpack_from('<H', raw, 48)[0],
            raw_record=raw.hex().upper()))
    return dict(schema_version=1, executable=False,
        source_sha256=source_hash, expanded_strings_sha256=strings_hash,
        variables_source_sha256=variables_hash,
        scope='Shared P5 ECU database; not vehicle-specific support.',
        limitations=[
            'Support must be established from live data-ID, length and conditional checks.',
            'Physical coefficients are defaults; ECU-reported scaling can override them.',
            'Display-pattern rows preserve labels and values; runtime selection, exceptions, special numeric formats and overrides need separate validation.',
            'Source rows preserve variants; a key or a name need not identify one row.',
        ], signals=signals)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('database', type=Path)
    parser.add_argument('--strings', type=Path, required=True)
    parser.add_argument('--string-count', type=int, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--manufacturer', type=Path,
        help='manufacturer database containing the shared variable table (Toyota.ddb)')
    args = parser.parse_args()
    raw, strings = args.database.read_bytes(), args.strings.read_bytes()
    variables, variables_hash = None, None
    if args.manufacturer:
        manufacturer = args.manufacturer.read_bytes()
        table = DDB(manufacturer).table(0)
        if table.compression:
            raise ValueError('Shared variable table must be expanded separately')
        variables = variable_records(table.payload, table.count)
        variables_hash = hashlib.sha256(manufacturer).hexdigest()
    result = export(DDB(raw), variable_records(strings, args.string_count),
        hashlib.sha256(raw).hexdigest(), hashlib.sha256(strings).hexdigest(), variables, variables_hash)
    args.output.write_text(json.dumps(result, indent=2) + '\n')
    print(f"{len(result['signals'])} data-list reference rows; no executable operations")


if __name__ == '__main__':
    main()
