#!/usr/bin/env python3
"""Build a reviewed-range reference catalog from an offline DDB extraction."""
import argparse
import json
from pathlib import Path


def export(source, first_year, last_year):
    candidates = {v['vehicle_key']: v for v in source['vehicle_candidates']}
    configurations = []
    for selection in source['vehicle_configurations']:
        year = int(selection['year'])
        if not first_year <= year <= last_year:
            continue
        configuration = dict(selection, year=year)
        configuration['groups'] = candidates[selection['vehicle_key']]['groups']
        del configuration['group_keys']
        configurations.append(configuration)
    return dict(schema_version=1, executable=False,
                source_file=source['source_file'], source_sha256=source['source_sha256'],
                expanded_strings_sha256=source['expanded_strings_sha256'],
                scope='Database candidates only. Fitted modules, runtime option exclusions and communication remain unconfirmed.',
                configurations=configurations)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path)
    parser.add_argument('--first-year', type=int, required=True)
    parser.add_argument('--last-year', type=int, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    result = export(json.loads(args.source.read_text()), args.first_year, args.last_year)
    args.output.write_text(json.dumps(result, indent=2)+'\n')
    print(f"{len(result['configurations'])} named reference configurations")


if __name__ == '__main__':
    main()
