#!/usr/bin/env python3
"""Offline Toyota Gen-2 firmware input, checksum preparation and reporting."""
from __future__ import annotations

import argparse
from configparser import ConfigParser, Error as ConfigError
from dataclasses import dataclass, replace
from hashlib import sha256
from pathlib import Path
import re
import struct
import sys

from .cuw import decode_image_payload, decode_native_records, parse_cuw, parse_native_records
from .checksum import (
    ENGINE_SIZES, TCM_SIZE, calibration_id, checksum_profile, discover_checksum_profile, cvn, fix, read_stored,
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
    stock_profile: tuple[int, int | None] | None = None

    @property
    def calibration(self) -> str:
        return calibration_id(self.image)

    @property
    def module(self) -> str:
        return "engine" if self.calibration.startswith("89663-") else "gearbox"

    @property
    def rom_profile(self) -> tuple[int, int | None] | None:
        return self.stock_profile or checksum_profile(self.image)

    def checksums_match(self) -> bool:
        profile = self.rom_profile
        return profile is not None and read_stored(self.image) == cvn(self.image, profile[1])

    def corrected(self) -> bytes:
        profile = self.rom_profile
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


def validate_stock_reference(reference: Firmware) -> tuple[int, int | None]:
    """Validate and derive a checksum profile from an explicitly trusted original."""
    return discover_checksum_profile(reference.image)


def with_checksum_reference(target: Firmware, path: Path) -> Firmware:
    """Use a matching original BIN or CUW attachment as the checksum baseline."""
    reference = select_firmware(load_firmware(path), target.module, target.calibration)
    if reference.format not in ("plaintext BIN", "CUW"):
        raise ValueError("--checksum-reference requires an original BIN or factory CUW")
    profile = validate_stock_reference(reference)
    if len(reference.image) != len(target.image):
        raise ValueError("checksum reference and target have different image sizes")
    if reference.image[0x3082:0x3084] != target.image[0x3082:0x3084]:
        raise ValueError("target changes the uncharacterized ROM field at 0x3082")
    return replace(target, stock_profile=profile)


def compare_stock_reference(reference: Firmware, target: Firmware,
                            profile: tuple[int, int | None] | None) -> Firmware:
    """Report a CUW's source CID match or apply a same-calibration stock profile."""
    print(f"  Stock reference: {reference.calibration} / {len(reference.image):#x} bytes")
    if reference.calibration == target.calibration:
        if len(reference.image) != len(target.image):
            raise ValueError("same calibration ID has different image sizes")
        if reference.image[0x3082:0x3084] != target.image[0x3082:0x3084]:
            raise ValueError("target changes the uncharacterized ROM field at 0x3082")
        if profile is None:
            raise ValueError("stock reference cannot establish a ROM checksum profile")
        if checksum_profile(reference.image) is None:
            print(f"  C16 inferred from stock: {profile[1]:#06x} (offline Gen-2 formula)")
        else:
            print("  Same-calibration ROM profile confirmed against stock.")
        return replace(target, stock_profile=profile)

    source_cid = reference.calibration[:-1].replace("-", "") + "00" if reference.calibration.endswith("-") else None
    if target.cuw_target is None:
        print("  Different calibration ID. This file has no CUW source list.")
    elif source_cid in target.cuw_target.sources:
        print(f"  Factory CUW lists {source_cid} as an approved source CID.")
    else:
        print("  Factory CUW has no matching source CID for this stock reference.")
    return target


def with_stock_reference(target: Firmware, path: Path) -> Firmware:
    reference = select_firmware(load_firmware(path), None, None)
    if reference.format != "plaintext BIN":
        raise ValueError("--stock-reference requires a plaintext BIN read from the ECU")
    profile = validate_stock_reference(reference) if reference.calibration == target.calibration else None
    return compare_stock_reference(reference, target, profile)


def describe(fw: Firmware) -> str:
    if fw.rom_profile is None:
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
    ap.add_argument("--stock-reference", type=Path, metavar="STOCK.bin",
                    help="compare with a trusted original read and derive missing same-calibration C16 offline")
    ap.add_argument("--checksum-reference", type=Path, metavar="ORIGINAL",
                    help="trusted original BIN or CUW for the destination calibration")
    ap.add_argument("-o", "--out", type=Path, help="create a checksum-corrected plaintext BIN")
    args = ap.parse_args()
    try:
        images = load_firmware(args.image)
        if args.out or args.module or args.calibration or args.stock_reference or args.checksum_reference:
            images = [select_firmware(images, args.module, args.calibration)]
        if args.stock_reference:
            images = [with_stock_reference(images[0], args.stock_reference)]
        if args.checksum_reference:
            images = [with_checksum_reference(images[0], args.checksum_reference)]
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
