# Techstream operation capture playbook

This document defines the evidence required before a reference-only diagnostic
operation can become executable in YotaFlash. Catalog names and database rows
are not sufficient: each route needs a complete request/response lifecycle and
an observed cleanup path.

## Capture contract

For every operation, save a trace with these phases in order:

1. `discover` — module selection and ECU presence/identity checks.
2. `support` — the capability query and the ECU's positive or negative reply.
3. `start` — session, security, or routine-start traffic.
4. `poll` — every request/response shape used while the operation is active.
5. `stop` — the explicit stop/cancel request and response.
6. `restore` — return to the default diagnostic session, including tester-present
   behavior and any ignition or gateway cleanup.

Each event must retain direction, raw hexadecimal request/response payloads,
the observed outcome, target module, transport, and timestamp. Remove VINs,
serial numbers, and other vehicle identifiers before committing a fixture.

The repository validator is deliberately strict:

```sh
go run ./tools/diagnostictrace -trace path/to/trace.json
```

A trace passing validation is evidence for review only. It does not turn an
operation executable automatically.

## Body live data

Capture one supported and one unsupported data-list request for each body
module family. Record the DID/subfunction, response length, scaling bytes,
availability conditions, and behavior after a timeout. Stop the stream and
prove that the ECU returns to the pre-operation session.

## Active tests and routines

Use a non-actuating virtual ECU or an isolated bench fixture. Capture the
support query, routine start, periodic status/result polling, explicit abort,
timeout, and restore traffic. A database label or a Techstream button name
cannot authorize an active test by itself; the result must identify the safety
preconditions and side effects.

## Customization and settings

Capture read, validation, write, ECU acknowledgement, and rollback/cancel
paths separately. Record whether a setting is volatile or persisted, and prove
the post-write readback. Until both read and write lifecycles are reviewed,
the setting remains reference-only.

## Promotion checklist

An operation may be promoted only when:

- the trace validates against a known operation key;
- all six lifecycle phases are present;
- positive, negative, timeout, and cancellation behavior are documented;
- the virtual ECU can replay the trace deterministically;
- the implementation has explicit cleanup and cancellation handling;
- focused Go and browser tests cover the route; and
- the capability matrix changes from reference-only/unverified only after
  those checks pass.

