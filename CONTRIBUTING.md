# Contributing

The single most valuable thing you can contribute is **your ECU image**. Building open table
definitions (the map of what's tunable, and where) is a *differential* problem: the more real
bins we can compare, the faster the whole community gets a complete, peer-reviewed map.

## What helps most (in order)
1. **A stock → tuned pair you own, from the same base.** The highest-value data there is: the
   difference shows exactly which bytes change. Only contribute a tune that is *yours*.
2. **Stock bins with part numbers we don't have yet.** Diversity of calibrations beats volume
   of identical ones.
3. **Any stock bin + metadata.** Vehicle, year, and the ECU/calibration part number
   (e.g. `89663-04Bxx`). A bin with no context is far less useful.

### Read your own ECU — it is safe
Use [`reader/`](reader/). The read is non-destructive; it cannot harm your ECU.

## Privacy — scrub before you send
An ECU image can contain identifying data.
- **Keep** technical identifiers — the ECU / calibration part number. Those are the whole point.
- **Remove** vehicle-identifying data — VIN and anything like it.

A one-click **anonymizer** is planned (strip VIN, keep the ECU/cal identifiers). Until it ships,
understand that you are responsible for what you share. We also strip/refuse anything that looks
like a VIN on our side, but please scrub first.

## What we will NOT host
- **Anyone's commercial tune files.** We do not redistribute paid tunes. We study *differences*
  and publish *findings* — addresses and scalings — so the community can build its own
  peer-reviewed tables. We never republish someone else's binary.

## How to send (not via git)
- **Do not** commit a binary or open a pull request containing a bin — binaries do not belong in
  git (size + privacy).
- Submission channel: **_TBD — a drop link / form will be posted here and on the community
  threads._**
- The repository tracks only a text manifest of the collection: [bins/manifest.md](bins/manifest.md).

## Code contributions
PRs that improve the reader (new interfaces/adapters, platform fixes, docs) are welcome. Keep it
to plain protocol and tooling — this project documents *what* the protocol is, not a teardown of
any vendor's software.
