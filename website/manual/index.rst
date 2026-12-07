YotaFlash user guide
====================

YotaFlash is a local Go application for supported Toyota and Lexus Denso Gen-2
controllers. Download the executable for your computer and launch it to open
the browser UI. The default virtual ECU lets you try a full read before
connecting any hardware. You can also
`try the virtual ECU in your browser <https://yotaflash.io/demo/>`_ to open
the same interface with the synthetic vehicle selected. Read, edit and write
its virtual flash, or explore Diagnostics and the CAN Console. Each tab has
its own session. Use the desktop application to connect physical hardware.

Downloads
---------

Choose your operating system and architecture from the
`latest GitHub release <https://github.com/bachajon/YotaFlash/releases/latest>`_.
YotaFlash is source-available. You can also inspect the
`source code <https://github.com/bachajon/YotaFlash>`_ and
`build the application yourself <https://github.com/bachajon/YotaFlash/blob/main/DEVELOPMENT.md#build-and-run-locally>`_.

.. list-table::
   :header-rows: 1
   :widths: 22 39 39

   * - Platform
     - Build
     - Alternate build
   * - Windows
     - `64-bit <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-windows-amd64.exe>`_
     - `32-bit <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-windows-386.exe>`_
   * - macOS
     - `Apple silicon <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-macos-arm64>`_
     - `Intel <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-macos-amd64>`_
   * - Linux
     - `x86-64 <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-linux-amd64>`_
     - `ARM64 <https://github.com/bachajon/YotaFlash/releases/latest/download/YotaFlash-linux-arm64>`_

Compare the downloaded binary with the release’s
`SHA-256 checksums <https://github.com/bachajon/YotaFlash/releases/latest/download/SHA256SUMS>`_.
On macOS and Linux, give the binary execute permission before launching it.
J2534 is supported only in the **x86 (32-bit) Windows build**.

.. toctree::
   :maxdepth: 2
   :caption: User guide

   workflows
   writing
   compatibility

Licensing
---------

YotaFlash is free for permitted noncommercial use under the
`YotaFlash Noncommercial License 1.0 <https://yotaflash.io/license.txt>`_.
Every commercial use requires a separate paid written license. This includes
internal business use, paid tuning services, and commercial distribution.
Turbocharger and supercharger kit makers, including Magnuson Superchargers
and ProCharger, must obtain a license before including YotaFlash with a kit
or advertising it as the kit's flashing software, even if customers download
it separately.

Contact `bachajon@protonmail.com <mailto:bachajon@protonmail.com>`_ with your
business name and intended use.

Firmware is supplied by the user.
See the project README for its research and off-road or competition-use terms.

`Project home`_
