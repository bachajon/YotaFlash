# ToyECU

**Open-source ECU reading and research for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Reference platform: **2016–2023 Toyota Tacoma 3.5L V6 (2GR-FKS)**. The same OBD read protocol
is shared across a wide range of same-generation Toyota/Lexus engine ECUs — see
[docs/compatibility.md](docs/compatibility.md).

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
| **Writing** | 🟡 Documented, reproduced in an emulator only — **not** implemented or hardware-verified |
| **Mapping** (table definitions) | 🟠 In progress — this is where contributed bins matter most |
| **Checksumming** | 🟡 Understood and validated offline — implementation **withheld** until writing is verified |

### Reading ✅
A working, open, read-only flash reader in [`reader/`](reader/). Pure Python standard library;
runs on macOS, Linux, and Windows. It pulls the full internal flash over OBD-II using stock
UDS services — no vendor software, no bootloader kernel, no security unlock, no password.
Protocol: [docs/read-protocol.md](docs/read-protocol.md).

### Writing 🟡 — documented, not implemented
We understand the write path and have reproduced the full sequence against a software
emulator, but it has **never** been run on real hardware and **no writer is published**.
Writing is destructive; we will not ship one we haven't validated. Details and the validation
plan: [docs/write-findings.md](docs/write-findings.md).

### Mapping 🟠
Locating the tunable tables — fuel, timing, cam, load/boost, rev limit, throttle, shift — in
the image. This is a differential problem that gets dramatically easier with more real bins to
compare. **This is how you can help:** [CONTRIBUTING.md](CONTRIBUTING.md).

### Checksumming 🟡 — understood, withheld
A modified image must have two ROM checksums regenerated. We know how both are computed and
have validated it offline against factory images, but we are **not** publishing an
implementation: it is only useful for flashing, and flashing isn't verified yet. Reasoning:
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

## Contributing — send us your bin

The fastest path to a complete open map is **more real ECU images to compare.** If you read
your ECU (it's safe), you can contribute the image and help decode the whole thing. Stock bins
are the priority; a stock→tuned pair you own is the single most valuable datapoint. **Scrub
identifying data first**, and never commit binaries to git. Full guide:
[CONTRIBUTING.md](CONTRIBUTING.md).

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

See [LICENSE](LICENSE). *(Not yet finalized — intended open source; GPLv3 vs MIT under
consideration.)*
