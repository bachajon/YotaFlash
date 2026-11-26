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

YotaFlash's T-0034-18 update took about 13 minutes over USB SLCAN; Techstream's took about
5, at roughly 1,500 frames a second. YotaFlash waits at least 1 ms between consecutive
frames even when the loader's flow control allows none.

- [ ] Find the fastest frame pacing the loaders accept reliably over USB SLCAN, and over
      WiFi and J2534.
- [ ] Measure throughput without writing. Candidate: after login, a verify-only pass
      (`17`) over the records of the image already installed, which the loader compares
      with flash without programming. First confirm on the bench that the loader takes
      `17` without a preceding erase and only reports a mismatch.
- [ ] Use the proven pacing in the writer, keeping a conservative fallback.

## Windows

Every hardware write so far ran on macOS over USB SLCAN.

- [ ] Windows build: install, start, web UI, device list.
- [ ] WiCAN J2534 driver (`j2534://`, `j2534dll://`): identify, read the engine and TCM,
      BIN write, CUW update, recovery.
- [ ] USB SLCAN on COM ports, and TCP SLCAN (`tcp://…:3333`).
- [ ] Tactrix OpenPort 2.0 through J2534.
- [ ] Journal and recovery across a Windows restart.
