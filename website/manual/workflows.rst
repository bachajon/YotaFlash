Application guide
=================

Read ECU
--------

Start with **Virtual ECU** selected in the device menu. Choose **Read IDs**,
leave flash size on **Auto**, then choose **Read ECU**. When the read finishes,
YotaFlash saves the BIN and its SHA-256 in **Registry**. **Download .bin**
exports a copy immediately and **Open in Tune** opens the editor.

For a vehicle read, first confirm :doc:`compatibility`. Connect the adapter,
keep vehicle power stable and switch the ignition on with the engine off.
Select the adapter and module, read the IDs, and keep the original BIN and its
SHA-256 fingerprint as your backup.

Registry
--------

Choose **Import CUW** to add your own package to the displayed CUW directory.
YotaFlash checks its contents by SHA-256 even when the filename has changed.
**Present** means a local copy was found. **Missing** means the registry has
only its fingerprint. Choose **Refresh** after adding or removing files on disk.

Search the table by filename, calibration ID or SHA-256. Expand a CUW to see
its engine and transmission BINs. A matching BIN search opens its package rows
automatically. Saved copies appear beside their exact fingerprint with an
**Export BIN** link. Independent reads and tunes have their own rows.

Choose **tune** on an available BIN to open the editor. Choose **write** on
a BIN or CUW to review it in Read & Write ECU. Starting a write is a separate
step. A BIN marked **In CUW** opens directly from its package.

Choose **Export BIN** beside a saved read or tune to download it. Use your
browser’s “Ask where to save” setting to choose a folder for each export. The
desktop registry persists on disk. In the online demo, export your BINs
before reloading or closing the tab.

Tune maps
---------

Open a supported BIN in **Tune**. YotaFlash reads its exact calibration ID and
uses the registry to select an XDF map definition. It checks the image size,
item bounds and applicable table dimensions before applying the definition.
The current registry maps **18 calibration IDs to 14 definitions**.

Select a table to inspect its values and axes, change a cell and compare edits
with the original. Choose **Save BIN**, then **Save to Registry**. On supported
images, saving recalculates the ROM checksums. A valid checksum confirms the image’s
internal consistency. Vehicle compatibility and the CVN reported over OBD
are separate checks.

In **v0.0.5**, the shared **04B31/04B33** definition contains **756
calibration items** (542 tables and 214 scalar settings). The project verified
422 of those items by comparing third-party editor values with the bytes
changed by controlled edits. The definition flags axes whose physical meaning
still needs verification.
See the `definition registry and validation notes <https://github.com/bachajon/YotaFlash/blob/main/internal/tune/xdfs/README.md>`_.

Diagnostics
-----------

Open **Diagnostics** to read engine trouble codes, see their decoded descriptions
and check readiness status. Record the results before clearing any codes.
Clearing codes can also clear freeze-frame data and reset readiness monitors.

CAN console
-----------

Select the engine, transmission or functional OBD address and choose a preset
to send a read-only request. The bus monitor listens without transmitting.
Download a log to inspect the messages offline. Logs from a vehicle can contain
identifiers and should be reviewed before sharing.

Virtual ECU
-----------

The built-in synthetic profile provides a deterministic 2 MiB engine image
and demo maps. Use it to practice reading and editing without an adapter.
You can also create a profile from an image you supply. Simulator results
describe the simulated controller. Physical verification is recorded in
:doc:`compatibility`.

`Project home`_
