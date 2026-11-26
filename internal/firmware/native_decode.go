package firmware

import (
	"encoding/binary"
	"fmt"
)

// NativeRecordList splits a native ZV stream into its records, unchanged.
func NativeRecordList(data []byte) ([][]byte, error) {
	var records [][]byte
	for len(data) > 0 {
		if len(data) < 5 || data[0] != 0x5a || data[1] != 0x56 {
			return nil, fmt.Errorf("record %d: invalid ZV header", len(records))
		}
		size, header := int(binary.BigEndian.Uint16(data[3:5])), 5
		switch data[2] {
		case 0:
		case 1:
			header = 7
		default:
			return nil, fmt.Errorf("record %d: unsupported ZV record kind %d", len(records), data[2])
		}
		if len(data) < header || size > len(data)-header {
			return nil, fmt.Errorf("record %d: truncated ZV record", len(records))
		}
		records = append(records, data[:header+size:header+size])
		data = data[header+size:]
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("empty ZV stream")
	}
	return records, nil
}

func DecodeNativeImage(data []byte) ([]byte, error) {
	pages, err := decodePages(data)
	if err != nil {
		return nil, err
	}
	image := make([]byte, len(pages)*PageSize)
	for index, page := range pages {
		inversePage(image[index*PageSize:], page, index, len(pages))
	}
	return image, nil
}

// DecodeNativeRecord decodes record index of a count-record image to its
// 4 KiB page, undoing the transform when the loader takes transformed ZV.
func DecodeNativeRecord(record []byte, index, count int, transformed bool) ([]byte, error) {
	pages, err := decodePages(record)
	if err != nil {
		return nil, err
	}
	if len(pages) != 1 {
		return nil, fmt.Errorf("%d ZV records, not one", len(pages))
	}
	if !transformed {
		return pages[0], nil
	}
	page := make([]byte, PageSize)
	inversePage(page, pages[0], index, count)
	return page, nil
}

// decodePages decompresses each record of a ZV stream.
func decodePages(data []byte) ([][]byte, error) {
	var pages [][]byte
	for len(data) > 0 {
		if len(data) < 5 || data[0] != 0x5a || data[1] != 0x56 {
			return nil, fmt.Errorf("page %d: invalid ZV header", len(pages))
		}
		kind := data[2]
		size := int(binary.BigEndian.Uint16(data[3:5]))
		header := 5
		switch kind {
		case 0:
			if size != PageSize {
				return nil, fmt.Errorf("invalid raw ZV page size")
			}
		case 1:
			if len(data) < 7 || binary.BigEndian.Uint16(data[5:7]) != PageSize {
				return nil, fmt.Errorf("invalid compressed ZV page size")
			}
			header = 7
		default:
			return nil, fmt.Errorf("unsupported ZV record kind %d", kind)
		}
		if size > len(data)-header {
			return nil, fmt.Errorf("truncated ZV payload")
		}
		page := data[header : header+size]
		if kind == 1 {
			var err error
			page, err = decompressPage(page)
			if err != nil {
				return nil, fmt.Errorf("ZV page %d: %w", len(pages), err)
			}
		}
		pages = append(pages, page)
		data = data[header+size:]
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("empty ZV stream")
	}
	return pages, nil
}

func decompressPage(data []byte) ([]byte, error) {
	output := make([]byte, 0, PageSize)
	for len(data) > 0 {
		control := data[0]
		data = data[1:]
		if control < 32 {
			length := int(control) + 1
			if length > len(data) || length > PageSize-len(output) {
				return nil, fmt.Errorf("invalid literal run length")
			}
			output = append(output, data[:length]...)
			data = data[length:]
			continue
		}
		length := int(control>>5) + 2
		if length == 9 {
			if len(data) == 0 {
				return nil, fmt.Errorf("truncated long match length")
			}
			length += int(data[0])
			data = data[1:]
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("truncated match distance")
		}
		distance := 1 + int(control&31)*256 + int(data[0])
		data = data[1:]
		if distance > len(output) || length > PageSize-len(output) {
			return nil, fmt.Errorf("invalid match distance or length")
		}
		for range length {
			output = append(output, output[len(output)-distance])
		}
	}
	if len(output) != PageSize {
		return nil, fmt.Errorf("incorrect decompressed page size %d", len(output))
	}
	return output, nil
}

var inverseTables = func() [4][256]byte {
	var inverse [4][256]byte
	for i, table := range writeTables {
		for x, v := range table {
			inverse[i][v] = byte(x)
		}
	}
	return inverse
}()

func inversePage(out, page []byte, index, count int) {
	for i := 0; i < PageSize; i += 4 {
		if index == 1 && i < 36 || index == count-1 && i >= 0xfdc {
			copy(out[i:i+4], page[i:i+4])
			continue
		}
		a, b, c, d := page[i], page[i+1], page[i+2], page[i+3]
		u := inverseTables[0][a&0xf0|c>>4]
		v := inverseTables[1][a<<4|c&15]
		w := inverseTables[2][b&0xf0|d>>4]
		x := inverseTables[3][b<<4|d&15]
		out[i], out[i+1], out[i+2], out[i+3] = u&0xf0|v>>4, w&0xf0|x>>4, u<<4|v&15, w<<4|x&15
	}
}
