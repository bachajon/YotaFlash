#!/usr/bin/env python3
"""Export CUW applicability metadata for packages already known to the registry.

Reads container metadata only. Does not decode firmware, extract access material,
infer fitted modules, or authorize a write.
"""
import argparse
import configparser
import hashlib
import json
from pathlib import Path
import re
import struct
import zlib


def applicability(raw: bytes) -> dict:
    if len(raw) < 43 or raw[:14] != b'\0CALIBRATION\0\x04':
        raise ValueError('Unsupported CUW header')
    checksum, length, name_length = struct.unpack_from('>IIH', raw, 14)
    if length != len(raw) or checksum != zlib.crc32(raw[18:]):
        raise ValueError('CUW length or CRC mismatch')
    if name_length != 10 or raw[24:34] != b'attach.att':
        raise ValueError('Unexpected CUW metadata descriptor')
    size, checksum = struct.unpack_from('>II', raw, 34)
    if not size or 42 + size >= len(raw):
        raise ValueError('Invalid CUW metadata bounds')
    metadata = raw[42:42+size]
    if checksum != zlib.crc32(metadata):
        raise ValueError('CUW metadata CRC mismatch')
    parser = configparser.ConfigParser(interpolation=None, strict=True)
    parser.read_string(metadata.decode('ascii'))
    vehicle = parser['Vehicle']
    cpus = []
    for section in parser.sections():
        if not re.fullmatch(r'CPU\d+', section):
            continue
        cpu = parser[section]
        sources = [value for key, value in cpu.items() if re.fullmatch(r'\d+_targetcalibration', key)]
        destination = cpu['NewCID']
        if len(sources) != cpu.getint('NumberOfTargets') or any(
                not re.fullmatch('[0-9A-Z]{12}', cid) for cid in [destination] + sources):
            raise ValueError('Invalid CUW calibration applicability')
        cpus.append(dict(attachment=cpu['CPUImageName'], destination=destination, sources=sources))
    if len(cpus) != vehicle.getint('NumberOfCalibration') or not cpus:
        raise ValueError('Invalid CUW calibration count')
    return dict(model=vehicle['VehicleName'], model_years=vehicle['ModelYear'],
                engine=vehicle['EngineType'], vehicle_type=vehicle['VehicleType'],
                protocol=vehicle['ContactType'], issue_date=vehicle['DateOfIssue'], controllers=cpus)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory', type=Path)
    parser.add_argument('--registry', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    registry = json.loads(args.registry.read_text())
    known = {cuw['sha256'] for entry in registry['calibrations'] for cuw in entry.get('cuws', [])}
    packages = []
    seen = set()
    for path in sorted(args.directory.iterdir()):
        if path.suffix.lower() != '.cuw' or not path.is_file():
            continue
        raw = path.read_bytes()
        sha = hashlib.sha256(raw).hexdigest()
        if sha not in known or sha in seen:
            continue
        seen.add(sha)
        packages.append(dict(file=path.name, sha256=sha, **applicability(raw)))
    output = dict(schema_version=1, executable=False,
                  scope='CUW powertrain applicability; not a complete vehicle equipment configuration.',
                  packages=packages)
    args.output.write_text(json.dumps(output, indent=2)+'\n')
    print(f'{len(packages)} registered CUW packages; metadata only')


if __name__ == '__main__':
    main()
