// Package wicanjob runs a Toyota update on a WiCAN Pro's script engine: it
// stages each part's records on the SD card, starts wican/toyota_gen2.be with
// the job's params and follows the run through /api/scripts/status.
package wicanjob

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
)

// Magic starts a records file.
const Magic = "YFR1"

// headerSize is the fixed part of a records file, before the length index.
const headerSize = 16

// pageSize is the flash a record programs.
const pageSize = 4096

// Flags of a records file.
const (
	flagTransformed = 1 // the records are transformed ZV
	flagHeader      = 2 // a BIN write's header record comes first, ahead of the flash records
)

// EncodeRecords lays records out as the script reads them (big-endian):
// "YFR1", the record count, flags (bit 0: transformed ZV), the total record
// bytes, their Adler-32, each record's length, then the records back to back.
// It returns the file and the Adler-32.
func EncodeRecords(records [][]byte, transformed bool) ([]byte, uint32, error) {
	return EncodeRecordsWithHeader(nil, records, transformed)
}

// EncodeRecordsWithHeader is EncodeRecords for a BIN write: header (when not
// nil) is the header record the loader takes before the flash records. It
// comes first in the file (flag bit 1) and is not counted in the record count.
func EncodeRecordsWithHeader(header []byte, records [][]byte, transformed bool) ([]byte, uint32, error) {
	if len(records) == 0 || len(records) > 0xfffe {
		return nil, 0, fmt.Errorf("%d records", len(records))
	}
	count := len(records)
	if header != nil {
		records = append([][]byte{header}, records...)
	}
	total := 0
	sum := adler32.New()
	for i, r := range records {
		if len(r) < 1 || len(r) > 8192 {
			return nil, 0, fmt.Errorf("record %d is %d bytes", i, len(r))
		}
		total += len(r)
		sum.Write(r)
	}
	out := make([]byte, headerSize+4*len(records), headerSize+4*len(records)+total)
	copy(out, Magic)
	binary.BigEndian.PutUint16(out[4:], uint16(count))
	var flags uint16
	if transformed {
		flags |= flagTransformed
	}
	if header != nil {
		flags |= flagHeader
	}
	binary.BigEndian.PutUint16(out[6:], flags)
	binary.BigEndian.PutUint32(out[8:], uint32(total))
	binary.BigEndian.PutUint32(out[12:], sum.Sum32())
	for i, r := range records {
		binary.BigEndian.PutUint32(out[headerSize+4*i:], uint32(len(r)))
	}
	for _, r := range records {
		out = append(out, r...)
	}
	return out, sum.Sum32(), nil
}

// DecodeRecords reads a records file back, checking its index and Adler-32.
// A BIN write's header record is left out.
func DecodeRecords(file []byte) (records [][]byte, transformed bool, err error) {
	_, records, transformed, err = DecodeRecordsWithHeader(file)
	return records, transformed, err
}

// DecodeRecordsWithHeader reads a records file back with its header record
// (nil for a CUW update's).
func DecodeRecordsWithHeader(file []byte) (header []byte, records [][]byte, transformed bool, err error) {
	if len(file) < headerSize || string(file[:4]) != Magic {
		return nil, nil, false, errors.New("not a YFR1 records file")
	}
	count := int(binary.BigEndian.Uint16(file[4:]))
	flags := binary.BigEndian.Uint16(file[6:])
	if flags&flagHeader != 0 {
		count++
	}
	total := int(binary.BigEndian.Uint32(file[8:]))
	want := binary.BigEndian.Uint32(file[12:])
	off := headerSize + 4*count
	if count == 0 || len(file) != off+total {
		return nil, nil, false, errors.New("records file size does not match its index")
	}
	for i := 0; i < count; i++ {
		n := int(binary.BigEndian.Uint32(file[headerSize+4*i:]))
		if n < 1 || off+n > len(file) {
			return nil, nil, false, fmt.Errorf("record %d overruns the file", i)
		}
		records = append(records, file[off:off+n])
		off += n
	}
	if off != len(file) || adler32.Checksum(file[headerSize+4*count:]) != want {
		return nil, nil, false, errors.New("records file checksum differs")
	}
	if flags&flagHeader != 0 {
		header, records = records[0], records[1:]
	}
	return header, records, flags&flagTransformed != 0, nil
}
