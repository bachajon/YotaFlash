import struct
import unittest

try:
    from import_ddb import Table
except ModuleNotFoundError:
    from tools.diagnosticcatalog.import_ddb import Table
try:
    from export_dtc_reference import dtc_id, export
except ModuleNotFoundError:
    from tools.diagnosticcatalog.export_dtc_reference import dtc_id, export


class DTCReferenceTests(unittest.TestCase):
    def fixture(self):
        raw = bytearray(68)
        raw[:14] = 'P212014'.encode('utf-16-le')
        struct.pack_into('<4I', raw, 44, 0x212014, 1, 2, 0)
        raw[64] = 1
        rows = {65: bytes(raw), 66: bytes.fromhex('010000000100000001010000')}

        class Fixture:
            def table(self, kind):
                data = rows[kind]
                return Table(kind, 0, len(data)//{65: 68, 66: 12}[kind], 0, data)

        return Fixture(), rows, [b'', 'Pedal sensor'.encode('utf-16-le'), 'Circuit open'.encode('utf-16-le')]

    def test_exact_key_labels_and_provenance(self):
        db, _, labels = self.fixture()
        result = export(db, labels, 'a'*64, 'b'*64, 'engine')
        self.assertFalse(result['executable'])
        r = result['records'][0]
        self.assertEqual((r['id'], r['name'], r['failure_type']), ('P2120-14', 'Pedal sensor', 'Circuit open'))
        self.assertEqual(r['label_ids'], [1, 2, 0])
        self.assertEqual(r['source_row'], 0)
        self.assertTrue(r['display_enabled'])
        self.assertEqual((result['status_masks'][0]['match_mask'], result['status_masks'][0]['match_value']), (1, 1))
        self.assertEqual(dtc_id(0xc15587), 'U0155-87')

    def test_conditional_duplicates_are_retained(self):
        db, rows, labels = self.fixture()
        variant = bytearray(rows[65])
        struct.pack_into('<H', variant, 60, 780)
        variant[66] = 2
        rows[65] += variant
        result = export(db, labels, 'a'*64, 'b'*64, 'engine')['records']
        self.assertEqual(len(result), 2)
        self.assertEqual(result[0]['id'], result[1]['id'])
        self.assertEqual((result[1]['exception_id'], result[1]['exception_flag']), (780, 2))

    def test_invalid_required_fields_and_layouts_fail(self):
        for offset, value, message in ((44, 0x1000000, 'three bytes'), (44, 0x212015, 'signature'), (48, 99, 'string reference')):
            db, rows, labels = self.fixture()
            raw = bytearray(rows[65])
            struct.pack_into('<I', raw, offset, value)
            rows[65] = raw
            with self.subTest(offset=offset, value=value), self.assertRaisesRegex(ValueError, message):
                export(db, labels, 'a'*64, 'b'*64, 'engine')
        db, _, labels = self.fixture()
        self.assertEqual(export(db, labels, 'a'*64, 'b'*64, 'abs')['module'], 'abs')
        for module in ('ABS', 'abs space', 'abs/slash', ''):
            with self.subTest(module=module), self.assertRaisesRegex(ValueError, 'lowercase identifier'):
                export(db, labels, 'a'*64, 'b'*64, module)
        for kind in (65, 66):
            db, rows, labels = self.fixture()
            rows[kind] = rows[kind][:-1]
            with self.subTest(kind=kind), self.assertRaisesRegex(ValueError, 'layout'):
                export(db, labels, 'a'*64, 'b'*64, 'engine')


if __name__ == '__main__':
    unittest.main()
