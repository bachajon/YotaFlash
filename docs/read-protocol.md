# Reading a Denso Gen-2 (RH850) ECU over OBD-II

The Go reader uses stock UDS with ISO-TP over classic CAN. Its engine request
ID is `0x700` and the response ID is `0x708`. The Toyota transmission controller
uses `0x701` and `0x709`. YotaFlash's live reader currently targets the engine
pair. See the [reader guide](../reader/README.md).

## Sequence

1. Enter the extended session with `10 03`. The positive reply starts with
   `50 03`.
2. Send `23 15 01 <offset:u32be> <length:u8>` for each block. ALFID `0x15`
   encodes five address bytes and one length byte. The address consists of
   region byte `01` and a four-byte offset. The positive reply is
   `63 <data>`, and the reader expects exactly the requested length.
3. Advance by the number of bytes read. The default request size is
   `0xFA` (250 bytes), reduced for the final block. The Go reader retries
   incomplete replies or transport errors with a bounded retry count and
   surfaces a negative read response.
4. Request the default session with `10 01` when the read ends, including
   after an error or cancellation once the extended session is established.

The continuous read loop sends no separate TesterPresent traffic. The
read-only console can send supported TesterPresent and diagnostic requests.
The read path uses no programming session or seed/key exchange.

## Flash size and detection

| CLI selector | Bytes | Size | Candidate mirror |
| --- | ---: | ---: | ---: |
| `1.28M` | `0x140000` | 1.25 MiB | `0x13FFDC` |
| `1.5M` | `0x180000` | 1.5 MiB | `0x17FFDC` |
| `2M` | `0x200000` | 2 MiB | `0x1FFFDC` |

Auto detection reads 36 bytes at `0x1000` and compares them with the same
length at each candidate mirror. It requires a recognizable calibration
prefix and one exact mirror match. Select a size manually if detection
cannot establish a unique match. The Go detection path has virtual ECU
coverage at all three sizes.

The reader sends session-control and read requests. Programming uses a
separate [write sequence](write-findings.md).
