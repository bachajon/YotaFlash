Flashing and recovery
=====================

Choose an image
---------------

Supply a Toyota CUW update or a prepared BIN that matches the controller.
Read the ECU identity and verify the installed calibration, module and flash
size. A two-part CUW includes both the engine and transmission controller
(TCM). Keep the original read and maintain stable power through programming.

**ROM Adler-32** in the file preview is the checksum stored in the selected
BIN or CUW attachment. **Reference OBD CVN** shows a recorded observation
for the selected BIN’s full **SHA-256**, or **Unknown** if none is available.
The accompanying note explains how the reference was obtained. On the
desktop, a BIN entry in the registry's ``references.json`` can include an
``obd_cvn`` object with an eight-digit hexadecimal ``value`` and a ``note``
describing the observation.

**OBD CVN** in ECU identity is the value the controller returned to
Mode 09 PID 06 on the last identity read. These
values can differ even for the same calibration. To verify the contents of
a write, compare a fresh ECU readback with the exact image that was written.

Dry run first
-------------

**Dry run first** is checked by default. Choose **Start dry run** to compare
every record without erasing flash. For a two-part CUW, the engine is compared
first, then the TCM in the same powered session. Each loader acknowledges
its native ``65`` close command. A completed comparison can report different
contents when the target differs from the installed calibration.

After the comparison, cancel to stop or hold the write confirmation for
**five seconds**. Choosing to skip comparison still requires the same hold.
After authorization, programming continues in the same session without a
mid-run power cycle. CUW programming follows Toyota’s TCM-first order.

A complete dry run shows that the adapter and driver carried the comparison
traffic. Stable power and successful erasing and programming are still
required. Bench tests verified the full comparisons and loader reentry.
Virtual-ECU tests cover the revised authorization flow.

Interrupted writes
------------------

Keep the recovery journal, the exact target image and the same physical ECU
together. Follow the application’s recovery instructions for the adapter and
controller in use. Physical recovery evidence varies by ECU and image size.
After successful programming, follow the indicated power-cycle instructions
and verify the result by reading the module back.

`Full write and recovery reference <https://github.com/bachajon/YotaFlash/blob/main/webui/README.md#write-and-recovery>`_
· `Project home`_
