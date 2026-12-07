# TODO

Work to do while the bench ECMs are here, before the release and the truck.

## Techstream procedures to capture

Capture each one on the bench with the WiCAN J2534 driver log, as with T-0034-18, then
implement it so YotaFlash can reset learning after a flash.

- [x] TCM **Reset Memory**: clears the ECT's learned shift and lock-up values (captured;
      **Reset TCM** on the Diagnostics page, `-reset-learning transmission`).
- [x] Engine learned-value reset (captured; **Reset engine**, `-reset-learning engine`).
- [x] DTC clear and readiness (captured: `10 01` then OBD `04` per module, never UDS
      `14`; **Clear all** does the same, and **Readiness** decodes OBD `01 01` / `01 41`).
- [x] VIN write and the ECM-replacement steps (captured; YotaFlash writes the engine VIN).

## Write speed

YotaFlash's T-0022-20 update on the 2019 bench ECM took about 12 minutes over USB SLCAN;
Techstream's T-0034-18 took about 5. Nearly all of the difference was YotaFlash's own
spacing of consecutive frames. See [frame pacing](docs/write-findings.md#frame-pacing).

- [x] Fastest frame pacing over USB SLCAN: both loaders took every spacing down to 250 µs,
      and full passes at 250 µs (engine 04B33, TCM 04072) matched every record (2026-11-26).
- [ ] The same over WiFi (TCP SLCAN) and J2534, which keep 1 ms for now.
- [x] Measure throughput without writing: `-throughput` verifies (`17`) the installed
      calibration's records at each spacing. The loader takes `17` with nothing erased.
- [x] Use the proven pacing in the writer: 300 µs over USB SLCAN, 1 ms elsewhere, and
      `?gap=` on the transport address to override.
- [x] A real TCM update at 300 µs: T-0022-20's TCM part reflashed 04072 on the 2019 bench
      ECM in 73 s from the arm to `80` (3m11s at the old pacing), and a full readback matched
      the destination (2026-11-26).
- [x] The engine part at 300 µs: T-0022-20's engine part reflashed 04B33 in 2m20s from the
      arm to `80` (8m32s at the old pacing), and a full readback matched (2026-11-26).
- [ ] Closing the USB serial adapter after a write took 29 s (TCM) and 2m41s (engine); reads
      close at once. The web UI now reports the result first and notes a slow close on the
      console, and the CLI prints how long it took. On a bus the ECM is broadcasting on,
      WiCAN took frames to an unused ID only about every 0.6 ms, and a close after 2,000 of
      them at 300 µs waited about 0.8 s for the rest (flushing the host's output queue did
      not help). Find what holds the close after a real write.

## Read speed

The ECM sends a read reply's consecutive frames about 3.07 ms apart whatever STmin the flow
control asks for, and refuses `23` blocks over 250 bytes (`7F 23 31` for 255, and for
2-byte sizes); `0x7E0` does not answer UDS. A 2 MiB engine read takes 16m39s (2.05 KiB/s)
and the TCM 10m26s; PCMflash took about 18.5 minutes for the engine. The engine and the TCM
answer at full speed at the same time.

- [ ] Read the engine and the TCM at once, so reading both takes about as long as the engine.
- [ ] Confirm on the bench what the loader reports when `17` meets a mismatch.
- [ ] Differential read: with a known base (a CUW destination or an earlier read), verify each
      record with `17` and read only the records that differ over UDS.
- [ ] Decode how the ECM computes its CVN (not the stored checksum field), so a library image
      can be recognised from `09 06` alone.

## Windows

Every hardware write so far ran on macOS over USB SLCAN.

- [ ] Windows build: install, start, web UI, device list.
- [ ] WiCAN J2534 driver (`j2534://`, `j2534dll://`): identify, read the engine and TCM,
      BIN write, CUW update, recovery.
- [ ] USB SLCAN on COM ports, and TCP SLCAN (`tcp://…:3333`).
- [ ] Tactrix OpenPort 2.0 through J2534.
- [ ] Journal and recovery across a Windows restart.

## Anti-theft start inhibit

Thieves are registering new Smart Keys over the OBD port, and on some Toyotas reach the
Smart Key ECU through the headlight wiring. Neither path touches the engine ECM, so a
start check in our own ECM code would still stop the truck with a newly registered key.

- [ ] Start inhibit in the engine image: the engine will not start unless the driver holds
      a chosen button while pressing start (or within a few seconds of IG ON). Once it has
      started, it stays allowed until IG off, so a stall never strands the driver.
- [ ] Choose the button: find which switches the ECM reads directly (the cruise stalk, the
      brake switch, a spare input wired to a hidden switch) rather than over CAN, where a
      thief could forge them.
- [ ] Find where the code already stops a start (the immobilizer's start authorization, or a
      fuel or ignition cut), and hook the check in there instead of adding a new cut.
- [ ] Decide what a refused start looks like: no crank, or crank without firing. Set no DTC,
      and keep readiness and the immobilizer link unaffected.
- [ ] A way to turn it off without a laptop, in case the button fails.
- [ ] Prove it on the bench twin (04B31) before the truck. A dealer CUW update removes it,
      so YotaFlash should offer to reapply it afterwards.
