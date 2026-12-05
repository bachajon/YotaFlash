Vehicles and adapters
=====================

Verified hardware
-----------------

The bench reference is the Tacoma 3.5L V6 in the 2016–2023 generation.
Reads, writes and checksum correction are verified on select Denso Gen-2
ECUs. Engine write evidence includes the 04B82/04B83 and 04B03/04B04 pairs
and there are bench results for selected transmission writes. Check the
specific ECU, calibration ID and flash size against the
`full compatibility matrix <https://github.com/bachajon/YotaFlash/blob/main/docs/compatibility.md#vehicle-matrix>`_.

Candidates
----------

Same-engine-family candidates still need read, write and CVN verification on
the individual controller.

.. list-table::
   :header-rows: 1
   :widths: 24 76

   * - Family
     - Models and years
   * - Toyota 3.5L V6
     - Highlander (2017–23), Sienna (2017–20), Avalon (2016–22), Camry V6 (2018–24)
   * - Lexus 3.5L V6
     - RX 350 (2016–22), ES 350 (2019–24), IS 350 (2016–23), GS 350 (2016–20)
   * - Lower confidence
     - Corolla / Auris 1.2T and China-market Camry 2.0 (2015–19), Lexus NX / RX / IS / GS / RC 2.0T variants (2015–22)

Adapters
--------

**WiCAN Pro.** Connect using USB SLCAN or Wi-Fi with the native CAN-over-TCP
interface on Windows, macOS or Linux. The verified Tacoma bench read used
WiCAN Pro over USB SLCAN. The WiCAN two-stage writer can stage an update on
the device, which then performs the write.

**Windows J2534 PassThru.** Install the vendor driver and use the matching
32- or 64-bit Windows executable. Select the registered device in the menu.
The Tactrix OpenPort 2.0 is an interface example awaiting model-specific
bench verification.

**USB SLCAN.** Select the serial port of an adapter running SLCAN firmware
on Windows, macOS or Linux. A CANable 2.0 needs a suitable breakout cable or
bench connection. Model-specific CANable 2.0 bench verification is pending.

`Adapter setup reference <https://github.com/bachajon/YotaFlash/blob/main/reader/README.md>`_
· `Project home`_
