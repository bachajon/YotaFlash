#!/usr/bin/env python3
"""Export reviewed diagnostic initialization routes; never send requests."""
import argparse
import hashlib
import json
from pathlib import Path
import struct

from import_ddb import DDB, communication_frames, fixed_records


def export(db, configurations, source_hash):
    if source_hash != configurations['source_sha256']:
        raise ValueError('Configurations and routing database have different sources')
    selected = {}
    for configuration in configurations['configurations']:
        for group in configuration['groups']:
            for ecu in group['candidates']:
                key = (ecu['ecu_number'], ecu['connection_check']['bus_id'])
                if key in selected and selected[key]['category_protocol_code'] != ecu['category_protocol_code']:
                    raise ValueError('Conflicting protocol categories')
                selected[key] = ecu
    frames = communication_frames(db)
    protocols, functions = {}, {}
    for index, row in fixed_records(db, 0x0d, 28):
        key = (struct.unpack_from('<H', row)[0], row[24])
        if key not in selected:
            continue
        if key in protocols:
            raise ValueError('Ambiguous ECU/bus protocol record')
        protocols[key] = (index, row)
    for index, row in fixed_records(db, 0x12, 16):
        ecu, function = struct.unpack_from('<HH', row)
        if any(ecu == key[0] for key in selected) and function == 0x67:  # Initialization frame selected by CAN setup.
            if ecu in functions:
                raise ValueError('Ambiguous ECU initialization frame')
            functions[ecu] = (index, struct.unpack_from('<H', row, 6)[0])
    routes = []
    for (number, bus), ecu in sorted(selected.items()):
        if (number, bus) not in protocols:
            raise ValueError(f'Missing protocol record for {number}/{bus}')
        index, raw = protocols[number, bus]
        address = struct.unpack_from('<H', raw, 8)[0]
        route = dict(ecu_number=number, bus_id=bus, category_protocol_code=ecu['category_protocol_code'],
                     protocol_source_row=index, protocol_raw=raw.hex().upper(), ecu_address=address,
                     addressing='unresolved', response_id=None, address_extension=None,
                     initialization=None)
        if bus in (0x12, 0x22) and ecu['category_protocol_code'] in (4, 20):
            if address > 0x7ff or address & 8:
                raise ValueError('Unsupported physical CAN address')
            extension = struct.unpack_from('<H', raw, 10)[0]
            if bus == 0x22 and extension > 255:
                raise ValueError('Extended address exceeds one byte')
            if number not in functions:
                raise ValueError('Missing CAN initialization function')
            function_row, frame_key = functions[number]
            if frame_key not in frames:
                raise ValueError('Missing initialization frame')
            frame = frames[frame_key]
            # This exporter covers the traced communication checks only. An
            # unrelated service must get its own behavior review and schema.
            if frame['request'] not in ('3E', '3E00') or frame['receive_check'] != '7E':
                raise ValueError('Unreviewed initialization request or reply')
            route.update(addressing='extended_can' if bus == 0x22 else 'normal_can',
                         response_id=address | 8,
                         address_extension=extension if bus == 0x22 else None,
                         initialization=dict(function_id=0x67, function_source_row=function_row,
                             frame_key=frame_key, frame=frame, reply_rule='positive_service'))
        routes.append(route)
    return dict(schema_version=1, executable=False, source_sha256=source_hash,
                evidence='Techstream 18.00.008 KGP_CommFrameCtrl: GetEcuAddr; CAN setup; initialization; response filters. Static trace, not live presence.',
                routes=routes)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('database', type=Path)
    parser.add_argument('--configurations', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    raw = args.database.read_bytes()
    result = export(DDB(raw), json.loads(args.configurations.read_text()), hashlib.sha256(raw).hexdigest())
    args.output.write_text(json.dumps(result, indent=2)+'\n')
    print(f"{len(result['routes'])} ECU/bus route references")


if __name__ == '__main__':
    main()
