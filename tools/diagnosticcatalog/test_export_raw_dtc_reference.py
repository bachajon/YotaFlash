import tempfile
import unittest
from pathlib import Path

from tools.diagnosticcatalog.export_raw_dtc_reference import export


class RawDTCReferenceTest(unittest.TestCase):
    def test_real_p5_database_exports_non_executable_rows(self):
        source = Path('/private/tmp/techstream-p5-ddb/ABS_P5.ddb')
        if not source.exists():
            self.skipTest('Techstream DDB evidence is not present')
        result = export(source, 'abs')
        self.assertFalse(result['executable'])
        self.assertGreater(len(result['records']), 100)
        self.assertTrue(result['records'][0]['id'])
        self.assertEqual(len(result['source_sha256']), 64)


if __name__ == '__main__':
    unittest.main()
