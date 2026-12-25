import struct
import unittest
import zlib

from import_cuw_applicability import applicability


def fixture(metadata):
    raw = bytearray(b'\0CALIBRATION\0\x04' + bytes(10) + b'attach.att' + bytes(8))
    metadata = metadata.encode('ascii')
    raw += metadata + b'\x01'
    struct.pack_into('>IH', raw, 18, len(raw), 10)
    struct.pack_into('>II', raw, 34, len(metadata), zlib.crc32(metadata))
    struct.pack_into('>I', raw, 14, zlib.crc32(raw[18:]))
    return bytes(raw)


class CUWMetadataTests(unittest.TestCase):
    metadata = '''[Vehicle]
VehicleName=Tacoma
ModelYear=19-20
EngineType=2GR-FKS
VehicleType=GRN3**
ContactType=P5-CAN
DateOfIssue=2020-06-19
NumberOfCalibration=1
[CPU01]
CPUImageName=engine.xxz
NewCID=8966304B3300
NumberOfTargets=1
01_TargetCalibration=8966304B3100
01_TargetData=NOT-EXPORTED
'''

    def test_only_applicability_is_exported(self):
        result = applicability(fixture(self.metadata))
        self.assertEqual(result['model_years'], '19-20')
        self.assertEqual(result['controllers'][0]['sources'], ['8966304B3100'])
        self.assertNotIn('NOT-EXPORTED', str(result))

    def test_rejects_corrupt_container_and_invalid_target_count(self):
        raw = fixture(self.metadata)
        for invalid in [raw[:-1], raw[:41], raw[:-1]+b'\x02', fixture(self.metadata.replace('NumberOfTargets=1','NumberOfTargets=2'))]:
            with self.subTest(invalid=invalid[:14]), self.assertRaises(ValueError):
                applicability(invalid)


if __name__ == '__main__':
    unittest.main()
