# YotaFlash

[![Go tests](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml/badge.svg)](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)

**Open-source ECU read, write, and checksum correction research for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Initial testing was confirmed on a **2019 Toyota Tacoma 3.5L V6 (2GR-FKS)**. The same OBD read protocol is
shared across a wide range of same-generation Toyota/Lexus engine ECUs.

### 🚗 Will it work on your Toyota / Lexus?

See: [docs/compatibility.md](docs/compatibility.md).

> 📝 **This table is updated as GitHub users confirm results on their own vehicles** — open an
> issue or PR with your make / year / model and what worked (or didn't).

| Years | Make / Model | Engine | Read | Write | CVN |
| --- | --- | --- | :-: | :-: | :-: |
| 2016–2023 | Toyota Tacoma | 3.5 V6 (2GR-FKS) | 🟢 | 🟢 04B83 bench | 🟢 |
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


> ⚠️ **Scope.** This is for research and for tuning your **own** vehicle, for off-road /
> competition use. You are responsible for your vehicle's legal compliance. Emissions-related
> changes on a road-registered vehicle are illegal in many places. See [Scope & legal](#scope--legal).

---

## Status

| Pillar | State |
|--------|-------|
| **Reading** | ✅ Working, multi-platform, validated byte-for-byte on the reference ECU |
| **Writing** | ✅ Stock and modified 04B83 writes and 04B82 downgrade and restore verified on the Tacoma bench. 04B82 interrupted-write recovery verified over OBD. The Go CLI supports same-calibration 04B82/04B83 writes and recovery on the virtual ECM. |
| **Checksumming** | ✅ Offline BIN/CUW preparation for the calibration profiles in the tested corpus |

### Reading ✅
Read flash from the local browser UI or the command line. The Go backend supports USB
and TCP SLCAN on macOS, Linux, and Windows. The Python reader also supports Windows J2534.
Both use stock UDS services to read internal flash over OBD-II.
See the [read protocol](docs/read-protocol.md).

### Writing ✅ — 04B83 bench verified
The open Tacoma writer flashed stock and modified 04B83 images and completed an
04B83 → 04B82 downgrade and 04B82 → 04B83 restore on the same bench ECM.
After power cycling, each full 2 MiB readback matched its input. The restore used
installed loader metadata read from the ECU without a full stock reference.
The 1.5 MiB engine and 1.25 MiB gearbox paths have virtual-ECU coverage.
The open writer also recovered the same bench ECM over OBD after an interrupted
04B82 write erased the application. The full 2 MiB readback matched the original.
Those physical write and recovery tests used the Tacoma Python writer. The Go CLI's
same-calibration write and journaled recovery are tested against the virtual ECM.
See the [Go bench commands](webui/README.md#bench-write-and-recovery) and
[write findings](docs/write-findings.md).

### Prepare a BIN or CUW offline

The [bundled Tacoma service packages](cuw/README.md) include 11 stock Toyota CUWs.

```bash
python3 -m firmware package.cuw
python3 -m firmware package.cuw --module engine -o prepared.bin
```

The first command lists every attachment, its CPU type and the factory-listed source
calibrations. The second extracts one attachment and prepares a checksum-corrected BIN
without opening a CAN connection. See [supported image profiles](firmware/README.md).

---

## 🛒 What you need to get started

The reader is **interface-agnostic** — bring whatever CAN/OBD interface you already own:

- **An SLCAN adapter** over WiFi or USB (for example a MeatPi WiCAN Pro, or a USB CANable).
  Works out of the box.
- **A Windows J2534 04.04 pass-thru** with a vendor CAN driver and matching Python bitness.
  The [reader guide](reader/README.md#windows-j2534-pass-thru) shows how to select it.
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

Select **Use the virtual ECU** to try a full read without hardware. The Python UI
(`python3 webui/server.py`) also supports Windows J2534.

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

## Run the tests

```bash
go test -count=1 -skip '^TestIntegration' ./...
go test -count=1 -run '^TestIntegration' ./...
```

The unit suite covers reader bounds and retries, ISO-TP framing, programming
acknowledgements and erase order, recovery journal validation, and independent
checksum and write-record vectors. The integration suite exercises the virtual
ECU over CAN frames, TCP SLCAN, and the web API. It checks full image reads and
writes, then simulates interruption and verifies a byte-for-byte recovery.

[GitHub Actions](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)
runs both suites on Linux, macOS, and Windows on pushes and pull requests. Linux
also runs them with the Go race detector. The suites use synthetic images and
require no adapter or ECM.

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

The software in this repository is released under the **MIT License** — see
[LICENSE](LICENSE). The documentation describes a publicly observable diagnostic protocol and
is provided as factual reference, not as a licensable work.
