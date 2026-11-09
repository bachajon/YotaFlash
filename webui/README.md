# YotaFlash web UI

A local control panel for the reader — a tiny **standard-library** HTTP server on `127.0.0.1`
that serves a browser page and drives [`../reader/read_ecu.py`](../reader/read_ecu.py). No
`pip install`; Python 3.8+ only.

```bash
python3 webui/server.py            # opens http://127.0.0.1:8765 in your browser
python3 webui/server.py --port 9000 --no-open
```

## How it works
- **Loopback only.** Binds `127.0.0.1`; the API is gated by a per-launch token injected into the
  page, so a random local web page can't drive your ECU.
- **The browser is just the view.** All CAN/serial I/O happens in the Python server (the reader) —
  no WebSerial limitations, works with any transport the reader supports.
- **Read-only.** Read, identify and the console only ever send read services; the write path is
  intentionally *not* exposed (it isn't hardware-verified), and the console can't reach it either
  (see below).

## Try it with no hardware — the virtual ECU
Tick **🧪 Use the virtual ECU** and everything on the page works against an in-process simulator
(`sim://`): **Read ECU** streams a reproducible 2 MB dump, **Read identification** returns a fake
VIN/part/cal set, and the **CAN console** answers real UDS. No adapter, no car. (The separate
**Self-test** button is a one-click byte-exact assertion against that same simulator.)

## Read a real ECU
Set the interface (`tcp://host:3333` for SLCAN/WiFi, `serial:///dev/…` for USB), pick the flash
size, and **Read ECU**. Progress streams live over SSE; on completion you get a **Download .bin**
link and the SHA-256. Key ON, engine OFF, battery maintainer on — the read is non-destructive.

## Read identification
**Read identification** queries the standard UDS DIDs (`22 F1 90` VIN, `F1 87` part number, serial,
software/hardware/cal) in an extended session and shows whatever the ECU answers. Non-destructive.

## CAN console
Type a raw UDS request in hex (`22 F1 90`, `3E 00`, `19 02 FF`, …) and see the reply. It is gated by
the reader's **read-only allowlist** (`isotp.check_read_only`): write/erase (`2E`/`34`–`37`/`3D`),
routines (`31`), security (`27`), reset (`11`) and the programming session (`10 02`) are refused
*before anything goes on the wire*, so the console cannot modify the ECU. Default arb-ID `0x700`
(reply `0x708`); the server adds ISO-TP framing. Identify and the console are disabled while a read
is in progress.

## Status
Read · identify · CAN console · self-test · virtual ECU, all download- and progress-enabled. Next:
surface `--expect-sha256` verification, remember the last interface, and (eventually, once the write
path is hardware-verified) a guarded write flow.
