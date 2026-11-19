# Contributing

Contributions to the **reader** and the **documentation** are welcome.

## Code
- Improvements to the reader: more CAN interfaces/adapters, platform fixes, reliability, tests.
- Keep it to plain protocol and tooling. This project documents *what* the OBD protocol is; it
  is not a teardown of any vendor's software, and PRs should not add one.
- The reader is pure standard library — please keep it dependency-free and cross-platform
  (macOS / Linux / Windows).

## Documentation
- Corrections and clarifications to the protocol and compatibility notes.
- If you confirm the read on another same-generation vehicle, a note in
  [docs/compatibility.md](docs/compatibility.md) (vehicle, year, ECU/calibration part number,
  flash size, result) helps everyone.

## Scope
Reading and offline image preparation are implemented. For additional firmware profiles,
include the calibration ID, image size, controller type and validation evidence. Live
writer profiles require evidence on the matching hardware.
