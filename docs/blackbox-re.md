# Running other tools against the Virtual ECU

The Virtual ECU listener lets Techstream, PCMflash, Toyota's CUW tool, or any
J2534 or SLCAN tool run its whole session against a virtual vehicle instead of
a truck or the bench ECM. It serves the same endpoints a WiCAN does, answers
as the engine ECM, transmission core, OBD and gateway would, plays along with
a write in memory, and records every frame and message with its reading.

It is the Go port of the Tacoma research repository's
`wican-transport/fake_wican.py` (the WiCAN J2534-over-TCP server) and
`flash_emulator.py` (what PCMflash and Techstream send during reads and
writes), driven by a [vehicle profile](../webui/README.md#virtual-ecu).

## Run it

From the web UI: **Virtual ECU** page, **Listener** card. It serves the active
profile, the one **Use for sim://** chose.

From the command line:

```sh
yotaflash -blackbox -mode j2534 -bind 0.0.0.0 -port 6809 -profile "2020 Tacoma AT" -log capture.log
```

| Flag | Default |
| --- | --- |
| `-mode` | `j2534` (WiCAN J2534 over TCP) or `slcan` (SLCAN over TCP) |
| `-bind` | `0.0.0.0`, every IPv4 interface; `127.0.0.1` for this computer only |
| `-port` | 6809 for `j2534`, 3333 for `slcan`, the WiCAN's ports |
| `-profile` | the web UI's active profile, else `Synthetic demo` |
| `-log` | `~/yotaflash/logs/capture-<date>-<time>.log` (data root override: `YOTAFLASH_STATE_DIR`) |

The command prints the addresses to point the tool at and the capture's
messages and state changes (raw frames go to the file only). Enter
power-cycles the virtual ECM; Ctrl-C stops.

### Start in recovery

A saved listener profile can include `"start_erased": "engine"` (or
`"transmission"`, with a real TCM image source) and `"write": true` to model
a cold boot after a full code-flash erase interrupted **before the first data
record**. The source BIN supplies flash size and the password retained from
the separately programmed header; its file is never modified. The selected
core starts with all-FF code flash, a blank loader identity and a native
loader already listening. Its application diagnostics, security-seed requests
and arm routine stay silent. Other cores and the configured gateway remain
present.

This fixture represents the blank-app recovery established on the bench. It
does not represent every interrupted write: rewriting the reset vector before
an interruption can leave both the application and loader unreachable after
boot. The listener remains a protocol recorder, not proof of real hardware
acceptance. Power-cycling it preserves an erased core until a complete virtual
write commits; restarting with this profile recreates the erased fixture.

## Point the tool at it

- **WiCAN PassThru DLL** (Techstream, PCMflash, the CUW tool on Windows): set
  the WiCAN device address to this computer's LAN address and the port. The
  page and the command list every address the listener answers on.
- **SLCAN over TCP**: the tool's TCP address for the adapter.
- **YotaFlash itself**: Network address `j2534://127.0.0.1:6809` or
  `tcp://127.0.0.1:3333` in the device menu, or `-transport` on the CLI.

## The WiCAN wire protocol

The server answers what YotaFlash's own client (`internal/ecu/j2534tcp.go`)
and the WiCAN DLL send. Each packet has a 12-byte little-endian header:
magic `4A35`, version 1, type, sequence, channel and payload length.

| Type | Request | Answer |
| --- | --- | --- |
| `01` | HELLO | ACK, wire version 1 |
| `02` | OPEN | ACK with the device name `WiCAN J2534 1.5` |
| `03` | CLOSE | ACK, then the connection closes |
| `04` | CONNECT (protocol, flags, baud) | ACK with a new channel number |
| `05` | DISCONNECT | ACK |
| `10` | WRITE_MSGS | ACK, then the TX indications and replies as RX (`81`) |
| `11` / `12` | START_FILTER / STOP_FILTER | ACK; filters are recorded, not applied |
| `15` | IOCTL | SET_CONFIG recorded, READ_VBATT 13500 mV, GET_CONFIG and the buffer, filter and lookup-table clears (1, 7 to 13) acknowledged, others status 1 (not supported) |

An ACK carries a status and a result word. A message (in WRITE_MSGS and RX)
is six words (protocol, RX status, TX flags, timestamp, extra data index,
data size) and then the data: the CAN ID as four big-endian bytes and the
payload.

- **Protocol 5 (raw CAN)**, used by YotaFlash’s direct WiCAN TCP transport: every frame goes to the
  virtual bus, and the listener does the ECU side of ISO-TP (its flow control
  for multi-frame requests, the tool's flow control and block size for long
  replies).
- **Protocol 6 (ISO 15765)**, used by PCMflash, Techstream and YotaFlash’s Windows DLL transport: the DLL
  sends assembled messages. TX flag `80` marks extended addressing, with the
  address byte first. Each write gets a TX indication (RX status `09`, `89`
  extended) before the replies; a reply longer than one frame is announced
  with RX status `02` (`82` extended), and the message follows with status 0
  (`80` extended), as from the WiCAN.

Connections run concurrently and share one virtual vehicle, so a tool that
holds one connection while opening another works.

## The virtual vehicle

| CAN IDs | Module | Notes |
| --- | --- | --- |
| `700` / `708` | engine ECM | identification, reads, trouble codes, security, the arm |
| `701` / `709` | transmission core | only when the profile has one; reads its flash when the profile has a TCM image |
| `7DF` to `7E8`, flow control on `7E0` | functional OBD | `7E0` requests get no reply, as on the bench ECM; the transmission core also acknowledges mode 04 on `7E9` |
| `720` / `728` | gateway handshake | `A0 27`; `E0 27` comes back only when the profile has a gateway. `80` ends Toyota's reprogramming |
| `750` / `758`, address byte `5F` | central gateway | ISO-TP extended addressing; only when the profile has one |
| `001` / `002` | engine native loader | after the arm |
| `003` / `004` | transmission native loader | after the arm |

Replies are padded with `00`; tools pad with `AA` or `00`.

### Arming

PCMflash's sequence (captured on the bench 04B83 ECM, November 18 and 19,
2026), which YotaFlash's writer repeats:

1. `27 51` to the gateway at `750` with extended addressing (`750#5F022751`).
2. `10 02` on both cores: `50 02 00 32 01 F4`.
3. `27 01` and `27 02` on both cores. The seeds are the captured ones,
   `9A F7 82 15` (engine) and `22 BE B5 6B` (transmission); the key is the
   seed XOR `00 60 60 00`. A wrong key gets `7F 27 35`; SecurityAccess in the
   default session gets `7F 27 7F`.
4. `A0 27` three times on `720`.
5. `31 01 10 03` on both cores: `71 01 10 03`.

The arm starts a core's native loader and halts its application only when
all of these hold:

- the profile's write path plays along (else `7F 31 22`);
- the core is in the programming session (else `7F 31 22`) and unlocked
  (else `7F 31 33`);
- with a gateway in the profile, `27 51` came first;
- three `A0 27` handshakes came since the last power cycle;
- the abort latch is clear.

Otherwise the ECM still answers `71 01 10 03`, but the application
warm-reboots instead, as observed on the bench, and the abort latch is set.

The bench ECM has no gateway, so a real `27 51` reply has not been captured;
the listener answers `67 51` on `758` with address `5F`.

### The abort latch

On the bench ECM an arm works only as the first action after a cold boot: a
programming session left unfinished poisons every later arm until the power is
cycled, and `11 01` is refused (`7F 11 11`). The listener sets the latch when a
core leaves the programming session without arming, when a tool that opened a
programming session disconnects with a core still in it or mid-write (after
the erase), and when an arm fails a precondition above. **Power cycle** on the
page, Enter on the command line, or restarting the listener clears it. A core
whose flash was erased and not committed boots into its loader.

### The write, in memory

Once a core's loader runs, it plays along with any write and keeps the result
in memory:

| Tool sends | Loader answers |
| --- | --- |
| `00`, `00`, `20 07 01 00 02 00`, `07 00` | nothing (login setup) |
| the 4-byte password (the installed image's at `0x1004`) | `3C`, then the 16-byte calibration field at `0x100C`; a wrong password gets nothing |
| `3C` | nothing (acknowledges the loader identity) |
| `05` | `3C` |
| `75` | `FF` (the optional probe is unsupported in captured 04B33 loaders; the tool can continue with `76`) |
| `76` | `3C`, the memory info `00 00 00` + inclusive end address + `04 97 01` (transformed ZV, the bench ECM's), `3C` |
| `42` over the last page only | `3C`: the next record is PCMflash's header record; its password at `0xFE0` is what a blank loader then expects |
| `42 00 00` to the last page | `3C`: flash erased (in memory) |
| a `5A 56` record, in pieces of up to 1024 bytes | `3C` per piece |
| `50` after each piece | `3C`, status `00`, `3C` |
| `17` over the records | `3C`: the records that follow are compared with the written ones |
| `55` and four bytes | `3C`: the records are decoded, the finalizer sum is checked against them, and the image is committed |
| `65` to the TCM's loader after a complete verify pass | `3C`: the TCM image is committed (Techstream ends the TCM's update this way before the engine's) |
| `80` on `720` after a complete verify pass | every core with a completed verify pass commits its image (Toyota's CUW path, no reply) |
| anything else | `3C`, marked unknown in the capture |

After a commit the loader keeps running until a power cycle. In the web UI
the committed engine image also becomes `sim://`'s flash, so **Read ECU** and
**Open in Tune** show what the tool wrote. Nothing reaches a file or hardware.

`TestIntegrationBenchWritePlaythrough` and `TestIntegrationBenchCUWPlaythrough`
run YotaFlash's own PCMflash-style writer and Toyota-style CUW update against
the bench model and check the committed image byte for byte.

## Reading the capture

```
(0.997) # [1] tool connected from 10.0.0.128:51234
(0.998) # [1] J2534 PassThruConnect protocol 6 (ISO 15765), flags 0x0, 500000 baud: channel 1
(1.249) [1]   « 750/5F 2751  gateway (AE 5F) SecurityAccess 51 (gateway unlock)
(1.249) # [1] gateway unlocked (27 51 over extended addressing): flashing can arm
(1.249) [1]   » 758/5F 6751  gateway (AE 5F) SecurityAccess 51 positive (gateway unlocked)
(1.317) [1] tx 700#021002AAAAAAAAAA
(1.317) [1]   « 700 1002  DiagnosticSessionControl 02 (programming session)
(1.317) [1]   » 708 5002003201F4  DiagnosticSessionControl 02 positive (programming session)
(1.317) [1] rx 708#065002003201F400
```

- `(t)` is seconds since the listener started; `[n]` numbers the tool
  connection.
- `tx` and `rx` lines are CAN frames from and to the tool (raw CAN channels
  only).
- `«` is a reassembled request, `»` a reply, with the CAN ID (and the
  extended address after `/`), the payload and its reading: the UDS service
  or OBD mode with its parameters, `NEG` with the NRC for a negative reply,
  and the loader's reading of native traffic.
- `#` lines are adapter setup and state changes: unlocks, the loader
  starting, the latch, erase and commit.

The page keeps the last 5000 lines; the file keeps the whole session.
**Download capture** saves the current or last session's file.

## Not modeled

- The 23 ms `1C4` broadcast of a running application and the loader's
  unsolicited `01 3C` after the arm. A tool that waits for the broadcast to
  stop sees silence at once.
- Session timeouts, PassThru filters and periodic messages, and 29-bit IDs
  (recorded and ignored).
- The Techstream VIN-write and Smart Key fixtures of `techstream_ecu.py`.
- The transmission loader's memory info trailer, which repeats the engine's.
  A synthetic transmission core has no flash, so its loader accepts no
  password.
