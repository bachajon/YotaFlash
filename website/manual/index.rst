YotaFlash user guide
====================

YotaFlash is a local Go application for supported Toyota and Lexus Denso Gen-2
controllers. Download the executable for your computer and launch it to open
the browser UI. The default virtual ECU lets you try a full read before
connecting any hardware.

Downloads
---------

The current release is `v0.0.5 <https://github.com/bachajon/YotaFlash/releases/tag/v0.0.5>`_.
The repository is currently private. Sign in to GitHub with project access to
download a binary or open the repository links.

.. list-table::
   :header-rows: 1
   :widths: 22 39 39

   * - Platform
     - Build
     - Alternate build
   * - Windows
     - `64-bit <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-windows-amd64.exe>`_
     - `32-bit <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-windows-386.exe>`_
   * - macOS
     - `Apple silicon <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-macos-arm64>`_
     - `Intel <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-macos-amd64>`_
   * - Linux
     - `x86-64 <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-linux-amd64>`_
     - `ARM64 <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/YotaFlash-linux-arm64>`_

Compare the downloaded binary with the release’s
`SHA-256 checksums <https://github.com/bachajon/YotaFlash/releases/download/v0.0.5/SHA256SUMS>`_.
On macOS and Linux, give the binary execute permission before launching it.
For Windows J2534, use a build that matches the vendor driver's bitness.

.. toctree::
   :maxdepth: 2
   :caption: User guide

   workflows
   writing
   compatibility

Licensing
---------

YotaFlash is free for permitted noncommercial use under the
`PolyForm Noncommercial License 1.0.0 <https://github.com/bachajon/YotaFlash/blob/main/LICENSE>`_.
Paid tuning shops and commercial tuners need a
`commercial license <https://github.com/bachajon/YotaFlash/blob/main/COMMERCIAL-LICENSE.md>`_
for their services. Firmware is supplied by the user.
See the project README for its research and off-road or competition-use terms.

`Project home`_
