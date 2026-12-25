import struct
import unittest

from import_ddb import Table
from export_monitor_reference import export


class MonitorReferenceTests(unittest.TestCase):
    def fixture(self):
        unit = struct.pack('<IHHI', 1, 9, 0, 0)
        physical = struct.pack('<iiiHHHHBBH', 1, 1, -40, 113, 9, 0, 0, 0, 0, 0)
        signal = bytearray(64)
        struct.pack_into('<I', signal, 24, 2)
        struct.pack_into('<HHHHHHHHHH', signal, 36, 210, 0, 0, 113, 0, 7, 10, 0, 0, 0x1f05)
        rows = {15: (unit, 12), 13: (physical, 24), 14: (b'', 24),
                61: (struct.pack('<HHHBB', 0, 0x1f05, 0, 0, 0), 8),
                62: (bytes(signal), 64), 63: (b'', 16)}
        class Fixture:
            def table(self, kind):
                data, width = rows[kind]
                return Table(kind, 0, len(data)//width, 0, data)
        return Fixture(), rows, [b'', '°C'.encode('utf-16-le'), 'Coolant'.encode('utf-16-le')]

    def test_joins_labels_units_and_defaults_without_claiming_support(self):
        db, _, labels = self.fixture()
        result = export(db, labels, 'a'*64, 'b'*64)
        self.assertFalse(result['executable'])
        signal = result['signals'][0]
        self.assertEqual((signal['name'], signal['data_id'], signal['last_bit']), ('Coolant', 0x1f05, 7))
        physical = signal['physical_variants'][0]
        self.assertEqual(physical['offset'], -40)
        self.assertEqual(physical['unit_variants'][0]['name'], '°C')
        self.assertEqual(signal['support_condition_variants'], [])

    def test_preserves_duplicate_keys_and_missing_optional_unit(self):
        db, rows, labels = self.fixture()
        data, width = rows[13]
        rows[13] = data*2, width
        rows[15] = b'', 12
        signal = export(db, labels, 'a'*64, 'b'*64)['signals'][0]
        self.assertEqual(len(signal['physical_variants']), 2)
        self.assertEqual(signal['physical_variants'][0]['unit_variants'], [])

    def test_rejects_missing_required_joins_and_invalid_layout(self):
        for kind in (13,):
            db, rows, labels = self.fixture()
            rows[kind] = b'', rows[kind][1]
            with self.subTest(kind=kind), self.assertRaisesRegex(ValueError, 'missing'):
                export(db, labels, 'a'*64, 'b'*64)
        db, rows, labels = self.fixture()
        rows[62] = rows[62][0][:-1], 64
        with self.assertRaisesRegex(ValueError, 'layout'):
            export(db, labels, 'a'*64, 'b'*64)
        db, _, labels = self.fixture()
        with self.assertRaisesRegex(ValueError, 'string reference'):
            export(db, labels[:2], 'a'*64, 'b'*64)

    def test_conditions_cannot_be_silently_dropped(self):
        db, rows, labels = self.fixture()
        signal = bytearray(rows[62][0])
        struct.pack_into('<H', signal, 38, 4)
        rows[62] = bytes(signal), 64
        with self.assertRaisesRegex(ValueError, 'support condition'):
            export(db, labels, 'a'*64, 'b'*64)

    def test_zero_data_id_is_unresolved_not_an_executable_read(self):
        db, rows, labels = self.fixture()
        signal = bytearray(rows[62][0])
        struct.pack_into('<H', signal, 54, 0)
        rows[62] = bytes(signal), 64
        result = export(db, labels, 'a'*64, 'b'*64)['signals'][0]
        self.assertEqual(result['data_id_resolution'], 'unresolved_reference')
        self.assertEqual(result['data_id_variants'], [])

    def test_support_predicate_uses_shared_variable_and_preserves_unknown_kinds(self):
        db, rows, labels = self.fixture()
        signal = bytearray(rows[62][0])
        struct.pack_into('<H', signal, 38, 4)
        rows[62] = bytes(signal), 64
        condition = bytearray(16)
        struct.pack_into('<HH', condition, 0, 4, 1)
        struct.pack_into('<HH', condition, 6, 7, 7)
        condition[13] = 7
        rows[63] = bytes(condition), 16
        def get(variables=None):
            return export(db, labels, 'a'*64, 'b'*64, variables, 'c'*64)['signals'][0]['support_condition_variants'][0]
        self.assertEqual(get()['resolution'], 'unresolved_variable')
        self.assertEqual(get([b'', b'\x1f\x6d'])['data_id'], 0x1f6d)
        self.assertEqual(get([b'', b'\x1f\x6d'])['resolution'], 'p5_nonzero_bits')
        with self.assertRaisesRegex(ValueError, 'missing variable'):
            get([b''])
        self.assertEqual(get([b'', b'\x1f'])['resolution'], 'unreviewed_predicate')
        condition[14] = 2
        rows[63] = bytes(condition), 16
        self.assertEqual(get([b'', b'\x1f\x6d'])['resolution'], 'unreviewed_predicate')

    def test_missing_data_id_is_explicitly_unresolved(self):
        db, rows, labels = self.fixture()
        rows[61] = b'', 8
        result = export(db, labels, 'a'*64, 'b'*64)['signals'][0]
        self.assertEqual(result['data_id'], 0x1f05)
        self.assertEqual(result['data_id_resolution'], 'unresolved_reference')
        self.assertEqual(result['data_id_variants'], [])

    def test_display_patterns_preserve_values_variants_and_exception_fields(self):
        db, rows, labels = self.fixture()
        signal = bytearray(rows[62][0])
        struct.pack_into('<H', signal, 50, 118)
        rows[62] = bytes(signal), 64
        pattern = bytearray(24)
        struct.pack_into('<II', pattern, 0, 1, 0xffffffff)
        struct.pack_into('<H', pattern, 12, 118)
        struct.pack_into('<H', pattern, 16, 27)
        pattern[23] = 2
        rows[14] = bytes(pattern)*2, 24
        result = export(db, labels, 'a'*64, 'b'*64)['signals'][0]
        self.assertEqual(result['display_pattern_resolution'], 'table_reference')
        variants = result['display_pattern_variants']
        self.assertEqual(len(variants), 2)
        self.assertEqual(variants[0]['value'], 0xffffffff)
        self.assertEqual(variants[0]['name'], '°C')
        self.assertEqual((variants[0]['exception_id'], variants[0]['exception_flag']), (27, 2))
        self.assertNotEqual(variants[0]['source_row'], variants[1]['source_row'])
        rows[14] = b'', 24
        result = export(db, labels, 'a'*64, 'b'*64)['signals'][0]
        self.assertEqual(result['display_pattern_resolution'], 'unresolved_reference')
        self.assertEqual(result['display_pattern_variants'], [])


if __name__ == '__main__':
    unittest.main()
