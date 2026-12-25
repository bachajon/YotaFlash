"""Synthetic fixtures only: vendor databases are not required for these tests."""
import struct
import unittest

from import_ddb import DDB, Table, attach_connection_checks, categories, text, variable_records, vehicle_configurations


def database(kind, payload, count=1, compression=0):
    slots = kind + 1
    header = bytearray(36 + slots * 4)
    header[8] = 1
    header[9] = slots
    header[10:28] = b'DiagTool DataCtrl\0'
    struct.pack_into('<I', header, 36 + kind * 4, len(header))
    return header + struct.pack('<BBII', kind, compression, count, len(payload)) + payload


class ImportTests(unittest.TestCase):
    def connection_fixture(self, bad_variable=False, missing_settings=False):
        data = bytes.fromhex('2100FFFF6100')
        variable = b''.join(struct.pack('<IH', off, 2) for off in [0, 2, 4]) + data
        frame = struct.pack('<4H', 0, 0, 0, 0) + struct.pack('<4H', 1, 4 if bad_variable else 1, 2, 3)
        setting = bytearray(16)
        struct.pack_into('<IIHH', setting, 0, 1000, 1020, 0, 9)
        setting[14] = 1
        rows = {0: (variable, 3), 0x11: (frame, 2), 0x1d: (bytes(setting), 1)}
        class Fixture:
            def table(self, kind):
                payload, count = rows[kind]
                return Table(kind, 0, count, 0, payload)
        candidates = []
        for key in [0, 1]:
            raw = bytearray(14)
            struct.pack_into('<HH', raw, 0, key, 8 if missing_settings and key else 9)
            raw[11] = 0x12
            candidates.append({'unresolved_bytes_8_21': raw.hex()})
        return Fixture(), [{'groups': [{'candidates': candidates}]}]

    def test_connection_join_preserves_default_and_resolves_mask(self):
        db, vehicles = self.connection_fixture()
        attach_connection_checks(db, vehicles)
        default, explicit = [e['connection_check'] for e in vehicles[0]['groups'][0]['candidates']]
        self.assertEqual(default['mode'], 'protocol_default')
        self.assertEqual(default['frame']['request'], '')
        self.assertEqual(explicit['mode'], 'explicit_frame')
        self.assertEqual(explicit['bus_id'], 0x12)
        self.assertEqual(explicit['frame']['receive_check'], '6100')
        self.assertEqual(explicit['frame']['receive_mask'], 'FFFF')
        self.assertEqual(explicit['settings']['receive_timeout_raw'], 1020)
        self.assertEqual(explicit['settings']['retry_count'], 1)

    def test_bad_connection_join_does_not_partially_modify_catalog(self):
        for kwargs in [{'bad_variable': True}, {'missing_settings': True}]:
            db, vehicles = self.connection_fixture(**kwargs)
            with self.subTest(kwargs=kwargs), self.assertRaises(ValueError):
                attach_connection_checks(db, vehicles)
            self.assertTrue(all('connection_check' not in e for e in vehicles[0]['groups'][0]['candidates']))

    def selection_fixture(self, cycle=False):
        labels = [b''] + [x.encode('utf-16-le') for x in
                          ['Engine', 'Tacoma', 'TOYOTA', '2019', '2GR-FKS', 'Smart Key', 'Radar cruise', 'Powertrain']]
        category = bytearray(76)
        category[:10] = 'E.ddb'.encode('utf-16-le')
        struct.pack_into('<IIII', category, 60, 1, 0, 372, 20)
        candidate = bytearray(24)
        struct.pack_into('<IHH', candidate, 0, 1, 100, 372)
        vin = bytearray(32)
        struct.pack_into('<6H', vin, 4, 1, 56, 32, 81, 802, 0)
        rows = {
            0x10: (bytes(category), 1),
            0x2b: (struct.pack('<I4H', 2, 12044, 0, 0, 0), 1),
            0x05: (struct.pack('<IHHHBB', 8, 12044, 100, 0, 0, 1), 1),
            0x2c: (bytes(candidate), 1),
            0x2e: (b''.join(struct.pack('<I4H', label, category, key, 1, 0)
                            for label, category, key in [(3,1,1), (2,2,56), (4,3,32), (5,4,81)]), 4),
            0x2a: (struct.pack('<I6H', 6, 802, 1, 1, 0, 2, 0) +
                   struct.pack('<I6H', 7, 802, 2, 1, 0 if cycle else 12044, 1 if cycle else 0, 0), 2),
            0x3b: (bytes(vin)*2, 2),
        }
        class Fixture:
            def table(self, kind):
                data, count = rows[kind]
                return Table(kind, 0, count, 0, data)
        return Fixture(), labels

    def test_named_configuration_joins_nested_options_and_deduplicates_vin_rows(self):
        db, labels = self.selection_fixture()
        configurations = vehicle_configurations(db, labels, 'Tacoma')
        self.assertEqual(len(configurations), 1)
        c = configurations[0]
        self.assertEqual((c['vehicle_key'], c['year'], c['engine']), (12044, '2019', '2GR-FKS'))
        self.assertEqual([o['name'] for o in c['options']], ['Smart Key', 'Radar cruise'])
        self.assertEqual(c['group_keys'], [100])
        self.assertEqual(c['vin_decision_rows'], [0, 1])
        self.assertEqual(vehicle_configurations(db, labels, 'Unrelated model'), [])

    def test_rejects_cyclic_option_tree(self):
        db, labels = self.selection_fixture(cycle=True)
        with self.assertRaisesRegex(ValueError, 'Cyclic'):
            vehicle_configurations(db, labels, 'Tacoma')

    def test_category_uses_ecu_number_not_row_index(self):
        row = bytearray(76)
        row[:10] = 'E.ddb'.encode('utf-16-le')
        row[40:42] = 'E'.encode('utf-16-le')
        struct.pack_into('<IIII', row, 60, 1, 0, 372, 20)
        result = categories(DDB(database(0x10, row)), [b'', 'Engine'.encode('utf-16-le')])
        self.assertEqual(result[0]['ecu_number'], 372)
        self.assertEqual(result[0]['name'], 'Engine')
        self.assertEqual(result[0]['database_file'], 'E.ddb')

    def test_variable_ids_and_utf16(self):
        payload = 'A\0'.encode('utf-16-le') + '温度'.encode('utf-16-le')
        records = variable_records(struct.pack('<IHIH', 0, 4, 4, 4) + payload, 2)
        self.assertEqual(records[0], b'')
        self.assertEqual(text(records[1]), 'A')
        self.assertEqual(text(records[2]), '温度')

    def test_invalid_variable_bounds(self):
        for raw, count in [(b'', 1), (b'', -1), (struct.pack('<IH', 1, 1), 1)]:
            with self.subTest(raw=raw, count=count), self.assertRaises(ValueError):
                variable_records(raw, count)

    def test_rejects_wrong_directory_target_and_truncation(self):
        valid = database(0, b'abc')
        bad_pointer = valid.copy()
        struct.pack_into('<I', bad_pointer, 36, 41)
        bad_compression = database(0, b'abc', compression=2)
        for raw in [valid[:35], valid[:39], valid[:45], valid[:-1], bad_pointer, bad_compression]:
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                DDB(raw)

    def test_rejects_unresolved_category_layout(self):
        for db in [DDB(database(0x10, b'', count=1)), DDB(database(0x10, bytes(76), compression=1))]:
            with self.assertRaises(ValueError):
                categories(db, [b''])


if __name__ == '__main__':
    unittest.main()
