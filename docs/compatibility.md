# Compatibility — which ECUs this applies to

The reference vehicle is a **2019 Toyota Tacoma 3.5L V6 (2GR-FKS)** with a
Denso Gen-2 engine ECU. The Go reader also completed a full read of the
04B82 bench ECM over USB SLCAN and matched the Tacoma recovery dump byte for
byte. See the [Go bench read result](../webui/README.md#bench-verification).

The compatibility matrix lists candidate vehicles based on ECU generation,
engine, and other available evidence. Confirm the ECU part number, installed
calibration, diagnostic pair, and flash size on the individual vehicle.

## Vehicle matrix

Read, write and CVN (calibration verification number) are assessed separately.
🟢 indicates a result verified on reference hardware. 🟡 indicates a candidate
with the same engine family. 🟠 indicates a lower-confidence candidate.

| Years | Make / Model | Engine | Read | Write | CVN |
| --- | --- | --- | :-: | :-: | :-: |
| 2016–2023 | Toyota Tacoma | 3.5 V6 (2GR-FKS) | 🟢 | 🟢 04B82/04B83, 04B03/04B04 + TCM bench | 🟢 |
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

## Supported flash windows

| Denso MCU family | Bytes | Size | CLI selector |
| --- | ---: | ---: | --- |
| D76F0199 | `0x140000` | 1.25 MiB | `1.28M` |
| D76F0196 / D76F0198 | `0x180000` | 1.5 MiB | `1.5M` |
| D76F0219 | `0x200000` | 2 MiB | `2M` |

See [flash size detection](read-protocol.md#flash-size-and-detection) for the
read-only signature probes. The selector `1.28M` represents 1,280 KiB.

## Confidence tiers

### Tier A — same-generation 2GR-FKS candidates
A read is most likely to transfer to these vehicles when the ECU generation and
diagnostic address match. Candidates include **Tacoma** (reference), **Highlander
V6, Sienna, Avalon V6, Camry V6**; Lexus **RX350, ES350, IS350, GS350**. Each ships its own
calibration (a different `8966x` part number), so offsets shift between families — confirm the
layout on a real dump before trusting anything beyond the read.

### Tier B — same engine, smaller image
Use `-size 1.5M` for a confirmed 1.5 MiB controller. Verify the flash size on the
ECU, since model year alone does not identify it.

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

Inspect a package with `go run ./cmd/yotaflash -image package.cuw`. The CUW reports an update
per controller, including the destination and factory-listed source CIDs, CPU type and
decoded image size. Packages in the tested corpus use CPU 86 for 2 MiB engines, CPU 87 for
1.5 MiB engines and CPU 89 for 1.25 MiB transmissions, all over P5-CAN.

For a new live write profile, compare the running controller's hardware ID and calibration
with the package and confirm its loader memory range, erase layout and recovery path.
Bench-test a complete write, reboot and readback before marking the profile verified.

The Tacoma reference writer has virtual coverage for 1.5 MiB engine and 1.25 MiB
gearbox writes and recovery. Its physical results cover the tested 2 MiB ECM
and the 04B82/04B83 transition, including a byte-exact readback after interrupted
04B82 write recovery.

YotaFlash's Go writer accepts checksum-correct 1.5 and 2 MiB engine BINs and
1.25 MiB TCM BINs with compatible installed loader metadata, plus P5-CAN CUW
updates of the TCM (CPU 89) and engine (CPU 87/86). Erase ranges, metadata reads,
and recovery checks use the actual image size.

On November 25, 2026 it wrote a 2017 Tacoma 1.5 MiB bench ECM (hardware
89661-04K53) and its TCM: the stock 04B03 BIN over 04B04, then the T-0034-18 CUW
(TCM 89665-04014 rewritten, engine 04B03 → 04B04). Cold-boot reads of both
modules matched the CUW's images byte for byte. That ECM's TCM refuses the seed
for a few seconds after power-up (`7F 27 37`), and its engine sends one last
`0x1C4` after accepting the arm; the writer handles both. Physical 1.5 MiB and TCM
recovery remain unverified. See [write findings](write-findings.md).
