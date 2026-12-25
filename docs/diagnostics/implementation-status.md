# Diagnostic interoperability

This branch develops an independent implementation of Toyota diagnostic
workflows. Techstream 18.00.008 is the behavioral oracle. It is not a strict
clean-room project: research has included decompiled program behavior. Vendor
executables and decompiled implementations are not bundled with the application.

## Evidence rules

Each executable catalog operation must identify its request, reply validation,
applicability, session requirements, timeouts, side effects and oracle evidence.
Reference database rows alone do not establish those facts. Unknown data remains
viewable but cannot be executed. Simulator acceptance is interoperability evidence,
not proof of vehicle support. No broad scan of unlisted addresses is performed.

Distinguish database candidates, passive CAN observations, live diagnostic replies,
validated capabilities and prior cached results. Silence is inconclusive. A
negative diagnostic response proves communication but does not prove support for
the requested function. Every new scan obtains fresh results; no result survives
a transport/vehicle change as a live detection.

## Coverage ledger

The Diagnostics catalog also exposes a machine-readable capability matrix. It
is the UI/API scope ledger: each entry records its scope, evidence, status and
whether execution is permitted. `reference-only` and `unverified` entries are
validated as non-executable at load time.

| Area | Existing YotaFlash | Work still required for Techstream parity |
| --- | --- | --- |
| Vehicle selection | VIN/engine identification | Model/year/options to ECU candidate group; regional coverage |
| ECU discovery | Engine/TCM and flash gateway checks | Database candidates, passive mapping, gateway support bits, protocol judgement |
| Health check | Separate P5 engine/TCM fault reports with native-checked status columns, exact module descriptions, partial failures and JSON export; separate OBD/readiness; combined discovery/health snapshot | Other ECU families, network faults and hardware validation |
| Broader P5 DTC inventory | Read-only exporter now extracts exact DTC keys, source rows, label IDs and raw records from additional Techstream P5 DDBs such as ABS, body, gateway, airbag, EPB, meter, HVAC and power-source control | Matching language-table descriptions, live route support, applicability, status reads and clearing remain unverified |
| Data list | P5 previews: 27 engine and 8 transmission measurements; availability, named states, shared-DID polling and filters; searchable non-executable references for 2,167 engine, 2,077 transmission and nine body-module catalogs; body catalogs are labeled and explicitly reference-only | Broader executable signal coverage, remaining condition kinds, runtime layouts, latest transmission browser check and hardware validation |
| Freeze frames | P5 engine DTC-linked snapshots with individual-record fallback; 27 native-validated measurements with snapshot availability; separate 19 05 base-record retrieval preview | Broader decoders and condition kinds, numbered-path native display parity, zero-count fallback, extended record groups, OBD paths, other ECUs and hardware validation |
| Active tests | Native P5 operation boundary documented; raw Engine/ECT routine and status tables embedded and browsable; no commands exposed | Capture one complete P5 test lifecycle, decode per-test constraints, confirm request sequences, release/stop behavior |
| Utilities | VIN and engine/TCM learning reset | Applicability, multi-step procedures, cancellation and cleanup |
| Customization | Not generalized | Read/validate/write/restore schemas and confirmed setting meanings |
| Network topology | Raw CAN monitor | NSF mapping, sub-bus support records, distinguish inferred/observed topology |
| Reporting | CAN logs, timestamped P5 powertrain faults, live session JSON and per-signal history; exportable discovery/health snapshot; offline snapshot comparison | Broader whole-vehicle coverage and native report-format compatibility |
| Access-controlled services | No new implementation planned without authorized access | Legitimate vendor-supported authorization; no bypasses |

Full Techstream parity is not yet implemented or validated. This ledger is a scope
tracker, not a compatibility claim.

The [powertrain fault report](p5-powertrain-report.md) reads engine and
transmission independently. Eight synthetic faults were checked against native
Techstream, including single and combined status bits. Partial failures retain
the other module's results; unavailable bits and unread modules are explicit.

The [transmission live-data preview](p5-transmission-live.md) adds eight
native-checked values and an ECU selector. It uses a separate ECT_P5 catalog
and route, while sharing bounded sampling and cleanup with the engine reader.

The reference data-list catalog embeds the independently extracted Engine_P5 and
ECT_P5 monitor databases. The browser can search signal names, data IDs, bit
ranges and default physical coefficients, with source hashes and explicit
non-executable scope. These rows do not create requests or establish support.

The vehicle diagnostic snapshot endpoint combines fresh reviewed route discovery
with the separate engine/TCM fault report and preserves partial results. It is
exportable JSON and does not infer vehicle-wide absence from silence.

The [P5 freeze-frame increment](p5-freeze-frames.md) adds a separate stored-data
view. The reviewed decoder now covers 27 synthetic event measurements, including
shared sensor bodies, unit selectors and snapshot-specific availability flags.
The snapshot ID column is distinct from the live-data ID column; unreviewed
fields retain their raw bytes. The independent numbered lookup continues even if DTC-linked discovery is
empty or unsupported. Each path reports its own outcome; unsupported is not
reported as an empty ECU. Requests are bounded and restore the default session on exit.

The [P5 DTC catalog increment](p5-dtc-catalog.md) adds module-scoped JSON
description references (1,506 Engine and 1,505 ECT rows). Five known descriptions
and one deliberately unknown code were checked against native Techstream and
the browser using a synthetic ECU. These are reference counts, not additional
vehicle capabilities. Duplicate/conditional variants remain unresolved. OBD
reports with multiple matching UDS failure types now stay separate.

The availability-rule increment is documented in
[P5 support conditions](p5-support-conditions.md). The reference importer now
resolves the prerequisite joins for 239 Engine and 235 ECT signal rows. Those
shared-database counts do not establish real-vehicle support. The subsequent
[display-pattern increment](p5-display-patterns.md) expands the preview to fourteen
measurements, including drive mode and snow/second-start status. Its reference
joins cover 667 Engine and 641 ECT signal rows; those counts are not executable
or hardware-validated coverage.

The [shared sensor reply increment](p5-sensor-pack.md) adds thirteen native-checked
throttle, accelerator and ignition measurements. The preview now contains 27
measurements. Text and availability filters organize the displayed rows without
changing the polling plan. These are synthetic-ECU checks, not real-vehicle
compatibility claims.

## Sources inspected

* Installed Techstream `GetMntEcuListV2_DT.dll`: candidate selector `0x12c`.
* `CommandCommon.dll`: category `0x110`, frame `0x111`, protocol judgement
  `0x102`; request/reply mask validation and cache handling.
* `GetCanBusEcuList.dll`: passive NSF selector `0x120`, sub-bus selector `0x134`.
* `GetCGWCanBusChkList_DT.dll`: sub-bus selectors `0x134` and `0x153`.
* `IT3Data_BDC_NA.vds`: read-only Jet queries for VIN pattern `3TMCZ5AN%`,
  186 settings and four ECU setting records. This is not the candidate catalog.
* Native Techstream discovery captured against the synthetic Tacoma ECU:
  engine TesterPresent responds; several other targets do not. Unsupported
  follow-up DIDs are not fabricated into successful simulator responses.

Research evidence is retained separately in the Tacoma research repository:
`docs/research/techstream-ecu-discovery-RE.md` and
`evidence/2026-12-24-techstream-discovery/`. The embedded BDC reference preserves
source provenance and the extract hash. Names and units will be added only after
the associated database records and oracle behavior establish their meaning.

## Current implementation and database findings

The Diagnostics page now offers a fresh engine/TCM communication check, with
separate accepted, rejected, silent, and transport-error outcomes. It uses the
existing adapter lock and authenticated local API. The four-ECU BDC reference
has a searchable, read-only browser. Its category names resolve to Engine (372),
EMPS (405), Air Conditioner (450), and Power Source Control (454). This BDC subset
is not a complete Tacoma module list.

The offline importer in `tools/diagnosticcatalog/` independently parses the
management database container, variable records, ECU categories, vehicle names,
ECU groups, and candidate ECU joins. The inspected NA database has 67 table
segments and 2,002 ECU categories. Exact model-name selection for Tacoma produces
98 vehicle keys, 359 group rows, and 1,234 candidate rows referencing 46 ECU
category IDs across generations/options. Named selections resolve through the
VIN-decision, vehicle-label and option tables. This yields 67 selections covering
65 of those vehicle keys, including 36 third-generation configurations for
2016–2023. Older unresolved selections remain unresolved. Runtime VIN matching,
option exclusions and per-candidate communication have not been validated.

Source `NA/DB/Toyota.ddb` SHA-256:
`63ee18391421a7b02996eef282bc8ea3251889981d9cf9e1722e89f4952cb19e`.
The full category/candidate extraction is retained in the research repository.
The 36 third-generation configurations are embedded as a reference catalog,
not an executable catalog. Standard installed-library string
decompression succeeded; a separate native database-constructor query harness
failed to initialize and is not used as evidence of successful database queries.

Candidate connection references now resolve frame, logical bus and communication
settings keys. Explicit frames include request bytes and masked reply checks;
the Go matcher rejects truncated replies and unspecified patterns. Protocol
defaults remain distinct and non-executable. Configuration 12044 has 28 default
checks and one explicit occupant-detection check. The default path delegates to
the communication library's initialization logic, which still needs route,
session and retry validation before expanding live discovery. Selecting a
configuration displays these references but sends nothing.

The initialization trace now resolves protocol table `0x10d`, function table
`0x112` (function `0x67`), and frame table `0x111`. The reference route catalog
contains 36 distinct ECU/bus entries: 34 CAN entries and two unresolved legacy
entries. It retains source rows, raw protocol records and source hashes.
Normal CAN routes use the reviewed physical response-address rule; extended
routes preserve the extra address byte, so the several targets on `0x750` are
not merged. Initialization uses `3E` or `3E 00` and a positive-service check.
This is distinct from the explicit masked-reply connection check.

All 36 configurations now have reference plans. Shared physical routes are
grouped without discarding their logical module names. Configuration 12044 has
29 candidates, 27 distinct CAN routes and one unresolved legacy candidate;
engine and one cruise entry share the same route. The Diagnostics reference
table displays route, extension and initialization fields. An explicit
configuration check now probes each reviewed CAN route once, using its `3E`
or `3E 00` initialization request and a one-second response window. It never
changes sessions or runs the additional database connection/feature requests.
Native retry policy, session behavior and capability discovery remain separate
work before claiming Techstream health-check parity.

Eleven hash-registered stock CUW packages now have vehicle applicability metadata
and exact source/destination calibration links. The UI can filter package
references by a selected configuration's model/year/engine and by an exact CID.
For example, `04B33` overlaps eight 2019–2020 2GR-FKS configurations (Smart Key and
radar-cruise variants). This is not confirmation of vehicle-type applicability,
the other controller's calibration, hardware compatibility, or write eligibility.

Validation completed: non-integration Go suite, 18 JavaScript tests, synthetic
importer bounds/layout tests, and browser checks against `sim://`. These checks
do not establish whole-vehicle scan or real-vehicle diagnostic feature parity.

Route increment validation: all configuration candidates accounted for, shared
routes and extension preservation checked, 14 Python importer tests and five
diagnostics JavaScript tests passed. The web catalog is readable while the
adapter is locked, confirming that viewing references needs no ECU connection.
Go diagnostics and web UI suites passed (the web suite requires loopback test
listeners). Browser verification confirmed all 29 rows for configuration 12044,
distinct address extensions, no console errors, and an exact `8966304B3100`
filter returning the `04B33` engine update link. No hardware was contacted.

## Streamed configuration communication checks

`POST /api/diagnostics/configuration-scan` accepts a reviewed configuration key,
not user-supplied requests or addresses. The existing token, Origin and exclusive
adapter checks apply. Results stream as NDJSON with completed/total route counts,
per-route timings and distinct responding/rejected/pending/no-response/error
states. A transport error stops the scan. A client disconnect cancels the request;
the adapter lock remains held through link cleanup. The UI clears prior results
when the configuration or adapter changes and displays skipped legacy candidates.

The new transport helper sends only TesterPresent. Normal adapter-managed ISO-TP
pairs retain their adapter path and logging observers, with no raw retry after an
ambiguous send failure. Other reviewed routes use classic-CAN single frames with
the optional address-extension byte. Replies must match the response ID and
extension; malformed frames fail and pending replies cannot extend the deadline.
Raw receive calls use short intervals so cancellation is noticed while waiting.
Driver send/close calls still depend on the existing driver's timeout behavior.

`compare_discovery_capture.py` correlates an existing native Techstream PDU log
with route references and retains unmatched probes rather than hiding them.
Eight distinct initialization requests in the retained synthetic-ECU capture
match catalog routes. This confirms those request/address combinations only,
not all catalog routes or higher-level behavior. The report is retained as
`native-discovery-route-correlation.json` in the research evidence directory.

The built-in virtual ECU now leaves valid traffic to unmodelled module addresses
unanswered instead of treating it as a broken CAN transport. Malformed classic
CAN frames remain errors. The traffic logger preserves extended-address frames
instead of confusing the leading address byte with normal ISO-TP flow control.

Browser validation with `sim://`: configuration 12044 completes 27/27 routes in
about 25 seconds, reporting two responding routes and one explicitly skipped
legacy candidate. Cancelling after partial progress and starting a new scan both
worked, with no browser console errors. Unit/API checks cover normal/extended
framing, adapter ownership, malformed replies, pending deadlines, cancellation,
auth/adapter exclusion, unknown-configuration rejection and stream parsing.
No real vehicle was contacted. Full diagnostic parity remains incomplete.

## P5 data-list foundation

The offline importer now joins data-list names, physical conversion defaults,
unit names, data-ID references and conditional-support references. It extracted
2,167 Engine_P5 and 2,077 ECT_P5 rows, retaining 26 unresolved data-ID links in
each database. These are overlapping shared catalogs, not installed Tacoma
capabilities. Full reference extracts remain in the research evidence directory.

Go now includes bounded, coverage-aware P5 support-bitmap decoding. The bitmap decoder itself performs
no I/O; the later six-value preview uses it through a separately validated caller. Runtime scaling overrides,
conditional predicates, packet layouts and numeric formatting still require
oracle validation. See [data-list findings](data-list-findings.md) for source
addresses, hashes, extraction counts and the remaining gates. Validation for this
increment: diagnostics Go suite and 21 Python importer/correlation tests passed.

## Native numeric validation and simulator channel lifecycle

The ordinary integer conversion now matches 1,521 native calls into the installed
32-bit Techstream DLL. Cases span all 131 coefficient/sign/width shapes in the
extracted Engine/ECT catalogs plus signed boundaries. An explicit overflow flag
accompanies the native-compatible 32-bit result. Final unit formatting, special
encodings, conditional support and runtime layouts are still separate gates.

An opt-in synthetic measurement fixture supplies six engine DIDs with generated
support masks. It does not load real firmware, enable firmware writes, or change
the default virtual ECU's capabilities. Native navigation is now possible through
an SSH-launched interactive Windows UI task, with target/focus checks and screen
captures; this research helper is outside the application.

The first native data-list run exposed a virtual J2534 transport mismatch: channel
IDs increased indefinitely after disconnects, while WiCAN's DLL accepts only IDs
1–8. Later connects were reported by the virtual wire server but could not be used
by the driver. The simulator now reuses released IDs, enforces its eight-channel
capacity, and rejects writes/disconnects on unknown channels. Regression coverage
includes 100 reconnect cycles, concurrent allocation, exhaustion and hole reuse.
The original failed native trace is retained. The corrected simulator subsequently passed native six-value Data List display,
followed by matching values in the new browser preview. Details and limits are
recorded in [data-list findings](data-list-findings.md#native-ui-and-yotaflash-preview-validation).


## Live session history

Each 30-second engine or transmission read retains its events in browser memory.
Review recording shows elapsed seconds from the first event for each selected
signal. A missing value is displayed as a dash. Save recording exports JSON
with the module, source database hash, parameter definitions, timestamped events
and stream outcome. Event timestamps come from the Go reader. Session start
and finish reflect the browser clock. Save before switching adapters or ECUs,
starting a new read or leaving the page. This is a YotaFlash format. Native
recording file compatibility and live browser validation remain open.
