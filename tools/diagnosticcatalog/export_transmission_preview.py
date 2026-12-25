#!/usr/bin/env python3
"""Export the explicitly reviewed eight-signal P5 transmission preview."""
import argparse
import json
from pathlib import Path

# Body lengths are the reviewed standalone response contract, not inferred
# from a signal's final bit or from similarly named engine records.
REVIEWED = {211: (0x1F0C, 2), 212: (0x1F0D, 1), 180: (0x1627, 2),
            503: (0x1628, 2), 929: (0x161A, 2), 930: (0x161B, 2),
            178: (0x1620, 1), 179: (0x1621, 1)}
SOURCE = '3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb'


def one(rows):
    if len(rows) != 1:
        raise ValueError('Missing or ambiguous reference')
    return rows[0]


def export(reference):
    if reference['source_sha256'] != SOURCE:
        raise ValueError('Unreviewed transmission database')
    result = []
    for key, (did, length) in REVIEWED.items():
        s = one([s for s in reference['signals'] if s['signal_key'] == key])
        if s['data_id'] != did or s['support_condition_key'] or s['first_bit'] != 0 or s['last_bit'] != length*8-1:
            raise ValueError('Unreviewed signal layout or support condition')
        mode = one(s['data_id_variants'])['support_mode']
        if mode != 0:
            raise ValueError('Unreviewed support mode')
        physical = one(s['physical_variants'])
        unit = one(physical['unit_variants'])['name'].replace('℃', '°C')
        conversion = {k:physical[k] for k in ['sign_mode','multiplier','divisor','offset']}
        conversion['width'] = length*8
        p = dict(id=f'{did:04X}',name=s['name'],unit=unit,body_bytes=length,
                 first_bit=s['first_bit'],last_bit=s['last_bit'],conversion=conversion,
                 decimal_places=physical['decimal_places'],source_row=s['source_row'],
                 signal_key=key,support_mode=mode)
        if s['display_pattern_key']:
            entries=[]
            if s['display_pattern_key'] not in (224,225):
                raise ValueError('Unreviewed display pattern')
            for row in s['display_pattern_variants']:
                if row['exception_id'] or row['exception_flag']:
                    raise ValueError('Conditional display pattern')
                entries.append(dict(value=row['value'],label=row['name'],source_row=row['source_row']))
            if not entries or len({e['value'] for e in entries}) != len(entries):
                raise ValueError('Missing or ambiguous display entries')
            p['display_pattern'] = dict(key=s['display_pattern_key'],entries=entries)
        result.append(p)
    return dict(schema_version=1,profile='toyota-p5-transmission-reviewed-subset',
                validation='Eight standalone P5 measurements; synthetic native validation recorded separately; hardware validation pending.',
                source_sha256=SOURCE,variables_source_sha256=reference['variables_source_sha256'],parameters=result)


if __name__ == '__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('reference',type=Path)
    parser.add_argument('--output',type=Path,required=True)
    args=parser.parse_args()
    args.output.write_text(json.dumps(export(json.loads(args.reference.read_text())),indent=2)+'\n')
