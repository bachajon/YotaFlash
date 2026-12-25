# Active-test controller findings

This is a static, reference-only finding from the native Techstream modules.

`MultiActTstCtrl.dll` exports `Run`, `Stop`, `StartMultiActiveTest`, and
`StopMultiActiveTest`. Its imports construct distinct send and receive objects
for start, routine-start, and stop messages: `CStartActTstSnd`,
`CStartActTstRcv`, `CStartRoutineActTstSnd`, `CStartRoutineActTstRcv`,
`CStopActTstSnd`, and `CStopActTstRcv`.

`StopActTst.dll` and `StopActTst_Init.dll` each export only `Execute` and call
`CDataMonitorCtrl::DataMonitorRun`. Cleanup therefore appears coupled to the
data-monitor/session controller rather than being a single universal UDS
request. Exact request bytes, timing, and default-session restoration remain
unproven.

These findings are represented in the active-signal provenance catalog and do
not enable execution. A complete implementation still requires one isolated
trace containing discovery, support filtering, start, polling, stop, and
session restoration for a selected routine.
