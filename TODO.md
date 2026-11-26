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
- [ ] Time a real update at 300 µs, such as T-0022-20 on the 2019 bench ECM from 04B31 and
      04070-A, with a full readback.

## Windows

Every hardware write so far ran on macOS over USB SLCAN.

- [ ] Windows build: install, start, web UI, device list.
- [ ] WiCAN J2534 driver (`j2534://`, `j2534dll://`): identify, read the engine and TCM,
      BIN write, CUW update, recovery.
- [ ] USB SLCAN on COM ports, and TCP SLCAN (`tcp://…:3333`).
- [ ] Tactrix OpenPort 2.0 through J2534.
- [ ] Journal and recovery across a Windows restart.
