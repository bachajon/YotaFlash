"""link -- stdlib-only, frame-level CAN link used by the reader (interface-agnostic).

Every transport exposes the same three calls:

    send_frame(arb_id: int, data: bytes)            one classic CAN frame, 11-bit id, padded to 8 bytes
    recv_frame(timeout: float) -> (arb_id, data) | None
    close()

Transports (pick one with open_link("<url>")):

    tcp://192.168.0.10:3333        slcan over TCP: WiCAN socket server ``slcan0``.
                                   Needs a connection row  can <-slcan-> slcan0  (see README).
    serial://COM5                  slcan over the CH342 USB serial port (endpoint ``usb_obd``).
    serial:///dev/cu.wchusbserialX Needs a connection row  can <-slcan-> usb_obd.
    j2534://192.168.0.10:6809      WiCAN's J2534 wire protocol (raw CAN channel) spoken natively,
                                   no PassThru DLL needed.  J2534 server must be enabled.
    j2534dll://Driver key         Windows registry name of an installed J2534 04.04 driver.

Frames are returned as ``(arb_id, data)``.  Extended (29-bit) frames, which a car's OBD
port may also carry, are returned with ``CAN_EFF_FLAG`` OR-ed into ``arb_id``.
"""
from __future__ import annotations

import collections
import os
import queue
import select
import socket
import struct
import sys
import threading
import time
from urllib.parse import unquote

__all__ = [
    "CAN_EFF_FLAG", "LinkError", "Link", "TcpSlcanLink", "SerialSlcanLink",
    "J2534TcpLink", "open_link", "list_serial_ports",
]

CAN_EFF_FLAG = 0x80000000  # same convention as Linux SocketCAN
DEFAULT_HOST = "192.168.0.10"  # WiCAN's own hotspot address


class LinkError(Exception):
    """Transport-level failure (connection lost, device refused a command...)."""


def _check_frame(arb_id: int, data: bytes, pad: int) -> bytes:
    if not 0 <= arb_id <= 0x7FF:
        raise ValueError(f"arb_id 0x{arb_id:X} is not an 11-bit CAN id")
    data = bytes(data)
    if len(data) > 8:
        raise ValueError(f"classic CAN carries at most 8 data bytes, got {len(data)}")
    return data + bytes([pad]) * (8 - len(data))


class Link:
    """Base class: context manager plus counters every transport keeps."""

    def __init__(self) -> None:
        self.tx_frames = 0
        self.rx_frames = 0

    def send_frame(self, arb_id: int, data: bytes) -> None:  # pragma: no cover - interface
        raise NotImplementedError

    def recv_frame(self, timeout: float) -> tuple[int, bytes] | None:  # pragma: no cover
        raise NotImplementedError

    def close(self) -> None:  # pragma: no cover - interface
        raise NotImplementedError

    def drain(self, duration: float = 0.0) -> int:
        """Discard frames already queued (and those arriving within ``duration`` s)."""
        n = 0
        end = time.monotonic() + duration
        while True:
            left = end - time.monotonic()
            if self.recv_frame(max(left, 0.0)) is None:
                return n
            n += 1

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> None:
        self.close()


# --------------------------------------------------------------------------- slcan

class SlcanCodec:
    """Lawicel/slcan ASCII framing.  Decodes t/T data frames, skips everything else
    (remote frames, ``z``/``Z`` TX acks, bare CR acks, BEL errors)."""

    def __init__(self) -> None:
        self._buf = bytearray()
        self.frames: collections.deque[tuple[int, bytes]] = collections.deque()
        self.errors = 0       # BEL replies from the device
        self.bad_lines = 0    # lines we could not parse

    @staticmethod
    def encode(arb_id: int, data: bytes) -> bytes:
        return b"t%03X%d%s\r" % (arb_id, len(data), data.hex().upper().encode())

    def feed(self, chunk: bytes) -> None:
        self._buf += chunk
        while True:
            # A line ends at CR (slcan) or LF (tolerated); BEL is a one-byte error reply.
            cut = -1
            for i, b in enumerate(self._buf):
                if b in (0x0D, 0x0A, 0x07):
                    cut = i
                    break
            if cut < 0:
                if len(self._buf) > 4096:  # garbage with no terminator: resync
                    self._buf.clear()
                    self.bad_lines += 1
                return
            line = bytes(self._buf[:cut])
            term = self._buf[cut]
            del self._buf[:cut + 1]
            if term == 0x07:
                self.errors += 1
            if line:
                self._parse(line)

    def _parse(self, line: bytes) -> None:
        kind = line[:1]
        try:
            if kind == b"t":
                arb_id, dlc, off = int(line[1:4], 16), int(line[4:5], 16), 5
            elif kind == b"T":
                arb_id, dlc, off = int(line[1:9], 16) | CAN_EFF_FLAG, int(line[9:10], 16), 10
            else:
                return  # r/R remote, z/Z ack, V/N replies, console noise
            if dlc > 8:
                raise ValueError("dlc")
            hexdata = line[off:off + 2 * dlc]
            if len(hexdata) != 2 * dlc:
                raise ValueError("short")
            # anything after the data is the optional 4-hex-digit slcan timestamp
            self.frames.append((arb_id, bytes.fromhex(hexdata.decode())))
        except ValueError:
            self.bad_lines += 1


class _SlcanLink(Link):
    """slcan framing over any byte stream that implements _write / _read(timeout)."""

    def __init__(self, init_cmds: tuple[str, ...] = (), pad: int = 0x00) -> None:
        super().__init__()
        self.codec = SlcanCodec()
        self.pad = pad
        self._wlock = threading.Lock()   # writers may be on several threads (keepalive)
        for cmd in init_cmds:  # e.g. ("C", "S6", "O") for generic slcan dongles
            self._write(cmd.encode() + b"\r")
            time.sleep(0.05)

    def send_frame(self, arb_id: int, data: bytes) -> None:
        line = SlcanCodec.encode(arb_id, _check_frame(arb_id, data, self.pad))
        with self._wlock:
            self._write(line)
            self.tx_frames += 1

    def recv_frame(self, timeout: float) -> tuple[int, bytes] | None:
        deadline = time.monotonic() + max(timeout, 0.0)
        while True:
            if self.codec.frames:
                self.rx_frames += 1
                return self.codec.frames.popleft()
            left = deadline - time.monotonic()
            chunk = self._read(max(left, 0.0))
            if chunk:
                self.codec.feed(chunk)
            elif left <= 0:
                return None

    # transport hooks
    def _write(self, b: bytes) -> None:  # pragma: no cover - interface
        raise NotImplementedError

    def _read(self, timeout: float) -> bytes:  # pragma: no cover - interface
        raise NotImplementedError


class TcpSlcanLink(_SlcanLink):
    """slcan over TCP (WiCAN socket server ``slcan0``, default port 3333).

    The WiCAN translator streams frames as soon as a client connects and parses
    ``t``/``T`` lines from the client; it does not need (or answer) ``S6``/``O``.
    """

    def __init__(self, host: str = DEFAULT_HOST, port: int = 3333, connect_timeout: float = 5.0,
                 init_cmds: tuple[str, ...] = (), pad: int = 0x00) -> None:
        self.addr = (host, port)
        try:
            self.sock = socket.create_connection(self.addr, timeout=connect_timeout)
        except OSError as e:
            raise LinkError(f"cannot connect to slcan server {host}:{port}: {e}") from e
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.sock.setblocking(False)
        super().__init__(init_cmds, pad)

    def _write(self, b: bytes) -> None:
        view = memoryview(b)
        try:
            while view:
                try:
                    view = view[self.sock.send(view):]
                except BlockingIOError:
                    select.select([], [self.sock], [], 1.0)
        except OSError as e:
            raise LinkError(f"slcan TCP send failed: {e}") from e

    def _read(self, timeout: float) -> bytes:
        r, _, _ = select.select([self.sock], [], [], timeout)
        if not r:
            return b""
        try:
            b = self.sock.recv(65536)
        except BlockingIOError:
            return b""
        except OSError as e:
            raise LinkError(f"slcan TCP receive failed: {e}") from e
        if not b:
            raise LinkError("slcan TCP connection closed by the WiCAN")
        return b

    def close(self) -> None:
        try:
            self.sock.close()
        except OSError:
            pass


# --------------------------------------------------------------------------- serial

class _PosixSerial:
    """Raw termios serial port (macOS /dev/cu.*, Linux /dev/tty*)."""

    def __init__(self, path: str, baud: int) -> None:
        import termios
        import tty
        self.fd = os.open(path, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
        try:
            tty.setraw(self.fd)
            attrs = termios.tcgetattr(self.fd)
            attrs[2] |= termios.CLOCAL | termios.CREAD
            attrs[2] &= ~termios.HUPCL          # do not drop DTR on close
            attrs[2] &= ~getattr(termios, "CRTSCTS", 0)
            speed = getattr(termios, f"B{baud}", None)
            if speed is not None:
                attrs[4] = attrs[5] = speed
            termios.tcsetattr(self.fd, termios.TCSANOW, attrs)
            if speed is None and sys.platform == "darwin":
                import fcntl
                IOSSIOSPEED = 0x80045402  # macOS: arbitrary baud rates
                fcntl.ioctl(self.fd, IOSSIOSPEED, struct.pack("I", baud))
            elif speed is None:
                raise LinkError(f"baud {baud} not supported by termios on this OS")
            termios.tcflush(self.fd, termios.TCIOFLUSH)
        except Exception:
            os.close(self.fd)
            raise

    def write(self, b: bytes) -> None:
        view = memoryview(b)
        while view:
            try:
                n = os.write(self.fd, view)
                view = view[n:]
            except BlockingIOError:
                select.select([], [self.fd], [], 1.0)

    def read(self, timeout: float) -> bytes:
        r, _, _ = select.select([self.fd], [], [], timeout)
        if not r:
            return b""
        try:
            return os.read(self.fd, 65536)
        except BlockingIOError:
            return b""

    def close(self) -> None:
        os.close(self.fd)


class _WinSerial:
    """Win32 COM port via ctypes (CreateFileW / ReadFile / WriteFile).

    DTR and RTS are held de-asserted so an ESP32 auto-reset circuit, if wired to the
    CH342, is never pulsed."""

    def __init__(self, port: str, baud: int) -> None:
        import ctypes
        from ctypes import wintypes as wt
        self._ct, self._wt = ctypes, wt
        k32 = ctypes.WinDLL("kernel32", use_last_error=True)
        self._k32 = k32
        k32.CreateFileW.restype = wt.HANDLE
        k32.CreateFileW.argtypes = [wt.LPCWSTR, wt.DWORD, wt.DWORD, wt.LPVOID, wt.DWORD, wt.DWORD, wt.HANDLE]
        k32.ReadFile.argtypes = [wt.HANDLE, wt.LPVOID, wt.DWORD, ctypes.POINTER(wt.DWORD), wt.LPVOID]
        k32.WriteFile.argtypes = [wt.HANDLE, wt.LPCVOID, wt.DWORD, ctypes.POINTER(wt.DWORD), wt.LPVOID]
        k32.CloseHandle.argtypes = [wt.HANDLE]
        for fn in ("GetCommState", "SetCommState", "SetCommTimeouts"):
            getattr(k32, fn).argtypes = [wt.HANDLE, wt.LPVOID]
        k32.PurgeComm.argtypes = [wt.HANDLE, wt.DWORD]

        class DCB(ctypes.Structure):
            _fields_ = [("DCBlength", wt.DWORD), ("BaudRate", wt.DWORD), ("fFlags", wt.DWORD),
                        ("wReserved", wt.WORD), ("XonLim", wt.WORD), ("XoffLim", wt.WORD),
                        ("ByteSize", wt.BYTE), ("Parity", wt.BYTE), ("StopBits", wt.BYTE),
                        ("XonChar", ctypes.c_char), ("XoffChar", ctypes.c_char),
                        ("ErrorChar", ctypes.c_char), ("EofChar", ctypes.c_char),
                        ("EvtChar", ctypes.c_char), ("wReserved1", wt.WORD)]

        class COMMTIMEOUTS(ctypes.Structure):
            _fields_ = [("ReadIntervalTimeout", wt.DWORD), ("ReadTotalTimeoutMultiplier", wt.DWORD),
                        ("ReadTotalTimeoutConstant", wt.DWORD), ("WriteTotalTimeoutMultiplier", wt.DWORD),
                        ("WriteTotalTimeoutConstant", wt.DWORD)]

        self._COMMTIMEOUTS = COMMTIMEOUTS
        name = port if port.startswith("\\\\.\\") else "\\\\.\\" + port
        GENERIC_RW, OPEN_EXISTING = 0xC0000000, 3
        h = k32.CreateFileW(name, GENERIC_RW, 0, None, OPEN_EXISTING, 0, None)
        if h in (None, wt.HANDLE(-1).value):
            raise LinkError(f"cannot open {port}: WinError {ctypes.get_last_error()}")
        self.h = h
        dcb = DCB()
        dcb.DCBlength = ctypes.sizeof(DCB)
        if not k32.GetCommState(h, ctypes.byref(dcb)):
            self.close()
            raise LinkError(f"GetCommState({port}) failed: WinError {ctypes.get_last_error()}")
        dcb.BaudRate = baud
        dcb.ByteSize, dcb.Parity, dcb.StopBits = 8, 0, 0  # 8N1
        # fBinary=1; fDtrControl=DISABLE(0); fRtsControl=DISABLE(0); no flow control / XON-XOFF
        dcb.fFlags = 0x0001
        if not k32.SetCommState(h, ctypes.byref(dcb)):
            self.close()
            raise LinkError(f"SetCommState({port}, {baud}) failed: WinError {ctypes.get_last_error()}")
        k32.PurgeComm(h, 0x000F)
        self._timeout_ms = None
        self._set_timeout(0)

    def _set_timeout(self, ms: int) -> None:
        if ms == self._timeout_ms:
            return
        MAXDWORD = 0xFFFFFFFF
        t = self._COMMTIMEOUTS()
        if ms <= 0:   # return immediately with whatever is buffered
            t.ReadIntervalTimeout, t.ReadTotalTimeoutMultiplier, t.ReadTotalTimeoutConstant = MAXDWORD, 0, 0
        else:         # return as soon as >=1 byte is there, else after ms
            t.ReadIntervalTimeout, t.ReadTotalTimeoutMultiplier, t.ReadTotalTimeoutConstant = MAXDWORD, MAXDWORD, ms
        t.WriteTotalTimeoutConstant = 2000
        self._k32.SetCommTimeouts(self.h, self._ct.byref(t))
        self._timeout_ms = ms

    def write(self, b: bytes) -> None:
        n = self._wt.DWORD()
        if not self._k32.WriteFile(self.h, b, len(b), self._ct.byref(n), None) or n.value != len(b):
            raise LinkError(f"serial write failed: WinError {self._ct.get_last_error()}")

    def read(self, timeout: float) -> bytes:
        self._set_timeout(int(timeout * 1000))
        buf = self._ct.create_string_buffer(65536)
        n = self._wt.DWORD()
        if not self._k32.ReadFile(self.h, buf, len(buf), self._ct.byref(n), None):
            raise LinkError(f"serial read failed: WinError {self._ct.get_last_error()}")
        return buf.raw[:n.value]

    def close(self) -> None:
        if getattr(self, "h", None):
            self._k32.CloseHandle(self.h)
            self.h = None


class SerialSlcanLink(_SlcanLink):
    """slcan over the WiCAN's CH342 USB serial port (endpoint ``usb_obd``).

    ``port`` is ``COM5`` on Windows or ``/dev/cu.wchusbserial...`` on macOS.  The WiCAN runs
    this UART at 2 000 000 baud (115200 reads garbage).  It is the CH342's second interface
    ("SERIAL-B", COM5 here); ``python wican.py ports`` finds it.
    """

    def __init__(self, port: str, baud: int = 2000000, init_cmds: tuple[str, ...] = (),
                 pad: int = 0x00) -> None:
        self.port = port
        try:
            self.ser = _WinSerial(port, baud) if os.name == "nt" else _PosixSerial(port, baud)
        except OSError as e:
            raise LinkError(f"cannot open serial port {port}: {e}") from e
        super().__init__(init_cmds, pad)

    def _write(self, b: bytes) -> None:
        self.ser.write(b)

    def _read(self, timeout: float) -> bytes:
        # Short slices: on Windows a synchronous ReadFile blocks a concurrent WriteFile
        # (the keepalive thread) until it returns.  recv_frame() loops for longer waits.
        return self.ser.read(min(timeout, 0.1))

    def close(self) -> None:
        self.ser.close()


def list_serial_ports() -> list[str]:
    """CH342 candidates: COM ports on Windows, /dev/cu.wchusbserial* on macOS."""
    if os.name == "nt":
        import winreg
        ports = []
        try:
            with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, r"HARDWARE\DEVICEMAP\SERIALCOMM") as k:
                i = 0
                while True:
                    try:
                        dev, val, _ = winreg.EnumValue(k, i)
                    except OSError:
                        break
                    ports.append(val)
                    i += 1
        except OSError:
            pass
        return sorted(ports, key=lambda p: int(p[3:]) if p[3:].isdigit() else 0)
    import glob
    return sorted(glob.glob("/dev/cu.wchusbserial*") + glob.glob("/dev/cu.usbserial*")
                  + glob.glob("/dev/ttyACM*") + glob.glob("/dev/ttyUSB*"))


# --------------------------------------------------------------------------- J2534 wire

class J2534Error(LinkError):
    NAMES = {0x00: "NOERROR", 0x01: "ERR_NOT_SUPPORTED", 0x02: "ERR_INVALID_CHANNEL_ID",
             0x03: "ERR_INVALID_PROTOCOL_ID", 0x07: "ERR_FAILED", 0x08: "ERR_DEVICE_NOT_CONNECTED",
             0x09: "ERR_TIMEOUT", 0x0A: "ERR_INVALID_MSG", 0x0E: "ERR_DEVICE_IN_USE",
             0x10: "ERR_BUFFER_EMPTY", 0x18: "ERR_INVALID_BAUDRATE"}

    def __init__(self, what: str, status: int) -> None:
        self.status = status
        super().__init__(f"{what}: {self.NAMES.get(status, 'status 0x%02X' % status)}")


class J2534TcpLink(Link):
    """WiCAN J2534 server (TCP 6809) driven over its wire protocol, raw CAN channel.

    Framing (from MeatPi's own bench scripts): header ``<HBBHHI`` = magic 0x4A35,
    version 1, type, seq, channel, payload length.  Requests are answered by an ACK
    (status u32 [, result u32]); bus traffic arrives asynchronously as RX_MSG.
    With the J2534 "Exclusive bus" option (default on) the WiCAN pauses AutoPID while
    this client is attached, so the bus carries only the vehicle's own traffic.
    """
    MAGIC = 0x4A35
    HDR = struct.Struct("<HBBHHI")
    MSG = struct.Struct("<IIIIII")  # protocol, rx_status, tx_flags, timestamp, extra, data size
    HELLO, OPEN, CLOSE, CONNECT, DISCONNECT, WRITE_MSGS, START_FILTER = 0x01, 0x02, 0x03, 0x04, 0x05, 0x10, 0x11
    ACK, RX_MSG = 0x80, 0x81
    PROT_CAN = 5
    PASS_FILTER = 1
    RX_TX_MSG_TYPE, RX_START_OF_MESSAGE, RX_TX_INDICATION, RX_CAN_29BIT = 0x01, 0x02, 0x08, 0x100

    def __init__(self, host: str = DEFAULT_HOST, port: int = 6809, baud: int = 500000,
                 connect_timeout: float = 5.0, pass_filter: bool = False, pad: int = 0x00) -> None:
        super().__init__()
        self.pad = pad
        try:
            self.sock = socket.create_connection((host, port), timeout=connect_timeout)
        except OSError as e:
            raise LinkError(f"cannot connect to J2534 server {host}:{port}: {e} "
                            "(is J2534 enabled on the WiCAN?)") from e
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.sock.settimeout(None)
        self._seq = 0
        self._send_lock = threading.Lock()
        self._acks: dict[int, tuple[int, int | None]] = {}
        self._ack_cv = threading.Condition()
        self._rx: queue.Queue[tuple[int, bytes]] = queue.Queue()
        self._dead: Exception | None = None
        self._reader = threading.Thread(target=self._read_loop, name="j2534-rx", daemon=True)
        self._reader.start()
        self.channel = 0
        st, ver = self._call(self.HELLO)
        if st:
            raise J2534Error("HELLO", st)
        self.wire_version = ver
        st, self.device_id = self._call(self.OPEN)
        if st:
            raise J2534Error("OPEN", st)
        st, ch = self._call(self.CONNECT, payload=struct.pack("<III", self.PROT_CAN, 0, baud))
        if st:
            raise J2534Error(f"CONNECT CAN {baud} bit/s", st)
        self.channel = ch or 0
        if pass_filter:  # J2534-1 semantics: pass everything (mask 0 / pattern 0)
            m = self.MSG.pack(self.PROT_CAN, 0, 0, 0, 0, 4) + b"\0\0\0\0"
            st, _ = self._call(self.START_FILTER, self.channel, struct.pack("<I", self.PASS_FILTER) + m + m)
            if st:
                raise J2534Error("START_MSG_FILTER pass-all", st)

    # -- wire plumbing
    def _recvn(self, n: int) -> bytes:
        b = bytearray()
        while len(b) < n:
            chunk = self.sock.recv(n - len(b))
            if not chunk:
                raise LinkError("J2534 connection closed by the WiCAN")
            b += chunk
        return bytes(b)

    def _read_loop(self) -> None:
        try:
            while True:
                magic, _ver, mtype, seq, _ch, length = self.HDR.unpack(self._recvn(self.HDR.size))
                if magic != self.MAGIC:
                    raise LinkError(f"J2534 stream out of sync (magic 0x{magic:04X})")
                body = self._recvn(length) if length else b""
                if mtype == self.ACK:
                    status = struct.unpack_from("<I", body, 0)[0] if len(body) >= 4 else 0xFF
                    result = struct.unpack_from("<I", body, 4)[0] if len(body) >= 8 else None
                    with self._ack_cv:
                        self._acks[seq] = (status, result)
                        self._ack_cv.notify_all()
                elif mtype == self.RX_MSG and len(body) >= self.MSG.size:
                    _prot, rx_status, _txf, _ts, _extra, size = self.MSG.unpack_from(body, 0)
                    if rx_status & (self.RX_TX_MSG_TYPE | self.RX_START_OF_MESSAGE | self.RX_TX_INDICATION):
                        continue  # our own TX echo / indications, not bus traffic
                    d = body[self.MSG.size:self.MSG.size + size]
                    if len(d) < 4:
                        continue
                    arb = struct.unpack(">I", d[:4])[0]
                    if rx_status & self.RX_CAN_29BIT or arb > 0x7FF:
                        arb = (arb & 0x1FFFFFFF) | CAN_EFF_FLAG
                    self._rx.put((arb, d[4:]))
        except Exception as e:  # noqa: BLE001 - surface any reader death to callers
            self._dead = e
            with self._ack_cv:
                self._ack_cv.notify_all()

    def _call(self, mtype: int, channel: int = 0, payload: bytes = b"", timeout: float = 5.0):
        with self._send_lock:
            self._seq = (self._seq + 1) & 0xFFFF or 1
            seq = self._seq
            try:
                self.sock.sendall(self.HDR.pack(self.MAGIC, 1, mtype, seq, channel, len(payload)) + payload)
            except OSError as e:
                raise LinkError(f"J2534 send failed: {e}") from e
        end = time.monotonic() + timeout
        with self._ack_cv:
            while seq not in self._acks:
                if self._dead:
                    raise LinkError(f"J2534 reader stopped: {self._dead}")
                left = end - time.monotonic()
                if left <= 0:
                    raise LinkError(f"J2534 call 0x{mtype:02X} got no ACK in {timeout}s")
                self._ack_cv.wait(left)
            return self._acks.pop(seq)

    # -- Link API
    def send_frame(self, arb_id: int, data: bytes) -> None:
        data = _check_frame(arb_id, data, self.pad)
        d = struct.pack(">I", arb_id) + data
        msg = self.MSG.pack(self.PROT_CAN, 0, 0, 0, 0, len(d)) + d
        st, _ = self._call(self.WRITE_MSGS, self.channel, struct.pack("<I", 1) + msg)
        if st:
            raise J2534Error(f"WRITE_MSGS 0x{arb_id:03X}", st)
        self.tx_frames += 1

    def recv_frame(self, timeout: float) -> tuple[int, bytes] | None:
        if self._dead and self._rx.empty():
            raise LinkError(f"J2534 reader stopped: {self._dead}")
        try:
            fr = self._rx.get(timeout=max(timeout, 0.0)) if timeout > 0 else self._rx.get_nowait()
        except queue.Empty:
            return None
        self.rx_frames += 1
        return fr

    def close(self) -> None:
        try:
            if self.channel and not self._dead:
                self._call(self.DISCONNECT, self.channel, timeout=2.0)
            if not self._dead:
                self._call(self.CLOSE, timeout=2.0)
        except LinkError:
            pass
        finally:
            try:
                self.sock.close()
            except OSError:
                pass


# --------------------------------------------------------------------------- factory

def open_link(url: str, **kw) -> Link:
    """``tcp://host[:3333]`` | ``serial://COM5[?baud=2000000]`` | ``serial:///dev/cu.x`` |
    ``j2534://host[:6809]`` | ``j2534dll://Driver key``.
    A bare ``COMn`` or ``/dev/...`` means serial."""
    if url.upper().startswith("COM") or url.startswith("/dev/"):
        url = "serial://" + url
    scheme, _, rest = url.partition("://")
    query = {}
    if "?" in rest:
        rest, q = rest.split("?", 1)
        query = dict(p.split("=", 1) for p in q.split("&") if "=" in p)
    if scheme == "sim":                     # in-process virtual ECU -- no hardware, no car
        from selftest import SimEcuLink, sim_image
        from read_ecu import FLASH_SIZES
        s = query.get("size", "2M")
        return SimEcuLink(sim_image(FLASH_SIZES.get(s) or int(str(s), 0)))
    if not rest:
        raise ValueError(f"bad link url {url!r}")
    if scheme == "serial":
        return SerialSlcanLink(rest, baud=int(query.get("baud", 2000000)), **kw)
    if scheme == "j2534dll":
        from j2534_dll import J2534DllLink
        return J2534DllLink(unquote(rest), **kw)
    host, _, port = rest.partition(":")
    host = host or DEFAULT_HOST
    if scheme in ("tcp", "slcan"):
        return TcpSlcanLink(host, int(port or 3333), **kw)
    if scheme == "j2534":
        return J2534TcpLink(host, int(port or 6809), **kw)
    raise ValueError(f"unknown link scheme {scheme!r}")
