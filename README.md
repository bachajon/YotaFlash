# YotaFlash

**Open-source ECU read, write, and checksum correction research for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Initial testing was confirmed on a **2019 Toyota Tacoma 3.5L V6 (2GR-FKS)**. The same OBD read protocol is
shared across a wide range of same-generation Toyota/Lexus engine ECUs.

### 🚗 Will it work on your Toyota / Lexus?

See: [docs/compatibility.md](docs/compatibility.md).

> 📝 **This table is updated as GitHub users confirm results on their own vehicles** — open an
> issue or PR with your make / year / model and what worked (or didn't).

**Legend:** 🟢 verified on real hardware · 🟡 same ECU **and** engine family (2GR-FKS) — expected to
read, unproven · 🟠 same Denso Gen-2 platform (P5-CAN) but a **different engine** — plausible, fully
untested. Everything but 🟢 is a starting point, not a promise. Reading is non-destructive, so try
it and report back.

| Years | Make / Model | Engine | Read | Write | CVN |
| --- | --- | --- | :-: | :-: | :-: |
| 2016–2023 | Toyota Tacoma | 3.5 V6 (2GR-FKS) | 🟢 | 🟡 | 🟢 |
| 2017–2023 | Toyota Highlander | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2017–2020 | Toyota Sienna | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2022 | Toyota Avalon | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2018–2024 | Toyota Camry | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2022 | Lexus RX350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2019–2024 | Lexus ES350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2023 | Lexus IS350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2020 | Lexus GS350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2015–2022 | Lexus NX/RX/IS/GS/RC 200t–300 | 2.0T (8AR-FTS) | 🟠 | 🟠 | 🟠 |
| 2015–2019 | Toyota Corolla / Auris | 1.2T (8NR-FTS) | 🟠 | 🟠 | 🟠 |
| 2015–2019 | Toyota Camry (China) | 2.0 (6AR-FSE) | 🟠 | 🟠 | 🟠 |

> 🚫 **Different ECU — not covered here.** These are a *different generation* of Denso ECU, so the
> Gen-2 read/write/CVN above does **not** apply:
> - **Hilux / Prado / Fortuner / HiAce / Innova 2.4–2.8 diesel (1GD-FTV / 2GD-FTV)** — Denso
>   **"Gen-3"** on a Renesas **R7F701216 / R7F701202** MCU, a different chip and tool family from
>   our 2GR-FKS; the findings here don't transfer.
> - **Land Cruiser Prado 4.0 V6 (1GR-FE)** — older petrol engine, not confirmed on the Gen-2
>   P5-CAN platform (likely an earlier generation answering on `7E0/7E8`). Verify before assuming.


> ⚠️ **Scope.** This is for research and for tuning your **own** vehicle, for off-road /
> competition use. You are responsible for your vehicle's legal compliance. Emissions-related
> changes on a road-registered vehicle are illegal in many places. See [Scope & legal](#scope--legal).

---

## Status

| Pillar | State |
|--------|-------|
| **Reading** | ✅ Working, multi-platform, validated byte-for-byte on the reference ECU |
| **Writing** | 🟡 Protocol **fully documented** (reproduced in an emulator); no writer shipped, not hardware-verified |
| **Checksumming** | 🟡 Method **fully documented** + validated offline; no turnkey tool shipped until writing is verified |

### Reading ✅
A working, open, read-only flash reader — drive it from a **browser** ([`webui/`](webui/): live
progress, identify, a read-only CAN console, and a virtual ECU) or the **command line**
([`reader/`](reader/)). Pure Python standard library; runs on macOS, Linux, and Windows. It pulls
the full internal flash over OBD-II using stock UDS services — no vendor software, no bootloader
kernel, no security unlock, no password. Protocol: [docs/read-protocol.md](docs/read-protocol.md).

### Writing 🟡 — protocol documented, no writer shipped (IMPORTANT: see checksumming below)
The full **byte-level** write protocol is documented (and reproduced against a software
emulator), but it has **never** been run on real hardware and **no writer is published** —
writing is destructive and we won't ship a flasher we haven't validated. Full sequence:
[docs/write-findings.md](docs/write-findings.md).

### Checksumming 🟡 — method documented, no tool shipped
A modified image needs two ROM checksums regenerated. The **full method** is documented and
validated offline against factory images (every byte matches); we just don't ship a **turnkey
tool**, since that only helps flash an image and flashing isn't verified yet. Method:
[docs/checksum-findings.md](docs/checksum-findings.md).

---

## 🛒 What you need to get started

The reader is **interface-agnostic** — bring whatever CAN/OBD interface you already own:

- **An SLCAN adapter** over WiFi or USB (for example a MeatPi WiCAN Pro, or a USB CANable).
  Works out of the box.
- **A J2534 pass-thru** something like a Tactrix OpenPort 2.0, Mongoose, or
  OBDLink

Battery maintainer (highly recommended for any ECU session), key ON / engine OFF.

## Read your ECU (quick start)

Two front-ends over the same read engine. Use the **web UI** for buttons, live progress, and a
one-click try-it-with-no-hardware mode; use the **CLI** for scripting. Either way: battery
maintainer on, key ON / engine OFF, and the read is non-destructive.

### Web UI — recommended

A local control panel: a standard-library server on `127.0.0.1` that opens in your browser. No
`pip install`.

```bash
python3 webui/server.py        # opens http://127.0.0.1:8765
```

Read (live progress → **Download .bin** + SHA-256), **Read identification** (VIN / part / cal),
a read-only **CAN console**, and a built-in **🧪 virtual ECU** so the whole page works with no
adapter and no car. Loopback-only and gated by a per-launch token. More:
[webui/README.md](webui/README.md).

### CLI

```bash
cd reader
python3 read_ecu.py --self-test                                    # offline, no hardware
python3 read_ecu.py -t tcp://192.168.0.10:3333 -o my_ecu.bin       # WiFi SLCAN
python3 read_ecu.py -t serial:///dev/cu.usbserial10 -o my_ecu.bin  # USB
```

Pick your flash size with `--size 1.28M|1.5M|2M` (default `2M`). More in
[reader/README.md](reader/README.md).

## Scope & legal

- For research and for tuning **your own** vehicle; off-road / competition use.
- **You** are responsible for your vehicle's compliance. Emissions-related calibration changes
  on a road-registered vehicle are illegal in many jurisdictions (e.g. the US Clean Air Act).
  YotaFlash does not endorse or assist illegal modifications.
- This is independent, derivative research produced from owners' own vehicles. It documents a
  protocol; it does not reproduce, bundle, or depend on anyone's proprietary software.
- No warranty. Working on an ECU carries risk; the read is non-destructive, but you proceed at
  your own risk.

## License

The software in this repository (the reader) is released under the **MIT License** — see
[LICENSE](LICENSE). The documentation describes a publicly observable diagnostic protocol and
is provided as factual reference, not as a licensable work.
