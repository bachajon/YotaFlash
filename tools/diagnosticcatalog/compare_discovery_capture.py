#!/usr/bin/env python3
"""Compare logged native TesterPresent requests with reviewed route references.

This reads an existing PDU log; it does not connect to an ECU. Missing routes
remain visible in the report. Matched requests do not prove response semantics,
retry parity, installed equipment, or diagnostic feature coverage.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re

REQUEST = re.compile(r'^\((\d+(?:\.\d+)?)\).*?«\s+([0-9A-Fa-f]{3})(?:/([0-9A-Fa-f]{2}))?\s+([0-9A-Fa-f]+)\s')


def compare(text, routes):
    grouped = {}
    for line in text.splitlines():
        match = REQUEST.match(line)
        if not match:
            continue
        timestamp, address, extension, request = match.groups()
        request = request.upper()
        if not request.startswith('3E'):
            continue
        key = (int(address, 16), int(extension, 16) if extension else None, request)
        grouped.setdefault(key, []).append(float(timestamp))
    observations = []
    for (address, extension, request), times in grouped.items():
        matches = [r['ecu_number'] for r in routes if r['ecu_address'] == address
                   and r['address_extension'] == extension and r['initialization']
                   and r['initialization']['frame']['request'] == request]
        observations.append(dict(request_id=address, address_extension=extension, request=request,
                                 count=len(times), timestamps_seconds=times,
                                 matching_ecu_numbers=matches,
                                 state='request_matched' if matches else 'not_in_reviewed_routes'))
    return observations


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('capture', type=Path)
    p.add_argument('--routes', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True)
    args = p.parse_args()
    capture, routes = args.capture.read_bytes(), args.routes.read_bytes()
    report = dict(schema_version=1, capture_sha256=hashlib.sha256(capture).hexdigest(),
                  routes_sha256=hashlib.sha256(routes).hexdigest(),
                  scope='Native initialization request correlation only; no completeness or live-presence claim.',
                  observations=compare(capture.decode('utf-8'), json.loads(routes)['routes']))
    args.output.write_text(json.dumps(report, indent=2)+'\n')
    print(f"{len(report['observations'])} distinct observed initialization requests")


if __name__ == '__main__':
    main()
