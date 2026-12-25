import struct
import unittest

from export_routes import export
from import_ddb import Table


class RouteTests(unittest.TestCase):
    def fixture(self, bus=0x22, extension=0xe9, request=b'\x3e', duplicate=False):
        values = [request, b'\x7e']
        payload = b''.join(struct.pack('<IH', sum(map(len, values[:i])), len(v)) for i, v in enumerate(values)) + b''.join(values)
        protocol = bytearray(28)
        struct.pack_into('<H', protocol, 0, 223)
        struct.pack_into('<HH', protocol, 8, 0x750, extension)
        protocol[24] = bus
        function = struct.pack('<8H', 223, 0x67, 0, 161, 0, 0, 0, 0)
        rows = {0:(payload,2), 0x11:(struct.pack('<4H',161,1,0,2),1),
                0x0d:(bytes(protocol)*(2 if duplicate else 1),2 if duplicate else 1), 0x12:(function,1)}
        class Fixture:
            def table(self, kind):
                data,count = rows[kind]
                return Table(kind,0,count,0,data)
        configs = {'source_sha256':'fixture','configurations':[{'groups':[{'candidates':[
            {'ecu_number':223,'category_protocol_code':4,'connection_check':{'bus_id':bus}}
        ]}]}]}
        return Fixture(), configs

    def test_extended_route_keeps_extension_and_resolves_init(self):
        db, config = self.fixture()
        r = export(db,config,'fixture')['routes'][0]
        self.assertEqual((r['ecu_address'],r['response_id'],r['address_extension']),(0x750,0x758,0xe9))
        self.assertEqual(r['initialization']['frame']['request'],'3E')
        self.assertEqual(r['initialization']['reply_rule'],'positive_service')

    def test_legacy_address_is_not_treated_as_can(self):
        db,config = self.fixture(bus=0x11)
        r = export(db,config,'fixture')['routes'][0]
        self.assertEqual(r['addressing'],'unresolved')
        self.assertIsNone(r['response_id'])
        self.assertIsNone(r['initialization'])

    def test_rejects_ambiguous_or_unreviewed_routes(self):
        for args in [{'duplicate':True},{'extension':256},{'request':b'\x10\x02'}]:
            db,config = self.fixture(**args)
            with self.subTest(args=args), self.assertRaises(ValueError):
                export(db,config,'fixture')
        db,config = self.fixture()
        with self.assertRaisesRegex(ValueError,'different sources'):
            export(db,config,'other')
