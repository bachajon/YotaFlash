import unittest
from compare_discovery_capture import compare


class CaptureComparisonTests(unittest.TestCase):
    def test_preserves_shared_routes_extensions_and_unmapped_probes(self):
        routes = [dict(ecu_address=0x700, address_extension=None, ecu_number=n,
                       initialization=dict(frame=dict(request='3E00'))) for n in (372, 374)]
        routes.append(dict(ecu_address=0x750, address_extension=0x40, ecu_number=123,
                           initialization=dict(frame=dict(request='3E'))))
        log = '''(1.0) [3] « 700 3E00 TesterPresent
(2.0) [3] « 700 3E00 TesterPresent
(3.0) [3] » 708 7E00 response
(4.0) [3] « 750/40 3E probe
(5.0) [3] « 750/5F 3E probe
(6.0) [3] « 7E0 3E probe
(7.0) [3] « 700 1001 session
'''
        rows = compare(log, routes)
        self.assertEqual(len(rows), 4)
        self.assertEqual(rows[0]['count'], 2)
        self.assertEqual(rows[0]['matching_ecu_numbers'], [372, 374])
        self.assertEqual(rows[1]['matching_ecu_numbers'], [123])
        self.assertEqual(rows[2]['state'], 'not_in_reviewed_routes')
        self.assertEqual(rows[3]['state'], 'not_in_reviewed_routes')


if __name__ == '__main__':
    unittest.main()
