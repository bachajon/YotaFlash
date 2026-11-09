# Checksum findings (understood; implementation withheld)

**Status: understood and validated offline — implementation deliberately not published.**

A modified calibration will not be accepted by the ECU unless two ROM checksums are regenerated
to match. We have determined how both are computed:

- A **32-bit** value and a **16-bit** value live in a small, fixed field near the start of the
  image.
- Both derive from a single checksum computed over the image **with that field zeroed**.
- We can regenerate both offline, and have confirmed the result against known-good factory
  images — **every byte matches** — across many samples.

## Why we are not publishing the implementation
A checksum generator is only useful for producing a **flashable, modified** image. The write
path (see [write-findings.md](write-findings.md)) has **not** been validated on real hardware.
Shipping a turnkey checksum tool now would mainly help people build **unverified flashers**,
which is how ECUs get bricked.

We will release the checksum implementation **together with a verified writer** — not before.
That is a safety decision, not a secret: the method is standard, and anyone determined can
re-derive it. We simply won't be the ones handing out a flashing enabler before the flashing
itself is proven safe.
