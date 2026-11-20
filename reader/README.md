# reader — open-source Denso Gen-2 (RH850) OBD flash reader

Pure Python standard library (no `pip install`). macOS / Linux / Windows.

## What it does
Reads the full internal flash of a compatible Toyota/Lexus engine ECU over OBD-II using stock
UDS services (`10 03` Extended Session + a `23` ReadMemoryByAddress loop + `10 01`).
**Read-only and non-destructive — it cannot brick the ECU.** Protocol:
[../docs/read-protocol.md](../docs/read-protocol.md).

## Files
- `read_ecu.py` — the command-line tool.
- `isotp.py` — ISO 15765-2 (ISO-TP) transport.
- `link.py` — frame-level CAN link (SLCAN over WiFi/USB; a raw-CAN server transport).
- `selftest.py` — a simulated ECU for the offline self-test.

## Interface — bring your own
Any CAN interface that can carry ISO-TP on the OBD-II port works. Pick one with `-t`:

| URL | Interface |
|-----|-----------|
| `tcp://host:3333` | SLCAN over TCP (a WiFi adapter's socket server) |
| `serial:///dev/cu.usbserialX` or `serial://COMx` | SLCAN over USB |
| `j2534://host:6809` | WiCAN native raw-CAN TCP server |
| `j2534dll://Driver key` | Installed Windows J2534 04.04 PassThru driver |

### Windows J2534 PassThru

Install the adapter vendor's Windows driver. Python and the PassThru DLL must use the
same architecture. To find the registered driver key names, run:

```bat
reg query HKLM\SOFTWARE\PassThruSupport.04.04 /reg:32
reg query HKLM\SOFTWARE\PassThruSupport.04.04 /reg:64
```

Use the last component of the matching registry key as the driver name. Put
`j2534dll://Driver key` in the web UI's **Interface** field, or pass it to the CLI:

```bat
python reader\read_ecu.py -t "j2534dll://Driver key" -o dump.bin
```

The driver opens a classic CAN channel at 500 kbit/s. The reader handles ISO-TP.
The Tactrix OpenPort 2.0 is a target for hardware validation.

## Usage
```bash
python3 read_ecu.py --self-test                                  # offline, no hardware
python3 read_ecu.py -t tcp://192.168.0.10:3333 -o dump.bin       # WiFi SLCAN
python3 read_ecu.py -t serial:///dev/cu.usbserial10 -o dump.bin  # USB SLCAN
python3 read_ecu.py --size 1.5M -t <url> -o dump.bin             # a 1.5 MB ECU
python3 read_ecu.py -t <url> -o dump.bin --expect-sha256 <hex>   # verify vs a reference hash
```

Flash size: `--size 1.28M|1.5M|2M` (default `2M`), or an explicit `--end 0x...`.

## Safety
Key ON, engine OFF, battery maintainer recommended. The reader only ever sends read/session
services; it never erases or programs flash. Reading can be done on the vehicle.
