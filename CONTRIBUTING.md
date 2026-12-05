# Contributing

YotaFlash uses Go 1.23 or newer. The Go executable embeds the browser UI.
The Tacoma research repository maintains the reference implementation.

## Contributor agreement

Before a contribution is merged, every contributor must explicitly accept the [YotaFlash Contributor License Agreement version 1.0](CLA.md), or be covered by an authorized organization representative. The agreement preserves your ownership and allows the project owner to offer your contributions under noncommercial, commercial and future licenses. Follow the acceptance instructions in the CLA. Maintainers must record acceptance before merging; the PR checkbox alone is insufficient. Questions and private employer authorization can be sent to [bachajon@protonmail.com](mailto:bachajon@protonmail.com).

## Code and tests

- Keep the reader and UI usable on macOS, Linux, and Windows. Windows J2534 DLL
  access lives in Windows-specific Go files.
- Use the existing CAN link and virtual ECU interfaces when adding transports
  or protocol tests. Keep automated tests independent of bench hardware.
- Add a regression test for changes to frame handling, checksum calculation,
  or write and recovery state transitions. Name tests that exercise multiple
  layers with the `TestIntegration` prefix.

```sh
go test -count=1 -skip '^TestIntegration' ./...
go test -count=1 -run '^TestIntegration' ./...
go vet ./...
```

## Compatibility reports

For a vehicle or adapter report, include the vehicle, year, ECU part number,
installed calibration, adapter and transport, flash size in bytes, and result.
For a proposed checksum profile, include the calibration ID, decoded size,
and stock-image validation. For a proposed live write profile, include the
bench evidence for erase, transfer, finalization, reboot, readback, and recovery.
Identify whether a result came from package inspection, a simulator, or hardware.
Follow the [compatibility guide](docs/compatibility.md).
