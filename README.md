# ToyECU

**Open-source ECU reading and research for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Reference platform: **2016–2023 Toyota Tacoma 3.5L V6 (2GR-FKS)**. The same OBD read protocol is
shared across a wide range of same-generation Toyota/Lexus engine ECUs.

### 🚗 Will it work on your Toyota / Lexus?

**🟢 Verified** · **🟡 Maybe** · **🟠 Slight maybe** — per capability, per vehicle. Reading is
non-destructive; **writing is hardware-verified on no vehicle yet** (so no write cell is green),
and the checksum is validated only on the reference calibration. Years are approximate; the real
gate is the ECU generation (it answers on `0x700`/`0x708`, Denso `76F02xx` MCU). Detail + caveats:
[docs/compatibility.md](docs/compatibility.md).

> 📝 **This table is updated as GitHub users confirm results on their own vehicles** — open an
> issue or PR with your make / year / model and what worked (or didn't).

| Make | Years | Model (engine) | Read | Write | CVN |
| --- | --- | --- | :-: | :-: | :-: |
| Toyota | 2016–2023 | Tacoma — 3.5 V6 (2GR-FKS) | 🟢 | 🟡 | 🟢 |
| Toyota | 2017–2023 | Highlander — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Toyota | 2017–2020 | Sienna — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Toyota | 2016–2022 | Avalon — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Toyota | 2018–2024 | Camry — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Lexus  | 2016–2022 | RX350 — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Lexus  | 2019–2024 | ES350 — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Lexus  | 2016–2023 | IS350 — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Lexus  | 2016–2020 | GS350 — 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| Lexus  | 2015–2022 | NX/RX/IS/GS/RC 200t–300 — 2.0T (8AR-FTS) | 🟠 | 🟠 | 🟠 |
| Toyota | 2015–2019 | Corolla / Auris — 1.2T (8NR-FTS) | 🟠 | 🟠 | 🟠 |
| Toyota | 2015–2019 | Camry — 2.0 (China) | 🟠 | 🟠 | 🟠 |
| Toyota | 2016–2020 | Hilux / Prado / Fortuner — 2.4–2.8 diesel | 🟠 | 🟠 | 🟠 |
| Toyota | 2016–2020 | Land Cruiser Prado — 4.0 V6 (1GR-FE) | 🟠 | 🟠 | 🟠 |

ToyECU exists so owners can read their own ECU, and so the community can build an open,
peer-reviewed map of what's inside it — without any closed, paid tool. Everything here is
plain protocol facts and working code. The read is non-destructive and safe to run on your
own vehicle.

> ⚠️ **Scope.** This is for research and for tuning your **own** vehicle, for off-road /
> competition use. You are responsible for your vehicle's legal compliance. Emissions-related
> changes on a road-registered vehicle are illegal in many places. See [Scope & legal](#scope--legal).

---

## Status — the four pillars

| Pillar | State |
|--------|-------|
| **Reading** | ✅ Working, multi-platform, validated byte-for-byte on the reference ECU |
| **Writing** | 🟡 Protocol **fully documented** (reproduced in an emulator); no writer shipped, not hardware-verified |
| **Mapping** (table definitions) | 🟠 In progress — this is where contributed bins matter most |
| **Checksumming** | 🟡 Method **fully documented** + validated offline; no turnkey tool shipped until writing is verified |

### Reading ✅
A working, open, read-only flash reader in [`reader/`](reader/). Pure Python standard library;
runs on macOS, Linux, and Windows. It pulls the full internal flash over OBD-II using stock
UDS services — no vendor software, no bootloader kernel, no security unlock, no password.
Protocol: [docs/read-protocol.md](docs/read-protocol.md).

### Writing 🟡 — protocol documented, no writer shipped
The full **byte-level** write protocol is documented (and reproduced against a software
emulator), but it has **never** been run on real hardware and **no writer is published** —
writing is destructive and we won't ship a flasher we haven't validated. Full sequence:
[docs/write-findings.md](docs/write-findings.md).

### Mapping 🟠
Locating the tunable tables — fuel, timing, cam, load/boost, rev limit, throttle, shift — in
the image. This is a differential problem: it gets easier the more factory and modified
calibrations can be compared. Work in progress.

### Checksumming 🟡 — method documented, no tool shipped
A modified image needs two ROM checksums regenerated. The **full method** is documented and
validated offline against factory images (every byte matches); we just don't ship a **turnkey
tool**, since that only helps flash an image and flashing isn't verified yet. Method:
[docs/checksum-findings.md](docs/checksum-findings.md).

---

## Hardware you need

The reader is **interface-agnostic** — bring whatever CAN/OBD interface you already own:

- **An SLCAN adapter** over WiFi or USB (for example a MeatPi WiCAN Pro, or a USB CANable).
  Works out of the box.
- **A J2534 pass-thru** you may already have (for example a Tactrix OpenPort 2.0, Mongoose, or
  OBDLink). Also works — you supply its driver. ToyECU does not ship or favor any particular
  interface or driver; the choice is yours.

Plus a battery maintainer (recommended for any ECU session), key ON / engine OFF.

## Read your ECU (quick start)

```bash
cd reader
# offline sanity check, no hardware:
python3 read_ecu.py --self-test
# real read over a WiFi SLCAN adapter:
python3 read_ecu.py -t tcp://192.168.0.10:3333 -o my_ecu.bin
# or over USB:
python3 read_ecu.py -t serial:///dev/cu.usbserial10 -o my_ecu.bin
```

Pick your flash size with `--size 1.28M|1.5M|2M` (default `2M`). More in
[reader/README.md](reader/README.md).

## Scope & legal

- For research and for tuning **your own** vehicle; off-road / competition use.
- **You** are responsible for your vehicle's compliance. Emissions-related calibration changes
  on a road-registered vehicle are illegal in many jurisdictions (e.g. the US Clean Air Act).
  ToyECU does not endorse or assist illegal modifications.
- This is independent, derivative research produced from owners' own vehicles. It documents a
  protocol; it does not reproduce, bundle, or depend on anyone's proprietary software.
- No warranty. Working on an ECU carries risk; the read is non-destructive, but you proceed at
  your own risk.

## License

The software in this repository (the reader) is released under the **MIT License** — see
[LICENSE](LICENSE). The documentation describes a publicly observable diagnostic protocol and
is provided as factual reference, not as a licensable work.
