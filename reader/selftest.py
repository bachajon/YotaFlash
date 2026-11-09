"""selftest -- a simulated Gen-2 engine ECU for an offline, hardware-free self-test.

SimEcuLink answers on 0x700/0x708 exactly like the real ECU for the three services the
reader uses: DiagnosticSessionControl (10 xx), the suppressed TesterPresent keepalive
(3E 80), and ReadMemoryByAddress (23 15 01 <4-byte offset> <len>) served out of an
in-memory image. It lets `read_ecu.py --self-test` prove the read logic end-to-end with
no car and no adapter attached.
"""
from __future__ import annotations

import collections
import hashlib

from link import Link


DEFAULT_SIM_IDENTITY = {
    0xF190: b"SIMULATEDECU00001",   # VIN (17 chars)
    0xF187: b"89661-0R010",         # vehicle-manufacturer spare part number
    0xF18C: b"SIM00-000000-01",     # ECU serial number
    0xF194: b"YF-SIM-1.00",         # system-supplier ECU software number
    0xF195: b"\x11\x00",            # software calibration (binary)
    0xF191: b"RH850-SIM-A",         # ECU hardware number
    0xF181: b"8965A-SIMUL",         # active calibration
}


def sim_image(size: int = 0x200000) -> bytes:
    """Deterministic pseudo-random 'flash' for the virtual ECU: stable contents (so a dump and
    its SHA-256 are reproducible run to run) with a readable banner at offset 0."""
    out = bytearray()
    ctr = 0
    while len(out) < size:
        out += hashlib.sha256(b"YotaFlash-virtual-ECU/" + ctr.to_bytes(4, "big")).digest()
        ctr += 1
    out = out[:size]
    banner = b"YOTAFLASH VIRTUAL ECU  2GR-FKS (simulated)  -- not a real calibration"
    out[: len(banner)] = banner
    return bytes(out)


class SimEcuLink(Link):
    """In-memory engine ECU on 0x700/0x708: answers DiagnosticSessionControl (10 xx), a
    silent 3E 80 keepalive, and ReadMemoryByAddress (23 15 01 <4-byte offset> <len>) out of
    an in-memory image -- the exact shape of the real OBD read."""
    REQ, RESP = 0x700, 0x708

    def __init__(self, image, bs=0, stmin=0, identity=None):
        super().__init__()
        self.image = bytes(image)
        self.identity = DEFAULT_SIM_IDENTITY if identity is None else identity
        self.q = collections.deque()
        self.bs, self.stmin = bs, stmin
        self.sent = []
        self._tx = None
        self._rx = None

    def send_frame(self, arb, data):
        assert len(data) == 8
        self.sent.append((arb, bytes(data)))
        if arb != self.REQ:
            return
        pci = data[0] >> 4
        if pci == 3 and self._tx:                      # tester's Flow Control for our response
            self._tx["bs"], self._tx["go"] = data[1], True
            self._pump()
        elif pci == 1:                                 # tester's multi-frame request (First Frame)
            ln = ((data[0] & 0xF) << 8) | data[1]
            self._rx = {"len": ln, "buf": bytearray(data[2:8]), "sn": 1, "blk": 0}
            self.q.append((self.RESP, bytes([0x30, self.bs, self.stmin, 0, 0, 0, 0, 0])))
        elif pci == 2 and self._rx:                    # tester's Consecutive Frame
            r = self._rx
            assert data[0] & 0xF == r["sn"]
            r["buf"] += data[1:8]
            r["sn"] = (r["sn"] + 1) & 0xF
            r["blk"] += 1
            if len(r["buf"]) >= r["len"]:
                req = bytes(r["buf"][:r["len"]])
                self._rx = None
                self._answer(req)
            elif self.bs and r["blk"] >= self.bs:
                r["blk"] = 0
                self.q.append((self.RESP, bytes([0x30, self.bs, self.stmin, 0, 0, 0, 0, 0])))
        elif pci == 0:                                 # single-frame request
            self._answer(bytes(data[1:1 + (data[0] & 0xF)]))

    def _answer(self, req):
        if req[:1] == b"\x10":                         # DiagnosticSessionControl -> 50 xx 00 32 01 F4
            self.q.append((self.RESP, bytes([0x06, 0x50, req[1] & 0x7F, 0x00, 0x32, 0x01, 0xF4, 0x00])))
        elif req[:1] == b"\x3E":                        # TesterPresent: 3E 80 suppressed; 3E 00 -> 7E 00
            if len(req) >= 2 and req[1] & 0x80:
                return
            self.q.append((self.RESP, bytes([0x02, 0x7E, req[1] if len(req) > 1 else 0, 0, 0, 0, 0, 0])))
        elif req[0] == 0x22 and len(req) >= 3:          # ReadDataByIdentifier -> 62 <did> <value>
            did = (req[1] << 8) | req[2]
            val = self.identity.get(did)
            if val is None:
                self.q.append((self.RESP, bytes([0x03, 0x7F, 0x22, 0x31, 0, 0, 0, 0])))  # requestOutOfRange
            else:
                self._start(b"\x62" + bytes(req[1:3]) + val)
        elif req[0] == 0x23:                            # ReadMemoryByAddress
            alfid = req[1]
            alen, slen = alfid & 0xF, (alfid >> 4) & 0xF
            addr = int.from_bytes(req[2:2 + alen], "big")
            size = int.from_bytes(req[2 + alen:2 + alen + slen], "big")
            off = addr & 0xFFFFFFFF
            self._start(b"\x63" + self.image[off:off + size])
        else:
            self.q.append((self.RESP, bytes([0x03, 0x7F, req[0], 0x11, 0, 0, 0, 0])))

    def _start(self, msg):
        n = len(msg)
        if n <= 7:                                      # short reply: single frame
            self.q.append((self.RESP, (bytes([n]) + msg).ljust(8, b"\0")))
            return
        self.q.append((self.RESP, bytes([0x10 | (n >> 8), n & 0xFF]) + msg[:6]))
        self._tx = {"msg": msg, "pos": 6, "sn": 1, "bs": 0, "go": False}

    def _pump(self):
        t = self._tx
        sent = 0
        while t["pos"] < len(t["msg"]) and (t["bs"] == 0 or sent < t["bs"]):
            chunk = t["msg"][t["pos"]:t["pos"] + 7]
            self.q.append((self.RESP, (bytes([0x20 | t["sn"]]) + chunk).ljust(8, b"\0")))
            t["pos"] += 7
            t["sn"] = (t["sn"] + 1) & 0xF
            sent += 1
        if t["pos"] >= len(t["msg"]):
            self._tx = None

    def recv_frame(self, timeout):
        return self.q.popleft() if self.q else None

    def close(self):
        pass
