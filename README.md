# YotaFlash

[![Go tests](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml/badge.svg)](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)

**Open-source ECU read, write, and checksum correction research for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Initial testing was confirmed on a **2019 Toyota Tacoma 3.5L V6 (2GR-FKS)**. The same OBD read protocol is
shared across a wide range of same-generation Toyota/Lexus engine ECUs.

![YotaFlash writing the stock 04B03 calibration to a 2017 Tacoma bench ECM](docs/bench-write-04b03.webp)

*November 25, 2026: YotaFlash writing the stock 89663-04B03 calibration to a 2017 Tacoma bench ECM
(hardware 04K54), a downgrade from 04B04, over the WiCAN's USB serial port. The first 1.5 MiB write
on hardware took 4.5 minutes from the arm to the loader's acknowledged `55` finalizer.*

<p align="center">
  <img src="docs/screenshots/read-complete.webp" width="32%" alt="Read ECU: the engine read on the WiCAN Pro, with its identity, SHA-256 and the dump to download" title="Read: identity, SHA-256 and the dump">
  <img src="docs/screenshots/diagnostics.webp" width="32%" alt="Diagnostics: trouble codes and emission readiness monitors" title="Diagnostics: trouble codes and readiness">
  <img src="docs/screenshots/tune-maps.webp" width="32%" alt="Tune: a calibration map as a table and a 3D surface" title="Tune: maps and 3D surfaces">
</p>
<p align="center">
  <img src="docs/screenshots/read-wican.webp" width="24%" alt="A 2 MiB engine read running on the WiCAN Pro" title="A read running on the WiCAN Pro">
  <img src="docs/screenshots/can-console.webp" width="24%" alt="CAN Console with read-only UDS and OBD requests, and the bus monitor" title="CAN Console and bus monitor">
  <img src="docs/screenshots/tune-hex.webp" width="24%" alt="Tune: the hex editor" title="Tune: hex editor">
  <img src="docs/screenshots/virtual-ecu.webp" width="24%" alt="Virtual ECU: the vehicle profile and the network listener" title="Virtual ECU and listener">
</p>

### 🚗 Will it work on your Toyota / Lexus?

🟢 Verified on a reference ECU · 🟡 Candidate · 🟠 Lower-confidence candidate.
See the [compatibility guide](docs/compatibility.md) for scope and evidence.

> 📝 **This table is updated as GitHub users confirm results on their own vehicles** — open an
> issue or PR with your make / year / model and what worked (or didn't).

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

Tacoma write results on hardware:

- **2020 bench ECM, 2 MiB.** The Tacoma reference writer verified 04B83 writes, 04B83 → 04B82
  and back, and interrupted-write recovery. YotaFlash applied the T-0023-20 CUW (04B82 → 04B81).
- **2017 bench ECM, 1.5 MiB, hardware 89661-04K53, with its TCM.** On November 25, 2026,
  YotaFlash wrote the stock 04B03 BIN over 04B04, then applied the T-0034-18 CUW: the TCM
  rewritten at 89665-04014, then the engine 04B03 → 04B04. Cold-boot reads of the engine and
  the TCM matched the CUW's images byte for byte.
- **2019 bench ECM, 2 MiB, hardware 89661-04L01, with its TCM.** Its engine 04B31 and TCM
  04070-A reads match the reference truck's byte for byte. On November 25, 2026, YotaFlash
  applied the T-0022-20 CUW, TCM 04070-A → 04072 and then engine 04B31 → 04B33, in 11m46s.
  On November 26, with consecutive frames 300 µs apart, it reflashed the TCM part in 73 s and
  the engine part in 2m20s; cold-boot reads of both matched the CUW's images byte for byte.


> ⚠️ **Scope.** This is for research and for tuning your **own** vehicle, for off-road /
> competition use. You are responsible for your vehicle's legal compliance. Emissions-related
> changes on a road-registered vehicle are illegal in many places. See [Scope & legal](#scope--legal).

---

## Status

| Pillar | State |
|--------|-------|
| **Reading** | ✅ Working, multi-platform, validated byte-for-byte on the reference ECU |
| **Writing** | ✅ Stock and modified 04B83 writes and 04B82 downgrade and restore verified on the Tacoma bench. 04B82 interrupted-write recovery verified over OBD for the full-erase case (partial-write recovery is conditional — see [Writing and recovery](#writing-and-recovery)). YotaFlash wrote a 2017 1.5 MiB ECM and its TCM: a 04B03 BIN downgrade and the T-0034-18 CUW update, with byte-exact readbacks. |
| **Checksumming** | ✅ Offline BIN/CUW preparation; any image whose stored checksums satisfy its module's rule is writable, and the tested corpus is marked verified |

### Reading ✅
Read flash from the local browser UI or the command line. The Go backend supports USB
and TCP SLCAN on macOS, Linux, and Windows, WiCAN raw CAN over TCP, and Windows J2534.
The reader uses stock UDS services to read internal flash over OBD-II.
See the [read protocol](docs/read-protocol.md).

In the browser, select **Read IDs**, then use the pencil beside the VIN to program
a replacement engine ECM. YotaFlash verifies the VIN by readback. The confirmation explains the emissions-code
clear that runs as part of the Tacoma procedure. [Web UI guide](webui/README.md)

### Writing and recovery

The Tacoma reference writer verified stock and modified 04B83 writes, 04B83 → 04B82
and back, and recovery after an interrupted 04B82 write on a 2 MiB bench ECM.
Each completed write or recovery passed a full byte-for-byte readback.

**Interrupted-write recovery is conditional, not guaranteed.** The verified case followed a
full application erase, which leaves an invalid reset vector so the ECU's native loader comes
up on the next cold boot and can be reflashed over CAN. An interrupt that stops only after the
first blocks are rewritten leaves a *valid* reset vector; the ECU then boots the half-written
application instead of the loader, which becomes unreachable over CAN and needs the chip's
hardware serial-boot mode to recover. See
[write findings](docs/write-findings.md#interrupted-write-recovery-is-conditional).

YotaFlash's Go writer supports checksum-correct 1.5 and 2 MiB engine BINs and
1.25 MiB TCM BINs, compatible calibration changes, CUW updates of the TCM (CPU
89) and engine (CPU 87/86) in Toyota's order, and journaled recovery. Reads
dump the engine or the TCM.
Geometry and wire encoding come from the target and the loader's memory map;
recovery requires the same recorded map. Go validation uses virtual ECUs,
including 1.5 MiB 04B04. On hardware it has applied the T-0023-20 CUW to the
2 MiB bench ECM and, on the 2017 1.5 MiB bench ECM, written a 04B03 BIN and the
T-0034-18 CUW to both the TCM and the engine, each read back byte for byte. Go
recovery has run only against the simulator.
See the [Go bench commands](webui/README.md#bench-write-and-recovery) and
[write findings](docs/write-findings.md).

### Prepare a BIN or CUW offline

The [bundled Tacoma service packages](cuw/README.md) include 11 stock Toyota CUWs.

```bash
go run ./cmd/yotaflash -image package.cuw
go run ./cmd/yotaflash -image package.cuw -module engine -fix-checksum -out prepared.bin
```

The first command lists every attachment, its CPU type and the factory-listed source
calibrations. The second extracts one attachment and prepares a checksum-corrected BIN
without opening a CAN connection. See [supported image profiles](firmware/README.md).

---

## 🛒 What you need to get started

Choose a supported CAN transport:

- **An SLCAN adapter** over WiFi or USB (for example a MeatPi WiCAN Pro, or a USB CANable).
  The reference hardware read used WiCAN USB SLCAN.
- **WiCAN raw CAN over TCP** through its on-device J2534 server.
- **A Windows J2534 04.04 pass-thru** with a vendor CAN driver and a matching 32-bit or 64-bit Go executable.
  The [reader guide](reader/README.md#windows-j2534-passthru) shows how to select it.
  Individual adapter models still need hardware verification.

Battery maintainer (highly recommended for any ECU session), key ON / engine OFF.

## Read your ECU (quick start)

The browser UI shows progress and can run entirely against a virtual ECU. For a vehicle
read, use a battery maintainer with the key on and engine off.

### Web UI

With Go 1.23 or newer, launch the local server and open the loopback URL it prints.

```bash
go run ./cmd/yotaflash -web
```

Without Go, download a binary for Linux, macOS or Windows from the
[releases](https://github.com/bachajon/YotaFlash/releases) and run it with `-web`. Pushing a
`v*` tag on a commit on `main` builds and publishes a release.

Select **Use the virtual ECU** to try a full read without hardware. Select **Auto**
to detect the flash size from mirrored Gen-2 metadata.

Read (live progress → **Download .bin** + SHA-256), **Read identification** (VIN / part / cal),
a read-only **CAN console**, and a built-in **🧪 virtual ECU** so the whole page works with no
adapter and no car. Loopback-only and gated by a per-launch token. More:
[webui/README.md](webui/README.md). The **Virtual ECU** page chooses the vehicle it
presents (synthetic, your own BIN, or a stock Tacoma from the bundled CUW packages) and can
serve it to Techstream or PCMflash over the network
([docs/blackbox-re.md](docs/blackbox-re.md)).

### CLI

```bash
go run ./cmd/yotaflash -self-test
go run ./cmd/yotaflash -transport tcp://192.168.0.10:3333 -size auto -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -size 2M -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -module transmission -out my_tcm.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -probe   # each loader's memory map, no erase
go run ./cmd/yotaflash -throughput -transport serial:///dev/cu.usbserial10 -image installed.cuw -full   # loader speed, verify only
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -reset-learning both   # Techstream's learned-value resets
```

See the [reader guide](reader/README.md) for manual sizing and Windows PassThru setup.

## Run the tests

```bash
go test -count=1 -skip '^TestIntegration' ./...
go test -count=1 -run '^TestIntegration' ./...
```

The unit suite covers reader bounds and retries, ISO-TP framing, programming
acknowledgements and erase order, recovery journal validation, and independent
checksum and write-record vectors. The integration suite covers the virtual
ECU, TCP SLCAN, WiCAN TCP, and the web API. It checks full image reads and
writes, then simulates interruption and verifies a byte-for-byte recovery. It also compares
all 11 bundled CUWs against the Tacoma reference outputs.

[GitHub Actions](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)
runs both suites on Linux, macOS, and Windows on pushes and pull requests. Linux
also runs them with the Go race detector. Windows checks the 32-bit PassThru
message layout. The suites use synthetic images and bundled CUWs, with no
adapter or ECM required.

## Scope & legal

- For research and for tuning **your own** vehicle; off-road / competition use.
- **You** are responsible for your vehicle's compliance. Emissions-related calibration changes
  on a road-registered vehicle are illegal in many jurisdictions (e.g. the US Clean Air Act).
  YotaFlash does not endorse or assist illegal modifications.
- This is independent, derivative research produced from owners' own vehicles. The Go application is open source.
  Bundled Toyota firmware packages are listed separately in the [CUW catalog](cuw/README.md),
  and Windows PassThru uses the adapter vendor’s installed DLL.
- No warranty. Working on an ECU carries risk; the read is non-destructive, but you proceed at
  your own risk.

## License

The software in this repository is released under the **MIT License** — see
[LICENSE](LICENSE). The documentation describes a publicly observable diagnostic protocol and
is provided as factual reference, not as a licensable work.
