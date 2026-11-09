"""isotp -- ISO 15765-2 (ISO-TP) transport on top of a link.Link (11-bit ids).

    tp = IsoTp(link)
    replies = tp.request(0x7DF, b"\\x01\\x00")                      # functional: every ECU that answers
    replies = tp.request(0x7E0, b"\\x22\\xF1\\x90")                 # physical, normal addressing
    replies = tp.request(0x750, b"\\x3E\\x00", ext_addr=0x40)       # physical, extended addressing
    with tp.keepalive(0x7E0):                                     # 3E 80 every 2 s in the background
        ...
    vin, how, attempts = read_vin(tp)

Single frames plus multi-frame transfers in both directions (FF / FC / CF, block size,
STmin, FC.WAIT), response-pending (NRC 0x78) handling and response matching by service
id + echoed PID/DID, so other traffic on the same ids (the WiCAN's own AutoPID polling
answers on 7E8 too) is never mistaken for the reply.

Addressing: *normal* (the PCI is data byte 0) and *extended* (data byte 0 is the target
address, the PCI follows; Toyota reaches body ECUs this way on 750 -> 758 with the ECU's
address echoed in byte 0 of every reply).

Every request passes ``check_read_only()``: a strict allowlist of read services.  Write,
routine, transfer and programming-session services are refused before anything is sent.
"""
from __future__ import annotations

import threading
import time
from dataclasses import dataclass, field
from typing import Callable, Iterable

__all__ = [
    "OBD_FUNCTIONAL", "OBD_RESPONSE_IDS", "IsoTpError", "IsoTpTimeout", "UnsafeRequest",
    "check_read_only", "response_matcher", "Message", "IsoTp", "TesterPresent", "decode_vin",
    "read_vin",
]

OBD_FUNCTIONAL = 0x7DF
OBD_RESPONSE_IDS = tuple(range(0x7E8, 0x7F0))

NRC_NAMES = {0x10: "generalReject", 0x11: "serviceNotSupported", 0x12: "subFunctionNotSupported",
             0x13: "incorrectMessageLength", 0x14: "responseTooLong", 0x21: "busyRepeatRequest",
             0x22: "conditionsNotCorrect", 0x24: "requestSequenceError", 0x31: "requestOutOfRange",
             0x33: "securityAccessDenied", 0x78: "responsePending",
             0x7E: "subFunctionNotSupportedInActiveSession", 0x7F: "serviceNotSupportedInActiveSession"}


class IsoTpError(Exception):
    pass


class IsoTpTimeout(IsoTpError):
    pass


class UnsafeRequest(ValueError):
    """Raised for any service that is not a plain read."""


# Read-only services.  0x23 ReadMemoryByAddress is a read (the full-flash OBD dump is
# 10 03 + a 23 loop -- see docs/read-protocol.md) and is
# allowed; the WRITE side -- 0x2E write DID, 0x31 routines, 0x34-0x37 transfer, 0x3D write
# memory, 0x11 reset, 0x14/0x04 clear DTCs, 0x27 security, 0x28/0x85 comms/DTC control, 0x2F
# IO control, OBD mode 0x08 -- stays refused, so entering an extended session (10 03, allowed
# in check_read_only) can never reach a write/erase through this API.
READ_ONLY_SERVICES = {
    0x01: "OBD current data", 0x02: "OBD freeze frame", 0x03: "OBD stored DTCs",
    0x05: "OBD O2 monitor", 0x06: "OBD on-board monitors", 0x07: "OBD pending DTCs",
    0x09: "OBD vehicle information", 0x0A: "OBD permanent DTCs",
    0x12: "KWP ReadFreezeFrameData", 0x13: "KWP ReadDiagnosticTroubleCodes",
    0x17: "KWP ReadStatusOfDiagnosticTroubleCodes", 0x18: "KWP ReadDiagnosticTroubleCodesByStatus",
    0x19: "UDS ReadDTCInformation", 0x1A: "KWP ReadEcuIdentification",
    0x21: "KWP ReadDataByLocalIdentifier", 0x22: "UDS ReadDataByIdentifier",
    0x23: "UDS ReadMemoryByAddress", 0x3E: "TesterPresent",
}


def check_read_only(payload: bytes) -> None:
    if not payload:
        raise UnsafeRequest("empty diagnostic request")
    sid = payload[0]
    if sid == 0x10:  # DiagnosticSessionControl: default or extended only (both read-safe).
        # 10 03 (extended) only unlocks reads here, since every write service stays blocked;
        # the programming session 10 02, which enables erase/write, is refused.
        if len(payload) == 2 and payload[1] & 0x7F in (0x01, 0x03):
            return
        raise UnsafeRequest("DiagnosticSessionControl is only allowed as 10 01 (default) or "
                            "10 03 (extended); the programming session 10 02 is blocked")
    if sid not in READ_ONLY_SERVICES:
        raise UnsafeRequest(f"service 0x{sid:02X} is not on the read-only allowlist "
                            f"({', '.join('%02X' % s for s in sorted(READ_ONLY_SERVICES))}, 10 01)")


def response_matcher(req: bytes) -> Callable[[bytes], bool]:
    """Predicate over the first bytes of a received message: is it the answer to ``req``?
    Works on a First Frame's prefix as well as on complete messages."""
    sid = req[0]
    if sid in (0x01, 0x02, 0x09, 0x12, 0x19, 0x1A, 0x21) and len(req) >= 2:
        echo = req[1:2]        # PID / infotype / sub-function / local id
    elif sid == 0x22 and len(req) >= 3:
        echo = req[1:3]        # DID
    elif sid in (0x10, 0x3E) and len(req) >= 2:
        echo = bytes([req[1] & 0x7F])
    else:
        echo = b""
    pos = (sid + 0x40) & 0xFF

    def match(m: bytes) -> bool:
        if len(m) >= 2 and m[0] == 0x7F:
            return m[1] == sid
        if not m or m[0] != pos:
            return False
        got = m[1:1 + len(echo)]
        return got == echo[:len(got)]   # a prefix shorter than the echo cannot contradict it
    return match


def _stmin_seconds(b: int) -> float:
    if b <= 0x7F:
        return b / 1000.0
    if 0xF1 <= b <= 0xF9:
        return (b - 0xF0) * 100e-6
    return 0.127  # reserved values: use the maximum (ISO 15765-2)


def nrc_text(msg: bytes) -> str:
    if len(msg) >= 3 and msg[0] == 0x7F:
        return f"NRC 0x{msg[2]:02X} {NRC_NAMES.get(msg[2], '')}".strip()
    return ""


@dataclass
class Message:
    rx_id: int
    data: bytes
    t: float = field(default_factory=time.monotonic)
    ext: int | None = None          # extended-addressing byte of the reply, if any

    @property
    def negative(self) -> bool:
        return len(self.data) >= 1 and self.data[0] == 0x7F

    def __str__(self) -> str:
        src = f"{self.rx_id:03X}" + (f"/{self.ext:02X}" if self.ext is not None else "")
        s = f"{src}: {self.data.hex(' ').upper()}"
        return s + (f"  ({nrc_text(self.data)})" if self.negative else "")


@dataclass
class _Rx:
    buf: bytearray
    total: int
    sn: int
    deadline: float
    block: int = 0


class IsoTp:
    """ISO-TP endpoint.  ``fc_target`` maps a response id to the id our Flow Control goes
    to (OBD convention: 7E8..7EF -> 7E0..7E7; also 7B8 -> 7B0, 758 -> 750 and so on).

    One request is on the bus at a time: ``request()``/``send()`` hold ``self.lock``, which
    the tester-present keepalive also takes, so its 3E 80 never lands inside a transfer."""

    def __init__(self, link, pad: int = 0x00, fc_bs: int = 0, fc_stmin: int = 0,
                 n_bs: float = 1.0, n_cr: float = 1.0,
                 fc_target: Callable[[int], int] | None = None,
                 trace: Callable[[str, int, bytes], None] | None = None) -> None:
        self.link = link
        self.pad = pad
        self.fc_bs, self.fc_stmin = fc_bs, fc_stmin
        self.n_bs, self.n_cr = n_bs, n_cr
        self.fc_target = fc_target or (lambda rx: rx - 8)
        self.trace = trace
        self.lock = threading.RLock()
        self.incomplete: list[str] = []   # transfers that started but never finished

    # -- frame I/O
    def _tx(self, arb: int, data: bytes, ext: int | None = None) -> None:
        data = (bytes([ext]) if ext is not None else b"") + bytes(data)
        data += bytes([self.pad]) * (8 - len(data))
        if self.trace:
            self.trace("tx", arb, data)
        self.link.send_frame(arb, data)

    def _send_fc(self, rx_id: int, ext: int | None = None) -> None:
        self._tx(self.fc_target(rx_id), bytes([0x30, self.fc_bs, self.fc_stmin]), ext)

    # -- sending
    def send(self, tx_id: int, payload: bytes, fc_rx_id: int | None = None,
             ext_addr: int | None = None, rx_ext: int | None = None) -> None:
        """Send one ISO-TP message (no safety check here: use request()).
        ``ext_addr``: extended addressing, the target address byte put before every PCI;
        ``rx_ext``: the address byte expected on the Flow Control (default ``ext_addr``)."""
        payload = bytes(payload)
        n = len(payload)
        o = 0 if ext_addr is None else 1
        rx_ext = ext_addr if rx_ext is None else rx_ext
        if n == 0 or n > 4095:
            raise IsoTpError(f"payload length {n} out of range 1..4095")
        with self.lock:
            if n <= 7 - o:
                self._tx(tx_id, bytes([n]) + payload, ext_addr)
                return
            if fc_rx_id is None:
                raise IsoTpError("multi-frame send needs the id the Flow Control comes from")
            self._tx(tx_id, bytes([0x10 | (n >> 8), n & 0xFF]) + payload[:6 - o], ext_addr)
            pos, sn = 6 - o, 1
            while pos < n:
                bs, stmin = self._wait_fc(fc_rx_id, rx_ext)
                sent = 0
                while pos < n and (bs == 0 or sent < bs):
                    if stmin:
                        time.sleep(stmin)
                    self._tx(tx_id, bytes([0x20 | sn]) + payload[pos:pos + 7 - o], ext_addr)
                    pos, sn, sent = pos + 7 - o, (sn + 1) & 0x0F, sent + 1

    def _wait_fc(self, fc_rx_id: int, rx_ext: int | None = None) -> tuple[int, float]:
        deadline = time.monotonic() + self.n_bs
        while True:
            left = deadline - time.monotonic()
            if left <= 0:
                raise IsoTpTimeout(f"no Flow Control from 0x{fc_rx_id:03X} within {self.n_bs}s (N_Bs)")
            fr = self.link.recv_frame(left)
            if fr is None:
                continue
            arb, d = fr
            if arb != fc_rx_id or not d:
                continue
            if rx_ext is not None:
                if d[0] != rx_ext:
                    continue
                d = d[1:]
            if not d or d[0] >> 4 != 3:
                continue
            if self.trace:
                self.trace("rx", arb, fr[1])
            fs = d[0] & 0x0F
            if fs == 0:
                return (d[1] if len(d) > 1 else 0), _stmin_seconds(d[2] if len(d) > 2 else 0)
            if fs == 1:   # WAIT
                deadline = time.monotonic() + self.n_bs
                continue
            raise IsoTpError(f"receiver 0x{fc_rx_id:03X} refused the transfer (FC status {fs})")

    # -- receiving
    def collect(self, rx_ids: Iterable[int], match: Callable[[bytes], bool], timeout: float = 1.0,
                expect_one: bool = False, settle: float = 0.15, rx_ext: int | None = None,
                fc_ext: int | None = None) -> list[Message]:
        """Collect matching ISO-TP messages from ``rx_ids`` for up to ``timeout`` seconds.
        ``expect_one`` returns at the first one (physical request); otherwise collection
        ends ``settle`` s after the last reply once no transfer is in flight (functional).
        ``rx_ext``: only frames whose first byte is this address (extended addressing);
        ``fc_ext``: address byte for our Flow Control (default ``rx_ext``)."""
        ids = set(rx_ids)
        fc_ext = rx_ext if fc_ext is None else fc_ext
        out: list[Message] = []
        st: dict[int, _Rx] = {}
        t_end = time.monotonic() + timeout
        last_done: float | None = None
        while True:
            now = time.monotonic()
            limit = t_end
            if st:
                limit = max(limit, min(s.deadline for s in st.values()))
            elif last_done is not None:
                limit = min(limit, last_done + settle)
            left = limit - now
            if left <= 0:
                break
            fr = self.link.recv_frame(left)
            if fr is None:
                continue
            arb, raw = fr
            if arb not in ids or not raw:
                continue
            d = raw
            if rx_ext is not None:
                if raw[0] != rx_ext:
                    continue
                d = raw[1:]
                if not d:
                    continue
            now = time.monotonic()
            pci, msg = d[0] >> 4, None
            if pci == 0:                                   # Single Frame
                ln = d[0] & 0x0F
                if 1 <= ln <= len(d) - 1:
                    msg = d[1:1 + ln]
            elif pci == 1:                                 # First Frame
                ln = ((d[0] & 0x0F) << 8) | (d[1] if len(d) > 1 else 0)
                first = bytes(d[2:8])
                if ln <= len(d) - 1 or not match(first):
                    continue   # not ours (e.g. another tester's transfer): no Flow Control
                if self.trace:
                    self.trace("rx", arb, raw)
                st[arb] = _Rx(bytearray(first), ln, 1, now + self.n_cr)
                self._send_fc(arb, fc_ext)
                continue
            elif pci == 2:                                 # Consecutive Frame
                s = st.get(arb)
                if s is None:
                    continue
                if self.trace:
                    self.trace("rx", arb, raw)
                if d[0] & 0x0F != s.sn:
                    self.incomplete.append(f"0x{arb:03X}: CF sequence {d[0] & 0x0F} != {s.sn}, dropped")
                    del st[arb]
                    continue
                s.buf += d[1:8]
                s.sn, s.deadline, s.block = (s.sn + 1) & 0x0F, now + self.n_cr, s.block + 1
                if len(s.buf) >= s.total:
                    msg = bytes(s.buf[:s.total])
                    del st[arb]
                else:
                    if self.fc_bs and s.block >= self.fc_bs:
                        s.block = 0
                        self._send_fc(arb, fc_ext)
                    continue
            else:
                continue                                   # Flow Control frames etc.
            if msg is None or not match(msg):
                continue
            if pci == 0 and self.trace:
                self.trace("rx", arb, raw)
            if msg[0] == 0x7F and len(msg) >= 3 and msg[2] == 0x78:   # response pending
                t_end = max(t_end, now + 5.0)                          # P2*CAN
                continue
            out.append(Message(arb, bytes(msg), now, rx_ext))
            last_done = now
            if expect_one:
                break
        for arb, s in st.items():
            self.incomplete.append(f"0x{arb:03X}: got {len(s.buf)}/{s.total} bytes, then N_Cr timeout")
        return out

    def request(self, tx_id: int, payload: bytes, rx_ids: Iterable[int] | None = None,
                timeout: float = 1.0, ext_addr: int | None = None,
                rx_ext: int | None = None) -> list[Message]:
        """Send a read-only request and return the matching replies (may be empty).
        Functional (0x7DF) collects from 7E8..7EF; physical waits for ``fc_target`` inverse
        (tx_id + 8).  ``ext_addr``/``rx_ext``: extended addressing (rx_ext defaults to
        ext_addr, which is what Toyota's 750/758 ECUs echo)."""
        payload = bytes(payload)
        check_read_only(payload)
        functional = tx_id == OBD_FUNCTIONAL
        ids = tuple(rx_ids) if rx_ids is not None else (OBD_RESPONSE_IDS if functional else (tx_id + 8,))
        rx_ext = ext_addr if rx_ext is None else rx_ext
        if functional and len(payload) > 7:
            raise IsoTpError("functional requests must fit a single frame")
        with self.lock:
            self.link.drain()                      # stale frames must not be matched
            self.send(tx_id, payload, fc_rx_id=ids[0], ext_addr=ext_addr, rx_ext=rx_ext)
            return self.collect(ids, response_matcher(payload), timeout, expect_one=not functional,
                                rx_ext=rx_ext, fc_ext=ext_addr)

    def keepalive(self, tx_id: int, interval: float = 2.0, ext_addr: int | None = None,
                  payload: bytes = b"\x3E\x80") -> "TesterPresent":
        """Context manager: send a no-reply TesterPresent to ``tx_id`` every ``interval`` s,
        so a non-default session or a gateway's diagnostic path stays open.  ``3E 80`` is the
        UDS form; KWP2000 ECUs (Toyota's 7B0/7C0/750 ones) reject it and want ``3E 02``."""
        return TesterPresent(self, tx_id, interval, ext_addr, payload)


class TesterPresent:
    """Background TesterPresent keepalive (see ``IsoTp.keepalive``).  A tick is skipped, not
    queued, while a request holds the bus: the request itself resets the ECU's S3 timer."""

    def __init__(self, tp: IsoTp, tx_id: int, interval: float = 2.0, ext_addr: int | None = None,
                 payload: bytes = b"\x3E\x80") -> None:
        if payload[:1] != b"\x3E":
            raise UnsafeRequest("keepalive payload must be a TesterPresent (3E xx)")
        check_read_only(payload)
        self.payload = bytes(payload)
        self.tp, self.tx_id, self.interval, self.ext_addr = tp, tx_id, interval, ext_addr
        self.sent = self.skipped = 0
        self.error: Exception | None = None
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._run, name="tester-present", daemon=True)

    def _run(self) -> None:
        while not self._stop.wait(self.interval):
            if not self.tp.lock.acquire(blocking=False):
                self.skipped += 1
                continue
            try:
                self.tp.send(self.tx_id, self.payload, ext_addr=self.ext_addr)
                self.sent += 1
            except Exception as e:  # noqa: BLE001 - keep the reason, stop the loop
                self.error = e
                return
            finally:
                self.tp.lock.release()

    def __enter__(self) -> "TesterPresent":
        self._thread.start()
        return self

    def __exit__(self, *exc) -> None:
        self._stop.set()
        self._thread.join(self.interval + 2.0)


# --------------------------------------------------------------------------- VIN

def decode_vin(msg: bytes) -> str | None:
    if msg[:3] == b"\x62\xF1\x90":
        raw = msg[3:]
    elif msg[:2] == b"\x49\x02":
        raw = msg[3:]          # 49 02 <NODI=01> <17 chars>
    else:
        return None
    vin = bytes(b for b in raw if 0x30 <= b <= 0x5A).decode("ascii")
    return vin[-17:] if len(vin) >= 17 else None


VIN_STRATEGIES = (
    ("7E0 22 F1 90 (UDS ReadDataByIdentifier, physical)", 0x7E0, b"\x22\xF1\x90"),
    ("7DF 22 F1 90 (UDS ReadDataByIdentifier, functional)", 0x7DF, b"\x22\xF1\x90"),
    ("7E0 09 02 (OBD mode 09 VIN, physical)", 0x7E0, b"\x09\x02"),
    ("7DF 09 02 (OBD mode 09 VIN, functional)", 0x7DF, b"\x09\x02"),
)


def read_vin(tp: IsoTp, strategies=VIN_STRATEGIES, timeout: float = 1.0, stop_at_first: bool = True):
    """Try each strategy in order.  Returns (vin | None, strategy name | None, attempts)
    where attempts is a list of (name, outcome text)."""
    attempts, found, how = [], None, None
    for name, tx, req in strategies:
        replies = tp.request(tx, req, timeout=timeout)
        vins = [(m, decode_vin(m.data)) for m in replies]
        good = [(m, v) for m, v in vins if v]
        if good:
            m, v = good[0]
            attempts.append((name, f"VIN {v} from 0x{m.rx_id:03X}"))
            if found is None:
                found, how = v, name
            if stop_at_first:
                break
        elif replies:
            attempts.append((name, "; ".join(str(m) for m in replies)))
        else:
            attempts.append((name, f"no reply in {timeout:.1f}s"))
    return found, how, attempts
