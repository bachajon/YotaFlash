"""selftest -- a simulated Gen-2 engine ECU for an offline, hardware-free self-test.

SimEcuLink answers on 0x700/0x708 exactly like the real ECU for the three services the
reader uses: DiagnosticSessionControl (10 xx), the suppressed TesterPresent keepalive
(3E 80), and ReadMemoryByAddress (23 15 01 <4-byte offset> <len>) served out of an
in-memory image. It lets `read_ecu.py --self-test` prove the read logic end-to-end with
no car and no adapter attached.
"""
from __future__ import annotations

import collections

from link import Link


class SimEcuLink(Link):
    """In-memory engine ECU on 0x700/0x708: answers DiagnosticSessionControl (10 xx), a
    silent 3E 80 keepalive, and ReadMemoryByAddress (23 15 01 <4-byte offset> <len>) out of
    an in-memory image -- the exact shape of the real OBD read."""
    REQ, RESP = 0x700, 0x708

    def __init__(self, image, bs=0, stmin=0):
        super().__init__()
        self.image = bytes(image)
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
        elif req[:1] == b"\x3E":                        # TesterPresent 3E 80: suppressed, no reply
            return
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
