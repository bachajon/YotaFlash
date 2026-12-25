import hashlib
import struct
import unittest
from unittest.mock import patch

from import_ddb import Table
from export_freeze_preview import export


class FreezePreviewTests(unittest.TestCase):
    def fixture(self):
        source, manufacturer = b'synthetic engine database', b'synthetic manufacturer database'
        signals, dids, conditions, parameters = [], [], [], []
        variables = [b'', b'\x45\x67']
        keys = (205, 211, 212, 214, 215, 252, 744, 1888, 264, 265, 266, 267,
                2, 3, 75, 76, 77, 78, 79, 80, 87, 88, 89, 90, 91, 92, 213)
        for row_id, key in enumerate(keys):
            row = bytearray(64)
            row[32] = 2
            live, snapshot = 0x1000 + key, 0x3000 + key
            struct.pack_into('<H', row, 36, key)
            struct.pack_into('<HH', row, 44, 8, 15)
            struct.pack_into('<HH', row, 54, live, snapshot)
            signals.append(row)
            dids.append(bytearray(struct.pack('<HHHBB', 0, snapshot, 0, 0, 0)))
            parameters.append(dict(signal_key=key, source_row=row_id,
                id=f'{live:04X}', first_bit=8, last_bit=15))
        class DB:
            def table(self, kind):
                rows = {0:[], 0x3e:signals, 0x3d:dids, 0x50:conditions}[kind]
                return Table(kind, 0, len(rows), 0, b''.join(rows))
        preview = dict(source_sha256=hashlib.sha256(source).hexdigest(),
            variables_source_sha256=hashlib.sha256(manufacturer).hexdigest(), parameters=parameters)
        return dict(source=source, manufacturer=manufacturer, preview=preview,
                    db=DB(), signals=signals, dids=dids, conditions=conditions, variables=variables)

    def run_export(self, f):
        with patch('export_freeze_preview.DDB', return_value=f['db']), patch('export_freeze_preview.variable_records', return_value=f['variables']):
            return export(f['source'], f['preview'], f['manufacturer'])

    def add_condition(self, f):
        struct.pack_into('<H', f['signals'][0], 40, 1)
        f['conditions'].append(bytearray(struct.pack('<HHHHHBB', 1, 1, 0, 6, 6, 0, 7)))

    def test_snapshot_ids_are_a_separate_column(self):
        f = self.fixture()
        struct.pack_into('<H', f['signals'][0], 56, 0x4567)
        struct.pack_into('<H', f['dids'][0], 2, 0x4567)
        result = self.run_export(f)
        self.assertEqual(result['parameters'][0]['id'], '4567')
        self.assertEqual(len(result['parameters']), 27)

    def test_shared_ids_keep_each_signal_and_snapshot_condition(self):
        f = self.fixture()
        snapshot = struct.unpack_from('<H', f['signals'][0], 56)[0]
        struct.pack_into('<H', f['signals'][1], 56, snapshot)
        f['dids'][0][6] = 2
        self.add_condition(f)
        result = self.run_export(f)['parameters']
        self.assertEqual(result[0]['id'], result[1]['id'])
        self.assertNotEqual(result[0]['signal_key'], result[1]['signal_key'])
        self.assertEqual(result[0]['condition'], dict(data_id=0x4567, first_bit=6, last_bit=6))
        self.assertNotIn('condition', result[1])
        self.assertEqual(result[0]['condition_source_row'], 0)
        self.assertEqual(result[0]['condition_variable_id'], 1)

    def test_rejects_unreviewed_support_or_mismatched_source(self):
        for mode in ('hash', 'variable-hash', 'signal', 'flags', 'condition', 'variant', 'support', 'missing', 'duplicate', 'predicate-kind', 'variable-length', 'condition-variant', 'condition-range'):
            f = self.fixture()
            if mode == 'hash': f['preview']['source_sha256'] = '0'*64
            if mode == 'variable-hash': f['preview']['variables_source_sha256'] = '0'*64
            if mode == 'signal': struct.pack_into('<H', f['signals'][0], 36, 999)
            if mode == 'flags': f['signals'][0][32] = 0
            if mode == 'condition': struct.pack_into('<H', f['signals'][0], 40, 1)
            if mode == 'variant': f['dids'].append(f['dids'][0])
            if mode == 'support': f['dids'][0][6] = 3
            if mode == 'missing': f['preview']['parameters'].pop()
            if mode == 'duplicate': f['preview']['parameters'][1] = f['preview']['parameters'][0]
            if mode in ('predicate-kind', 'variable-length', 'condition-variant', 'condition-range'):
                self.add_condition(f)
                if mode == 'predicate-kind': f['conditions'][0][11] = 8
                if mode == 'variable-length': f['variables'][1] = b'\x45'
                if mode == 'condition-variant': f['conditions'].append(f['conditions'][0])
                if mode == 'condition-range': struct.pack_into('<H', f['conditions'][0], 8, 5)
            with self.subTest(mode=mode), self.assertRaises(ValueError):
                self.run_export(f)

    def test_unit_selector_must_belong_to_same_snapshot(self):
        f = self.fixture()
        f['preview']['parameters'][0]['unit_lookup'] = dict(source_row=1, first_bit=8, last_bit=15, display_pattern_key=0)
        with self.assertRaises(ValueError):
            self.run_export(f)
        did = struct.unpack_from('<H', f['signals'][0], 56)[0]
        struct.pack_into('<H', f['signals'][1], 56, did)
        self.run_export(f)


if __name__ == '__main__':
    unittest.main()
