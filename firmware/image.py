#!/usr/bin/env python3
"""Offline Toyota Gen-2 firmware input, checksum preparation and reporting."""
from __future__ import annotations

import argparse
from configparser import ConfigParser, Error as ConfigError
from dataclasses import dataclass
from hashlib import sha256
from pathlib import Path
import re
import struct
import sys

from .cuw import decode_image_payload, decode_native_records, parse_cuw, parse_native_records
from .checksum import (
    ENGINE_SIZES, TCM_SIZE, calibration_id, checksum_profile, cvn, fix, read_stored,
)

FINALIZE_SEED = 0x3D38E359
_CUW_MAGIC = b"\x00CALIBRATION\x00"
_ID = re.compile(r"8966[35]-[0-9A-Z]{5}-[0-9A-Z]?")
_MANIFEST_CID = re.compile(r"[0-9A-Z]{12}")


@dataclass(frozen=True)
class CuwTarget:
    protocol: str
    cpu_type: str
    destination: str
    sources: tuple[str, ...]


@dataclass(frozen=True)
class Firmware:
    name: str
    image: bytes
    format: str
    cuw_target: CuwTarget | None = None

    @property
    def calibration(self) -> str:
        return calibration_id(self.image)

    @property
    def module(self) -> str:
        return "engine" if self.calibration.startswith("89663-") else "gearbox"

    def checksums_match(self) -> bool:
        profile = checksum_profile(self.image)
        return profile is not None and read_stored(self.image) == cvn(self.image, profile[1])

    def corrected(self) -> bytes:
        profile = checksum_profile(self.image)
        if profile is None:
            raise ValueError(f"{self.calibration}: no checksum profile for this calibration and size")
        return fix(self.image, profile[1])


def _identify(name: str, image: bytes, kind: str, *, targets: dict[str, CuwTarget] | None = None) -> Firmware:
    cal = calibration_id(image)
    if not _ID.fullmatch(cal):
        raise ValueError(f"{name}: no Toyota Gen-2 calibration ID at 0x100C")
    sizes = ENGINE_SIZES if cal.startswith("89663-") else {TCM_SIZE}
    if len(image) not in sizes:
        raise ValueError(f"{name}: {cal} has an unsupported or incomplete image size {len(image):#x}")
    target = None
    if targets is not None:
        key = cal[:11].replace("-", "") + "00"
        target = targets.get(key)
        if target is None:
            raise ValueError(f"{name}: embedded calibration {cal} has no matching CUW manifest entry")
    return Firmware(name, image, kind, target)


def _cuw_targets(metadata: str) -> dict[str, CuwTarget]:
    cfg = ConfigParser(interpolation=None)
    targets = {}
    try:
        cfg.read_string(metadata)
        protocol = cfg["Vehicle"]["ContactType"]
        for name in cfg.sections():
            if not re.fullmatch(r"CPU\d+", name):
                continue
            section = cfg[name]
            dest = section["NewCID"]
            cpu_type = section["CPUType"]
            sources = tuple(section[k] for k in section if re.fullmatch(r"\d+_targetcalibration", k))
            if (
                dest in targets or len(sources) != section.getint("NumberOfTargets")
                or not all(_MANIFEST_CID.fullmatch(value) for value in (dest, *sources))
            ):
                raise ValueError(f"invalid calibration list in CUW manifest section {name}")
            targets[dest] = CuwTarget(protocol, cpu_type, dest, sources)
    except (ConfigError, KeyError) as exc:
        raise ValueError(f"invalid CUW manifest: {exc}") from exc
    return targets


def load_firmware(path: Path) -> list[Firmware]:
    """Load plaintext BIN, complete native ZV, or each attachment of a valid CUW."""
    data = path.read_bytes()
    if path.suffix.lower() == ".cuw" or data.startswith(_CUW_MAGIC):
        container = parse_cuw(data)
        if not container.attachments:
            raise ValueError("CUW contains no calibration attachments")
        targets = _cuw_targets(container.metadata_text)
        images = [
            _identify(f"attachment {index}: {attachment.name}", decode_image_payload(attachment.payload), "CUW",
                      targets=targets)
            for index, attachment in enumerate(container.attachments, 1)
        ]
        if len(images) != len(targets) or len({fw.cuw_target for fw in images}) != len(images):
            raise ValueError("CUW manifest and attachment calibration lists differ")
        return images
    if data.startswith(b"ZV"):
        return [_identify(path.name, decode_native_records(parse_native_records(data)), "native ZV")]
    return [_identify(path.name, data, "plaintext BIN")]


def select_firmware(images: list[Firmware], module: str | None, calibration: str | None) -> Firmware:
    matches = [
        fw for fw in images
        if (module is None or fw.module == module) and (calibration is None or fw.calibration == calibration)
    ]
    if len(matches) != 1:
        available = ", ".join(f"{fw.module} {fw.calibration}" for fw in images)
        raise ValueError(f"select one image with --module or --calibration (available: {available})")
    return matches[0]


def finalize_command(image: bytes) -> bytes:
    """Calculate the Gen-2 finalizer from plaintext, excluding transport headers."""
    if not image or len(image) % 4:
        raise ValueError("finalizer needs a nonempty image containing whole 32-bit words")
    total = FINALIZE_SEED + sum(word for (word,) in struct.iter_unpack("<I", image))
    return b"\x55" + (total & 0xFFFFFFFF).to_bytes(4, "big")


def describe(fw: Firmware) -> str:
    if checksum_profile(fw.image) is None:
        checksums = "unknown profile"
    else:
        checksums = "match" if fw.checksums_match() else "mismatch"
    description = (
        f"{fw.name}: {fw.calibration} / {fw.module} / {len(fw.image):#x} bytes"
        f" / {fw.format} / ROM checksums {checksums}"
    )
    if fw.cuw_target is not None:
        target = fw.cuw_target
        sources = ", ".join(target.sources) or "none"
        description += f"\n  CUW: {target.protocol}, CPU type {target.cpu_type}, factory source CIDs: {sources}"
    return description


def main() -> int:
    ap = argparse.ArgumentParser(description="Inspect or prepare Toyota Gen-2 BIN and CUW files offline")
    ap.add_argument("image", type=Path)
    ap.add_argument("--module", choices=("engine", "gearbox"))
    ap.add_argument("--calibration", help="exact embedded ID, including trailing hyphen if present")
    ap.add_argument("-o", "--out", type=Path, help="create a checksum-corrected plaintext BIN")
    args = ap.parse_args()
    try:
        images = load_firmware(args.image)
        if args.out or args.module or args.calibration:
            images = [select_firmware(images, args.module, args.calibration)]
        for fw in images:
            print(describe(fw))
        if args.out:
            result = images[0].corrected()
            with args.out.open("xb") as stream:
                stream.write(result)
            print(f"Prepared {args.out} (SHA-256 {sha256(result).hexdigest()})")
            print(f"Finalizer: {finalize_command(result).hex(' ').upper()}")
    except (ValueError, OSError) as exc:
        print(f"{args.image}: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
