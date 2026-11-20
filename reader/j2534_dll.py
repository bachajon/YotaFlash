"""Windows SAE J2534-1 (04.04) raw-CAN transport for installed PassThru drivers."""
from __future__ import annotations

import ctypes as C
import os
from pathlib import Path
import sys
import time

from link import CAN_EFF_FLAG, Link, LinkError, _check_frame

CAN = 5
PASS_FILTER = 1
ERR_TIMEOUT = 0x09
ERR_BUFFER_EMPTY = 0x10
RX_INDICATIONS = 0x01 | 0x02 | 0x08
CAN_29BIT_ID = 0x100
REGISTRY_KEY = r"SOFTWARE\PassThruSupport.04.04"
U32 = C.c_uint32
U32_PTR = C.POINTER(U32)


class PassThruMsg(C.Structure):
    _fields_ = [
        ("ProtocolID", U32), ("RxStatus", U32), ("TxFlags", U32),
        ("Timestamp", U32), ("DataSize", U32), ("ExtraDataIndex", U32),
        ("Data", C.c_ubyte * 4128),
    ]


MSG_PTR = C.POINTER(PassThruMsg)


def _load_driver(name: str):
    if sys.platform != "win32":
        raise LinkError("Windows is required for installed J2534 DLLs")
    import winreg

    if not name or "\\" in name or "/" in name:
        raise LinkError("Select a J2534 driver by its registered key name")
    try:
        with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, REGISTRY_KEY + "\\" + name) as key:
            library, _ = winreg.QueryValueEx(key, "FunctionLibrary")
    except OSError as exc:
        raise LinkError(
            f"J2534 driver {name!r} is missing from this Python interpreter's registry view. "
            "Install the vendor driver and use Python with matching 32-bit or 64-bit architecture."
        ) from exc

    path = Path(os.path.expandvars(library))
    if not path.is_absolute() or not path.is_file():
        raise LinkError(f"J2534 driver {name!r} has an invalid FunctionLibrary path: {path}")
    try:
        return C.WinDLL(str(path))
    except OSError as exc:
        raise LinkError(
            f"Cannot load J2534 driver {name!r}: {exc}. Check driver installation and Python bitness."
        ) from exc


class J2534DllLink(Link):
    def __init__(self, driver: str, baud: int = 500000, pad: int = 0) -> None:
        super().__init__()
        self.pad = pad
        self.device: int | None = None
        self.channel: int | None = None
        self.api = _load_driver(driver)
        for name, args in (
            ("PassThruOpen", [C.c_void_p, U32_PTR]),
            ("PassThruClose", [U32]),
            ("PassThruConnect", [U32, U32, U32, U32, U32_PTR]),
            ("PassThruDisconnect", [U32]),
            ("PassThruStartMsgFilter", [U32, U32, MSG_PTR, MSG_PTR, MSG_PTR, U32_PTR]),
            ("PassThruWriteMsgs", [U32, MSG_PTR, U32_PTR, U32]),
            ("PassThruReadMsgs", [U32, MSG_PTR, U32_PTR, U32]),
            ("PassThruGetLastError", [C.POINTER(C.c_char)]),
        ):
            function = getattr(self.api, name)
            function.argtypes = args
            function.restype = C.c_int32

        identifier = U32()
        self._check("PassThruOpen", self.api.PassThruOpen(None, C.byref(identifier)))
        self.device = identifier.value
        try:
            self._check("PassThruConnect", self.api.PassThruConnect(
                self.device, CAN, 0, baud, C.byref(identifier)
            ))
            self.channel = identifier.value
            mask = self._message(bytes(4))
            pattern = self._message(bytes(4))
            self._check("PassThruStartMsgFilter", self.api.PassThruStartMsgFilter(
                self.channel, PASS_FILTER, C.byref(mask), C.byref(pattern), None, C.byref(identifier)
            ))
        except BaseException:
            self.close()
            raise

    @staticmethod
    def _message(data: bytes) -> PassThruMsg:
        message = PassThruMsg(ProtocolID=CAN, DataSize=len(data))
        message.Data[:len(data)] = data
        return message

    def _check(self, operation: str, status: int) -> None:
        if status:
            detail = C.create_string_buffer(256)
            self.api.PassThruGetLastError(detail)
            raise LinkError(f"{operation} failed (0x{status:02X}): {detail.value.decode(errors='replace')}")

    def send_frame(self, arb_id: int, data: bytes) -> None:
        frame = _check_frame(arb_id, data, self.pad)
        message = self._message(arb_id.to_bytes(4, "big") + frame)
        count = U32(1)
        self._check("PassThruWriteMsgs", self.api.PassThruWriteMsgs(
            self.channel, C.byref(message), C.byref(count), 1000
        ))
        if count.value != 1:
            raise LinkError("PassThruWriteMsgs returned without sending the frame")
        self.tx_frames += 1

    def recv_frame(self, timeout: float) -> tuple[int, bytes] | None:
        deadline = time.monotonic() + max(timeout, 0)
        while True:
            message = PassThruMsg()
            count = U32(1)
            milliseconds = max(0, int((deadline - time.monotonic()) * 1000))
            status = self.api.PassThruReadMsgs(
                self.channel, C.byref(message), C.byref(count), milliseconds
            )
            if status not in (ERR_TIMEOUT, ERR_BUFFER_EMPTY):
                self._check("PassThruReadMsgs", status)
            if (count.value == 1 and message.ProtocolID == CAN
                    and 4 <= message.DataSize <= 12 and not message.RxStatus & RX_INDICATIONS):
                data = bytes(message.Data[:message.DataSize])
                arb_id = int.from_bytes(data[:4], "big")
                if message.RxStatus & CAN_29BIT_ID or arb_id > 0x7FF:
                    arb_id = (arb_id & 0x1FFFFFFF) | CAN_EFF_FLAG
                self.rx_frames += 1
                return arb_id, data[4:]
            if time.monotonic() >= deadline:
                return None
            if not count.value or status:
                time.sleep(min(0.001, max(0, deadline - time.monotonic())))

    def close(self) -> None:
        try:
            if self.channel is not None:
                self.api.PassThruDisconnect(self.channel)
                self.channel = None
        finally:
            if self.device is not None:
                self.api.PassThruClose(self.device)
                self.device = None
