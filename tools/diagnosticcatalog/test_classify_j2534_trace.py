import tempfile
import unittest
from pathlib import Path

from tools.diagnosticcatalog.classify_j2534_trace import classify


def line(payload: str, size: int | None = None) -> str:
    raw = bytes.fromhex(payload)
    return f"12:00:00.000 PassThruWriteMsgs: channel 1 protocol 5 size {size or len(raw)} [{payload}]"


class ClassifierTest(unittest.TestCase):
    def test_transfer_bytes_are_not_routine_events(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "capture.log"
            path.write_text("\n".join([
                line("00 00 07 01 31 01 10 03 AA AA AA"),
                line("00 00 07 01 5A 31 01 10 03 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00 00"),
            ]))
            result = classify(path)
            self.assertEqual(len(result["events"]), 1)
            self.assertEqual(result["events"][0]["classification"], "flash-loader-transition")

    def test_unproven_transition_stays_unresolved(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "capture.log"
            path.write_text(line("00 00 07 01 31 01 10 03 AA AA AA"))
            result = classify(path)
            self.assertEqual(result["events"][0]["classification"], "unresolved-routine-control")
            self.assertFalse(result["events"][0]["transfer_evidence"])


if __name__ == "__main__":
    unittest.main()
