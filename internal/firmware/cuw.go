package firmware

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math"
)

const cuwMagic = "\x00CALIBRATION\x00"
const cuwVersion = 4
const cuwHeaderSize = 42

type Attachment struct {
	Name    string
	Payload []byte
}

type CUW struct {
	Metadata    []byte
	Attachments []Attachment
}

func ascii(data []byte) bool {
	for _, b := range data {
		if b >= 128 {
			return false
		}
	}
	return true
}

// IsCUW reports a Toyota calibration update container.
func IsCUW(data []byte) bool { return bytes.HasPrefix(data, []byte(cuwMagic)) }

// ParseCUW checks the file size and all three levels of CRC32.
func ParseCUW(data []byte) (CUW, error) {
	if len(data) < cuwHeaderSize || !bytes.HasPrefix(data, []byte(cuwMagic)) || data[13] != cuwVersion {
		return CUW{}, fmt.Errorf("not a supported version 4 CUW")
	}
	if binary.BigEndian.Uint32(data[14:18]) != crc32.ChecksumIEEE(data[18:]) || uint64(binary.BigEndian.Uint32(data[18:22])) != uint64(len(data)) {
		return CUW{}, fmt.Errorf("CUW file size or CRC32 mismatch")
	}
	if binary.BigEndian.Uint16(data[22:24]) != 10 || string(data[24:34]) != "attach.att" {
		return CUW{}, fmt.Errorf("invalid CUW metadata descriptor")
	}
	length := uint64(binary.BigEndian.Uint32(data[34:38]))
	if length == 0 || length >= uint64(len(data)-cuwHeaderSize) {
		return CUW{}, fmt.Errorf("invalid CUW metadata length or missing attachment count")
	}
	end := cuwHeaderSize + int(length)
	metadata := data[cuwHeaderSize:end]
	if crc32.ChecksumIEEE(metadata) != binary.BigEndian.Uint32(data[38:42]) {
		return CUW{}, fmt.Errorf("CUW metadata CRC32 mismatch")
	}
	count := int(data[end])
	remaining := data[end+1:]
	result := CUW{Metadata: metadata, Attachments: make([]Attachment, 0, count)}
	for range count {
		if len(remaining) < 10 {
			return CUW{}, fmt.Errorf("truncated CUW attachment descriptor")
		}
		nameSize := int(binary.BigEndian.Uint16(remaining))
		if nameSize == 0 || nameSize > len(remaining)-10 || !ascii(remaining[2:2+nameSize]) {
			return CUW{}, fmt.Errorf("invalid CUW attachment name")
		}
		name := string(remaining[2 : 2+nameSize])
		remaining = remaining[2+nameSize:]
		size := uint64(binary.BigEndian.Uint32(remaining))
		checksum := binary.BigEndian.Uint32(remaining[4:8])
		remaining = remaining[8:]
		if size > uint64(len(remaining)) {
			return CUW{}, fmt.Errorf("truncated CUW payload for %q", name)
		}
		payload := remaining[:int(size)]
		if crc32.ChecksumIEEE(payload) != checksum {
			return CUW{}, fmt.Errorf("CUW attachment CRC32 mismatch: %q", name)
		}
		result.Attachments = append(result.Attachments, Attachment{name, payload})
		remaining = remaining[int(size):]
	}
	if len(remaining) != 0 {
		return CUW{}, fmt.Errorf("trailing data after CUW attachments")
	}
	return result, nil
}

// BuildCUW serializes the container with recomputed lengths and CRCs.
func BuildCUW(c CUW) ([]byte, error) {
	if len(c.Metadata) == 0 || len(c.Attachments) > 255 {
		return nil, fmt.Errorf("invalid CUW metadata or attachment count")
	}
	size := uint64(cuwHeaderSize) + uint64(len(c.Metadata)) + 1
	for _, a := range c.Attachments {
		if len(a.Name) == 0 || len(a.Name) > 65535 || !ascii([]byte(a.Name)) {
			return nil, fmt.Errorf("invalid CUW attachment name")
		}
		size += uint64(len(a.Payload)) + uint64(len(a.Name)) + 10
	}
	if size > math.MaxUint32 || size > uint64(math.MaxInt) {
		return nil, fmt.Errorf("CUW is too large")
	}
	out := make([]byte, 0, int(size))
	out = append(out, cuwMagic...)
	out = append(out, cuwVersion, 0, 0, 0, 0)
	out = binary.BigEndian.AppendUint32(out, uint32(size))
	out = binary.BigEndian.AppendUint16(out, 10)
	out = append(out, "attach.att"...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(c.Metadata)))
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(c.Metadata))
	out = append(out, c.Metadata...)
	out = append(out, byte(len(c.Attachments)))
	for _, a := range c.Attachments {
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.Name)))
		out = append(out, a.Name...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(a.Payload)))
		out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(a.Payload))
		out = append(out, a.Payload...)
	}
	binary.BigEndian.PutUint32(out[14:18], crc32.ChecksumIEEE(out[18:]))
	return out, nil
}

func DecodeCUWPayload(payload []byte) ([]byte, error) {
	stream, err := decodeCUWHex(payload)
	if err != nil {
		return nil, err
	}
	return DecodeNativeImage(stream)
}

// decodeCUWHex turns an attachment's ASCII hex into its native record stream.
func decodeCUWHex(payload []byte) ([]byte, error) {
	compact := make([]byte, 0, len(payload))
	for _, b := range payload {
		switch b {
		case ' ', '\t', '\n', '\r':
		default:
			compact = append(compact, b)
		}
	}
	if len(compact) == 0 {
		return nil, fmt.Errorf("empty ASCII-hex payload")
	}
	n, err := hex.Decode(compact, compact)
	if err != nil {
		return nil, fmt.Errorf("invalid CUW ASCII-hex payload: %w", err)
	}
	return compact[:n], nil
}

func EncodeCUWPayload(image []byte) ([]byte, error) {
	if len(image) == 0 || len(image)%PageSize != 0 {
		return nil, fmt.Errorf("image must contain complete 4 KiB pages")
	}
	const digits = "0123456789ABCDEF"
	var result []byte
	for _, record := range nativeImageRecords(image, true) {
		for start := 0; start < len(record); start += 16 {
			for _, b := range record[start:min(start+16, len(record))] {
				result = append(result, digits[b>>4], digits[b&15])
			}
			result = append(result, '\r', '\n')
		}
	}
	return result, nil
}
