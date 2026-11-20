# Compatibility — which ECUs this applies to

The hardware reference is a **2019 Toyota Tacoma 3.5L V6 (2GR-FKS)** Denso Gen-2 engine ECU.
The same OBD read protocol (diagnostic pair `0x700`/`0x708`, the `10 03` + `23` loop) is shared
across a broad set of **same-generation** Toyota/Lexus engine ECUs. Confidence drops as you move
away from the reference ECU. Stock and modified 04B83 images, an 04B82 downgrade, and an 04B83 restore passed full readback on the same bench ECM. Reading
another controller and preparing its firmware offline are independent of live write support.

## Flash sizes (same protocol, different chip)
Every 3rd-gen Tacoma 2GR-FKS ECU — and its same-generation siblings — is one of these. The read
differs only in the end offset.

| Chip         | Flash   |
|--------------|---------|
| D76F0199     | 1.28 MB |
| D76F0196/0198| 1.5 MB  |
| D76F0219     | 2 MB    |

## Confidence tiers

### Tier A — same ECU generation, 2 MB 2GR-FKS
Read expected to work as-is. Byte-for-byte comparable only **within the same calibration
family**. Same-generation 2.0 MB 2GR-FKS vehicles include: **Tacoma** (reference), **Highlander
V6, Sienna, Avalon V6, Camry V6**; Lexus **RX350, ES350, IS350, GS350**. Each ships its own
calibration (a different `8966x` part number), so offsets shift between families — confirm the
layout on a real dump before trusting anything beyond the read.

### Tier B — same engine, earlier (≤2017 2GR-FKS, 1.5 MB)
Same read path; just select the smaller flash size (`--size 1.5M`).

### Tier C — same ECU generation, other engines
Reading **plausibly** works, but the address map and everything downstream must be re-checked
per ECU. Treat as unverified. Examples in this generation: Lexus **2.0T (8AR-FTS)** across the
NX/RX/IS/GS/RC 200t, Toyota **Corolla/Auris 1.2T**, and **China-market Camry 2.0 (6AR-FSE)**.

## Before trying another vehicle
1. **Read first — it is non-destructive.**
2. Confirm you actually have a **Gen-2 RH850 engine ECU on `0x700`/`0x708`** — not an older CAN
   generation (which answers on `7E0`/`7E8`), and not a newer generation.
3. Treat **every write-related finding as unverified** until proven on that exact ECU.

## What a matching CUW establishes

Inspect a package with `python3 -m firmware package.cuw`. The CUW reports an update
per controller, including the destination and factory-listed source CIDs, CPU type and
decoded image size. Packages in the tested corpus use CPU 86 for 2 MiB engines, CPU 87 for
1.5 MiB engines and CPU 89 for 1.25 MiB transmissions, all over P5-CAN.

For a new live write profile, compare the running controller's hardware ID and calibration
with the package and confirm its loader memory range, erase layout and recovery path.
Bench-test a complete write, reboot and readback before marking the profile verified.

The shared write path has virtual-ECU coverage for 1.5 MiB engines and 1.25 MiB gearboxes.
The Tacoma bench result applies to the tested 2 MiB ECM and the 04B82/04B83 transition.

Interrupted-write recovery was verified over OBD on the 2 MiB 04B82 bench profile
with a full byte-exact readback. Recovery for the smaller engine and gearbox
profiles has virtual-ECU coverage. See [write findings](write-findings.md).
