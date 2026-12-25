# P5 powertrain fault report

This increment reads the reviewed engine and transmission routes separately.
It is not a whole-vehicle health check. OBD codes, readiness, snapshots and
other ECUs remain separate operations. Reports do not identify the vehicle;
they are timestamped observations of the selected transport.

## Status selection and provenance

The embedded module-specific DTC reference catalogs supply table `0x242`
status records. Categories 1, 4 and 2 select test-failed, pending and confirmed
respectively. Their unconditional records have match masks/values `01`, `04`
and `08`, producing request `19 02 0D`. Conditional, ambiguous or changed
predicates are refused rather than guessed. Each exported profile retains the
source SHA-256 and row numbers.

Installed-library analysis of CommandCommon's status-mask construction and
classification informed this implementation. This is independent code, not a
strict clean-room claim. No vendor executable or decompiled implementation is
bundled. The module catalogs contain independently decoded reference records.

## Execution and failure semantics

For each reviewed route, the reader requests default session (`10 01`), extended
session (`10 03`), then `19 02 0D`. It restores default session with a fresh,
bounded context even after a failure. Requests have two-second deadlines and
the operation has a twenty-second overall context; final cleanup may take up
to two additional seconds. The backend owns and closes one adapter connection.

The positive reply must be `59 02`, one availability byte, then complete
four-byte DTC/status records. Duplicate codes, malformed records and statuses
inconsistent with the request or advertised availability are rejected. Every
three-byte DTC retains its failure type. Descriptions use that module's exact
catalog entry; unknown or ambiguous entries remain undescribed.

Unavailable status bits are **unavailable**, not clear. No supported requested
bits is an unsupported operation, not a clean module. A refusal, timeout or
cleanup failure remains visible per module, while another module's successful
result is preserved. Structured partial reports return HTTP 502 and remain
exportable. A new read removes stale rows before connecting. No clear, routine,
security-access, erase or program request is sent.

## Native and browser evidence

Techstream 18.00.008, Tacoma configuration 12044, was controlled through the
authorized Windows SSH UI helper. Its separate Engine and Transmission views
both requested `19 02 0D` from a write-disabled synthetic ECU. Four faults per
module exercised test-failed-only, pending-only, confirmed-only and all three
statuses. The native descriptions and displayed columns matched YotaFlash.
Historical-only/other-status fixtures were excluded from this selection.

YotaFlash's browser displayed all eight expected rows. The downloaded JSON
preserved source profiles, raw status bytes, timestamps and confirmed session
cleanup for both modules. Restarting the fixture with empty lists and reading
again removed all eight old rows and displayed zero matching faults separately
for each module.

Automated tests additionally cover missing availability bits, unsupported
availability, malformed and duplicate records, refusal, timeout, cancellation,
cleanup failure, independent module results, endpoint authorization/adapter
ownership and JSON export. A TCM session refusal retains the engine result and
releases the adapter. These are synthetic interoperability checks; they do not
establish support on other Toyota diagnostic families or actual vehicles.

Evidence: `tacoma/evidence/2026-12-24-techstream-catalog/powertrain-status/`.
