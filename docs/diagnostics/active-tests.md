# Active-test operation registry

This is the boundary for the next diagnostic increment. Techstream 18.00.008
does not treat an active test as a single universal request. The P5 path has a
database-backed discovery phase followed by a support check and only then
constructs an operation request.

## Native evidence

| Stage | Native component | Observed dependency | YotaFlash status |
| --- | --- | --- | --- |
| Load active-test records | `GetActTstListP5_DT.dll` | `CDbActTestP5ResRecords`, `CDbRoutineActTestP5ResRecords`, `GetActiveTestName` | Registry boundary identified |
| Build supported routine list | `GetActTstListP5_DT.dll` | `CreateEnableRIdList` and `CheckSupportRid` | Request shape still unresolved |
| Load initialization metadata | `GetActTstInitP5_DT.dll` | `CDbActTestP5ResRecords`, `CDbRoutineActTestP5ResRecords`, `CCmdSupportDataIdList` | Registry boundary identified |
| Execute a selected test | `SingleRoutineActTstP5_DT.dll`, `MultiActTstCtrl.dll` | `CCmdActTstData` | Not implemented |
| Stop and restore | `StopActTst.dll`, `StopActTst_Init.dll` | Native cleanup path | Not implemented |

The import table also shows that the P5 list path depends on a separate
`KgpDataCtrl.dll` database record layer and `CommandCommon.dll` support checks.
Database names and descriptions therefore belong in the operation registry.
They do not authorize sending a request.

The disassembly adds two concrete details to that boundary. The list command
constructs a `CCmdActTstData` object and populates a command list after loading
database records. It separately calls `CreateEnableDataIdList` and
`CreateEnableRIdList`; those are capability filters, not the active-test start
command. The native list path also contains a `COMMAND_DATA` selector and a
database record lookup before the result list is appended. No literal RID or
positive vehicle reply was recovered from this function, so the registry must
not infer either one from the object layout.

This means the clean-room implementation should have three independent layers:

1. a catalog layer for names, help text and source database provenance
2. a capability layer for supported DID/RID checks
3. an execution layer that is enabled only after a trace proves start, polling,
   stop and session restoration

The installed Engine_P5 database contains 67 rows in native routine table
`0x47` and 19 rows in routine-status table `0x48`. The corresponding ECT_P5
database contains 41 and 17 rows. Their fixed record widths are 64 and 12
bytes respectively. These counts are useful inventory evidence, but the row
fields are not yet semantically decoded well enough to expose a routine name,
request payload or completion predicate. The source database hashes remain in
the research evidence; YotaFlash does not ship vendor databases or executables.

Those raw records are now embedded as `p5-active-reference.json`. The
Diagnostics page displays per-module table counts, and the API exposes source
hashes, fixed widths and raw little-endian words. This is an inventory and
trace-correlation aid only; it cannot be selected to send a request.

Keeping those layers separate prevents a database entry from becoming an
accidental command sender.

The initialization DLL narrows the next stage further. Its import table includes
`CheckSupportPanel`, `CheckSupportPid`, `GetCommFrmInfo` and
`CommCacheSndRcvExt`, alongside constructors for active-test pattern, physical
data and unit records. This supports a model where initialization first checks
the selected panel and PID against the database, then obtains communication
frame metadata from the P5 cache. It still does not reveal the vehicle request
payload or the result state machine, so these imports are evidence for a
capability-preparation phase only.

The execution and cleanup components provide a stronger boundary without
revealing arbitrary payloads. `SingleRoutineActTstP5_DT.dll` imports database
accessors for `GetRoutineCommand`, `GetRoutineStatusPattern` and data-value
pressure, then uses `GetCommFrmInfo` and `CommFrameSendReceiveExt`. That is
evidence for a database-derived start/status exchange and response validation.
`MultiActTstCtrl.dll` contains distinct start and stop send/receive command
objects and dispatches through `CCommCtrlMain::CommandExecute`. The stop DLLs
delegate to `CDataMonitorCtrl::DataMonitorRun`, which indicates cleanup is a
controller operation rather than a guessed standalone UDS frame. These facts
still do not identify the selected routine or its bytes.

`MultiActTstCtrl.dll` also exposes separate `Run`, `Stop`,
`StartMultiActiveTest` and `StopMultiActiveTest` entry points. Its worker has
named normal-response and stop-operation events and waits up to 2000
milliseconds for the worker handle. The stop path signals the stop event before
stopping the worker. These are host-side lifecycle controls, not proof of an
ECU timeout or a protocol-level stop frame, but they establish that YotaFlash
needs cancellation and cleanup ownership around any future active-test session.

The single-routine `Execute` export first validates a command context and then
enters a helper that requires the routine command, status pattern and
communication context to be present. The helper contains host sleeps of 200 ms
and 5 seconds on separate retry or error paths. Those constants must not be
treated as ECU P2 values. They are useful for reproducing host-side timing in a
simulator, but the actual ECU timeout remains unresolved.

Static disassembly also shows the helper requesting a frame list through a
command selector represented as `0x1AD` and checking a returned frame byte
against `0x22` before continuing. These are useful oracle observations, but they
are not a complete ECU request. The routine mapping, parameter encoding, full
positive response, polling termination and cleanup bytes remain unresolved, so
YotaFlash keeps the operation reference-only.

The helper also creates a communication-frame list, calls `GetCommFrmInfo`
with a selector taken from the command context, and passes the resulting frame
to `CommFrameSendReceiveExt`. It checks the returned library status and then
examines a response byte before accepting the exchange. The status constants
seen in error branches are library error values, not ECU negative-response
codes, so they are recorded as host evidence rather than mapped to UDS.

The inspected artifacts were Techstream 18.00.008 files from the authorized
Windows host. Their SHA-256 values are `GetActTstListP5_DT.dll`
`fe20f3551df8d42d300dac8bd42e83882d86fd6d96f7556d0051f8a386196bb6`,
`GetActTstInitP5_DT.dll`
`f800eed77276b76d64a8bfac8bf14f217b2595565930f5fa9a8364f1b65423e2`,
`Engine_P5.ddb`
`967653fdbb377ebd68477d00113fc9ec4e5be1f5694e3557a0f1801408b2661d`, and
`ECT_P5.ddb`
`bf5d1d427bee59187a3f06d2372ac98f1dc699a3fd2fc6c64243561b79225ede`.
The additional execution artifacts are `SingleRoutineActTstP5_DT.dll`
`f4be7b48751ea328f0111d8a0628d114af5391799cde43b72aa87b5b647e7adf`,
`MultiActTstCtrl.dll`
`f235f2968b1d5de5f6d3434f2b4ece61f032cfb507bf3df61e66052afee03d67`,
`StopActTst.dll`
`5bdc0ce195654e0e9692695258b1f01b05cec808fa525afbc9320a9a2e863bda`, and
`StopActTst_Init.dll`
`0c042dceedd96ca48387a53662bd806c317885592596a9bcf97f69a6f6b139c3`.

## Registry contract

Each future operation record must contain a stable local key, display name,
module and protocol family, source database hash and record identity,
initialization/support/execute request definitions, positive-reply validation,
cancellation behavior, explicit side effects, required conditions, maximum
duration, evidence links, and an executable flag. The flag remains false until
all of those fields are known.

Unknown records remain visible as reference data. A record with an unknown RID,
request payload, or stop sequence cannot be sent by the web UI or CLI.

## Current conclusion

The native DLL evidence is sufficient to build the registry and support-check
architecture. It is insufficient to implement a safe active test yet. The next
capture must exercise one selected P5 active test against the isolated virtual
ECU and retain the complete sequence, including session entry, RID support,
start, result polling, stop, and default-session restoration. No active-test
request has been sent by this branch.

## Negative routine classification

The retained J2534 capture at
`/Users/user/git/tacoma/evidence/2026-12-05-techstream-04b31-04b33/active-j2534.log.1`
contains `31 01 10 03` on both the engine and TCM paths. In that capture it is
the reviewed flash-loader transition immediately before the large `5A` transfer
records. It is not an active-test command and is not used to populate the
active-test registry. This confirms that a `31` service alone is insufficient
to name or execute an active test. A valid active-test trace must distinguish
its RID and parameter bytes from the loader transition, then show polling,
stop, and session restoration.
