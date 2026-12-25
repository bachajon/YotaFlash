#!/usr/bin/env python3
"""Read diagnostic database structure and ECU category facts, without executing commands.

Compressed tables must be expanded separately through the installed vendor API.
This importer does not decrypt data, load vendor code, or connect to an adapter.
"""
from __future__ import annotations
import argparse
from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import struct


@dataclass(frozen=True)
class Table:
    kind: int
    compression: int
    count: int
    offset: int
    payload: bytes


class DDB:
    def __init__(self, data: bytes):
        if len(data) < 36 or data[10:28] != b'DiagTool DataCtrl\x00':
            raise ValueError('Not a supported diagnostic database header')
        self.kind = data[8]
        slots = data[9]
        first = 36 + slots * 4
        if len(data) < first:
            raise ValueError('Truncated directory')
        self.tables: list[Table] = []
        offset = first
        while offset < len(data):
            if offset + 10 > len(data):
                raise ValueError('Truncated table header')
            kind, compression, count, size = struct.unpack_from('<BBII', data, offset)
            end = offset + 10 + size
            if end > len(data) or compression not in (0, 1):
                raise ValueError('Invalid table bounds or compression kind')
            self.tables.append(Table(kind, compression, count, offset, data[offset+10:end]))
            offset = end
        locations = {table.offset: table.kind for table in self.tables}
        for slot in range(slots):
            target = struct.unpack_from('<I', data, 36 + slot * 4)[0]
            if target and locations.get(target) != slot:
                raise ValueError(f'Directory slot {slot} does not reference its table')

    def table(self, kind: int) -> Table:
        matches = [table for table in self.tables if table.kind == kind]
        if len(matches) != 1:
            raise ValueError(f'Table {kind:02X}: expected one segment, got {len(matches)}')
        return matches[0]


def variable_records(data: bytes, count: int) -> list[bytes]:
    start = count * 6
    if count < 0 or start > len(data):
        raise ValueError('Truncated variable-record index')
    records = [b'']  # Native record IDs are one based; zero means no value.
    for index in range(count):
        offset, length = struct.unpack_from('<IH', data, index * 6)
        if offset + length > len(data) - start:
            raise ValueError(f'Variable record {index+1} exceeds payload')
        records.append(data[start+offset:start+offset+length])
    return records


def text(data: bytes) -> str:
    if len(data) % 2:
        raise ValueError('Odd UTF-16 field length')
    return data.decode('utf-16-le').split('\x00', 1)[0]


def categories(db: DDB, labels: list[bytes]) -> list[dict]:
    table = db.table(0x10)
    if table.compression or len(table.payload) != table.count * 76:
        raise ValueError('Unsupported ECU category layout')
    result = []
    seen = set()
    for index in range(table.count):
        row = table.payload[index*76:(index+1)*76]
        label, unresolved, number, protocol = struct.unpack_from('<IIII', row, 60)
        if label >= len(labels) or number in seen:
            raise ValueError('Invalid category label or duplicate ECU number')
        seen.add(number)
        result.append(dict(ecu_number=number, name=text(labels[label]),
                           database_file=text(row[:40]), short_name=text(row[40:60]),
                           label_id=label, protocol_code=protocol,
                           unresolved_field_64=unresolved))
    return result


def fixed_records(db: DDB, kind: int, width: int):
    table = db.table(kind)
    if table.compression or len(table.payload) != table.count * width:
        raise ValueError(f'Unsupported table {kind:02X} record layout')
    for index in range(table.count):
        yield index, table.payload[index*width:(index+1)*width]


def communication_frames(db: DDB) -> dict:
    """Resolve frame variables, preserving empty masks and default entries."""
    variable = db.table(0)
    if variable.compression:
        raise ValueError('Compressed variable table requires separate expansion')
    values = variable_records(variable.payload, variable.count)
    frames = {}
    for index, row in fixed_records(db, 0x11, 8):
        key, request, mask, expected = struct.unpack('<4H', row)
        if key in frames or max(request, mask, expected) >= len(values):
            raise ValueError('Duplicate frame key or invalid variable reference')
        frames[key] = dict(source_row=index, request=values[request].hex().upper(),
                           receive_mask=values[mask].hex().upper(),
                           receive_check=values[expected].hex().upper(),
                           variable_ids=[request, mask, expected])
    return frames


def attach_connection_checks(db: DDB, candidates: list[dict]) -> None:
    """Join discovery references without treating protocol defaults as requests.

    Installing-ECU offsets 8/10/19 feed ConnectCheck's frame, settings and bus
    arguments. Empty frame zero delegates to the protocol layer; it does not
    establish TesterPresent, a route, or even a live reply on its own.
    """
    frames = communication_frames(db)
    settings = {}
    for index, row in fixed_records(db, 0x1d, 16):
        key = struct.unpack_from('<H', row, 10)[0]
        if key in settings:
            raise ValueError('Duplicate communication settings key')
        settings[key] = dict(source_row=index,
                             send_timeout_raw=struct.unpack_from('<I', row)[0],
                             receive_timeout_raw=struct.unpack_from('<I', row, 4)[0],
                             retry_count=row[14], raw_record=row.hex().upper())
    # Resolve everything before mutating the input, so a broken join cannot
    # leave a caller with a partially annotated catalog.
    resolved = []
    for vehicle in candidates:
        for group in vehicle['groups']:
            for ecu in group['candidates']:
                raw = bytes.fromhex(ecu['unresolved_bytes_8_21'])
                if len(raw) != 14:
                    raise ValueError('Invalid installing-ECU field span')
                frame_key, settings_key = struct.unpack_from('<HH', raw)
                if frame_key not in frames or settings_key not in settings:
                    raise ValueError('Missing connection frame or communication settings')
                frame = frames[frame_key]
                resolved.append((ecu, dict(frame_key=frame_key, settings_key=settings_key,
                    bus_id=raw[11], mode='explicit_frame' if frame['request'] else 'protocol_default',
                    frame=dict(frame), settings=dict(settings[settings_key]))))
    for ecu, connection in resolved:
        ecu['connection_check'] = connection


def vehicle_candidates(db: DDB, labels: list[bytes], model: str) -> list[dict]:
    """Export candidate joins, never a claim that modules are fitted/responding.

    Keys and widths are verified against KgpDataCtrl table lookup methods.
    Unresolved fields are retained by byte offset rather than assigned meanings.
    Vehicle keys still require model/year/options resolution before live use.
    """
    def label_name(identifier):
        if identifier >= len(labels):
            raise ValueError(f'Unknown label {identifier}')
        return text(labels[identifier])

    selected = {}
    for index, row in fixed_records(db, 0x2b, 12):
        label, key = struct.unpack_from('<IH', row)
        name = label_name(label)
        if name.casefold() == model.casefold():
            if key in selected:
                raise ValueError(f'Duplicate vehicle key {key}')
            selected[key] = dict(vehicle_key=key, name=name, source_row=index,
                                 unresolved_bytes_6_11=row[6:].hex(), groups=[])

    groups = {}
    for index, row in fixed_records(db, 0x05, 12):
        label, key, group = struct.unpack_from('<IHH', row)
        if key in selected:
            item = dict(group_key=group, name=label_name(label), source_row=index,
                        group_type=row[11], unresolved_bytes_8_10=row[8:11].hex(),
                        candidates=[])
            selected[key]['groups'].append(item)
            groups.setdefault(group, []).append(item)

    known = {item['ecu_number']: item for item in categories(db, labels)}
    for index, row in fixed_records(db, 0x2c, 24):
        label, group, ecu = struct.unpack_from('<IHH', row)
        if group not in groups:
            continue
        if ecu not in known:
            raise ValueError(f'Candidate references unknown ECU {ecu}')
        item = dict(ecu_number=ecu, name=label_name(label), source_row=index,
                    database_file=known[ecu]['database_file'],
                    category_protocol_code=known[ecu]['protocol_code'],
                    unresolved_bytes_8_21=row[8:22].hex(),
                    ordering_key=struct.unpack_from('<H', row, 22)[0])
        for parent in groups[group]:
            parent['candidates'].append(item.copy())
    return list(selected.values())


def vehicle_configurations(db: DDB, labels: list[bytes], model: str) -> list[dict]:
    """Resolve named VIN-decision selections and their option tree leaves.

    This does not implement VIN matching: protocol-dependent VIN selection and
    runtime option exclusions still require oracle validation.
    """
    def label_name(identifier):
        if identifier >= len(labels):
            raise ValueError(f'Unknown label {identifier}')
        return text(labels[identifier])

    names = {}
    for _, row in fixed_records(db, 0x2e, 12):
        label, category, key = struct.unpack_from('<IHH', row)
        if (category, key) in names:
            raise ValueError('Duplicate vehicle selection label')
        names[category, key] = label_name(label)

    options = {}
    for index, row in fixed_records(db, 0x2a, 16):
        label, root, level, choice, vehicle, next_level, unresolved = struct.unpack('<I6H', row)
        options.setdefault((root, level), []).append(dict(
            name=label_name(label), root=root, level=level, choice=choice,
            vehicle_key=vehicle, next_level=next_level, unresolved=unresolved, source_row=index))

    def leaves(root, level=1, visited=()):
        if level in visited or len(visited) > 32:
            raise ValueError('Cyclic or excessively deep vehicle option tree')
        rows = options.get((root, level), [])
        if not rows:
            raise ValueError(f'Missing option tree {root}/{level}')
        for row in rows:
            if row['unresolved'] or bool(row['vehicle_key']) == bool(row['next_level']):
                raise ValueError('Unsupported option-tree leaf/branch')
            option = {key: row[key] for key in ('name', 'root', 'level', 'choice', 'source_row')}
            if row['vehicle_key']:
                yield row['vehicle_key'], [option]
            else:
                for key, path in leaves(root, row['next_level'], visited+(level,)):
                    yield key, [option]+path

    candidates = {v['vehicle_key']: v for v in vehicle_candidates(db, labels, model)}
    selected = {}
    for index, row in fixed_records(db, 0x3b, 32):
        brand, car, year, engine, root, vehicle = struct.unpack_from('<6H', row, 4)
        if names.get((2, car), '').casefold() != model.casefold():
            continue
        base = dict(make=names[1, brand], model=names[2, car], year=names[3, year], engine=names[4, engine])
        if bool(root) == bool(vehicle):
            raise ValueError('Ambiguous VIN decision destination')
        paths = [(vehicle, [])] if vehicle else list(leaves(root))
        for key, path in paths:
            if key not in candidates:
                raise ValueError(f'Unknown vehicle key {key} in option tree')
            fingerprint = (key, tuple(base.values()), tuple((p['root'], p['level'], p['choice']) for p in path))
            if fingerprint not in selected:
                selected[fingerprint] = dict(vehicle_key=key, **base, options=path,
                                             vin_decision_rows=[], group_keys=[g['group_key'] for g in candidates[key]['groups']])
            selected[fingerprint]['vin_decision_rows'].append(index)
    return list(selected.values())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('database', type=Path)
    parser.add_argument('--strings', type=Path, help='Expanded M_English table payload')
    parser.add_argument('--string-count', type=int)
    parser.add_argument('--model', help='Include reference candidate groups for this exact model name')
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    raw = args.database.read_bytes()
    db = DDB(raw)
    result = dict(schema_version=1, source_file=args.database.name,
                  source_sha256=hashlib.sha256(raw).hexdigest(), database_kind=db.kind,
                  tables=[dict(kind=t.kind, compression=t.compression, count=t.count,
                               offset=t.offset, stored_size=len(t.payload)) for t in db.tables])
    if args.strings:
        if not args.string_count:
            parser.error('--strings requires --string-count')
        expanded = args.strings.read_bytes()
        labels = variable_records(expanded, args.string_count)
        result['expanded_strings_sha256'] = hashlib.sha256(expanded).hexdigest()
        result['ecu_categories'] = categories(db, labels)
        if args.model:
            result['vehicle_candidates'] = vehicle_candidates(db, labels, args.model)
            attach_connection_checks(db, result['vehicle_candidates'])
            result['vehicle_configurations'] = vehicle_configurations(db, labels, args.model)
            result['candidate_scope'] = 'Reference only; named database selections are resolved, but runtime VIN matching, option exclusions and live presence are not established.'
    elif args.model:
        parser.error('--model requires --strings')
    args.output.write_text(json.dumps(result, indent=2, ensure_ascii=False)+'\n')
    print(f'{len(db.tables)} table segments; {len(result.get("ecu_categories", []))} ECU categories')


if __name__ == '__main__':
    main()
