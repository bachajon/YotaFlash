package firmware

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

const PageSize = 4096

var writeTables = [4][]byte{
	decodeTable("e0dfb940a94110e29798f3c9205ad40729ae0ef7fe68d8157f8a2a7069256f491fa36a5550044c3bb3c42f6212fd5d1833449afc9d6358ca22b2b89b80fadaee4accf21defcd2354dcab0b0dfbf432c02b5c77c5b5359505264d926ca52181851ce79c569f271e177566ddff362eaf9619f6d6d0d567e95f7887a0a7c1b6881acf79be52a1b73f538e93d7b01bde7e91bb013831376d6bf189908f575bd9006043d30ce36113adba24f0827a7bc751cbe48d2d3a59b4837d0a3999acd2f5e8842c5eeaa6457cc2e54b4fed86ec0334a442658b0914943ddb0674728c73ebbdaa6ef8c3b1a80fe1084e3ccec8d1c676bf166430283e46e6f9711147bc4802a29e"),
	decodeTable("213e87012052d8cec02fe0f76146addfa04b81cb601850a9b1f278fa99e141280bac4230b23282126af13b45a62202067ca3e5978b2c8c2a68ea6403fd9b253a74132dabba240f7df565ef1cd74d6d597a4fc5daa8b5f4931bbc0753ddd298e4b9b00e198f92493f9d27f83de86e4ea258b7179ec68e3547cfd0eeb4ed77408333c17f679189de3196f6eb00d51f29758436d9af665fff88799ff96ba13856119a1d346ca5dbd1231a5c43c30c2e95e27be95d71c22b1562ccc8ca51bb4463f30572bfd3bd1ebefb7ee3c45ab3aa0a8d9404a45b54e60d8aa773cd5580fc4cd6863cb66f4a7076ecc7ae1008fedc37575e488509f02614b8d439e790699c16c9"),
	decodeTable("03bfb9b34c986af289ab4532fb6b645b7182c4d1bd3aec80658cb2c5dc11953b49cf87eb773156ba63369679662bafd823916808c1f8372f4f851319c3e950d926a0a654fe07394e7b5986900960c0b7ced6b16e0c9e4058ea20764af999d43f0d142aad44b6622e84bb5ccc33f7050ed5a37cfcf341aa2d5522cb939ae48e1c978a0bacb570fa15e21da71b2443386cdb7542302c8b941272e806525acae3d0e1a9780a8867f12848d2bc7feff04b81b05d1600e68f6146d701216da218c702bec6171e3dee3547275ff66f749ff4deff10dfc83e2992e07e51b85e1f9de7a157259b3cc2a41af5839cdaa8b4d373e5edc969cdaea57a04fd7ddd4d53340f8d"),
	decodeTable("331146d8414788ff01a52b21d320c9597f08894426f973861874beb1bffb80f703b5feb3e5625c45ce2202045114dbf109bbfae2ebf2b44bac6f818b8248f33c0b0c132ce3c17a0d6d7b524da2343ecc2dc4658d9406dd9ebc558cf4ed274ca76e3a9a4ed779969dee7ede5e2edce790ef981684c61977916bd94f40d6b01067d217d172833f391ef6e15f5638a6120f70ea6cc0a1695b9f6176a8da58b768f8cbab92e0fce43bc24ad0b69c8a53ba00e8541c1ab9f532a42a3595a01b7c28c55db275fd9b43addf49d523e9ec07caaa8705a3857d6ad4cd93250a7864c3635a2faf60e68ea9423050c87166cfbd37990e29c7ae1d3115971f8fb8573d3624f0"),
}

func decodeTable(s string) []byte {
	table, err := hex.DecodeString(s)
	if err != nil || len(table) != 256 {
		panic("invalid native write table")
	}
	return table
}

func transformPage(data []byte, page, count int) []byte {
	out := bytes.Clone(data)
	for i := 0; i < len(data); i += 4 {
		if page == 1 && i < 36 || page == count-1 && i >= 0xfdc {
			continue
		}
		a, b, c, d := data[i], data[i+1], data[i+2], data[i+3]
		u := writeTables[0][a&0xf0|c>>4]
		v := writeTables[1][a<<4|c&15]
		w := writeTables[2][b&0xf0|d>>4]
		x := writeTables[3][b<<4|d&15]
		out[i], out[i+1], out[i+2], out[i+3] = u&0xf0|v>>4, w&0xf0|x>>4, u<<4|v&15, w<<4|x&15
	}
	return out
}

// compressPage encodes the loader's LZF dialect. A nil result selects a raw record.
func compressPage(data []byte, history []int) []byte {
	clear(history)
	out := make([]byte, 1, len(data))
	literal := 0
	flush := func(reserve bool) {
		if literal == 0 {
			out = out[:len(out)-1]
		} else {
			out[len(out)-literal-1] = byte(literal - 1)
			if reserve {
				out = append(out, 0)
			}
		}
		literal = 0
	}
	hash := func(i int) uint16 {
		value := int(data[i])<<16 | int(data[i+1])<<8 | int(data[i+2])
		return uint16((value >> 8) - value*5)
	}
	capacity := len(data) - 4
	for i := 0; i < len(data); {
		if i < len(data)-2 {
			bucket := hash(i)
			previous := history[bucket]
			history[bucket] = i
			distance := i - previous - 1
			if previous > 0 && distance < 8192 && bytes.Equal(data[previous:previous+3], data[i:i+3]) {
				flush(false)
				length := 3
				limit := min(len(data)-i-2, 264)
				for length < limit && data[previous+length] == data[i+length] {
					length++
				}
				code := length - 2
				if code < 7 {
					out = append(out, byte(code<<5|distance>>8))
				} else {
					out = append(out, byte(0xe0|distance>>8), byte(code-7))
				}
				out = append(out, byte(distance), 0)
				i += length
				if i < len(data)-2 {
					history[hash(i-2)] = i - 2
					history[hash(i-1)] = i - 1
				}
				if len(out) > capacity {
					return nil
				}
				continue
			}
		}
		out = append(out, data[i])
		literal++
		if literal == 32 {
			flush(true)
		}
		if i < len(data)-2 && len(out) > capacity {
			return nil
		}
		i++
	}
	flush(false)
	if len(out) > capacity {
		return nil
	}
	return out
}

func nativeRecord(data []byte, history []int) []byte {
	compressed := compressPage(data, history)
	if compressed == nil {
		return append([]byte{0x5a, 0x56, 0, 0x10, 0}, data...)
	}
	record := []byte{0x5a, 0x56, 1, 0, 0, 0x10, 0}
	binary.BigEndian.PutUint16(record[3:], uint16(len(compressed)))
	return append(record, compressed...)
}

// NativeRecords builds the separate header and all code-flash records.
func NativeRecords(image []byte, transformed bool) ([]byte, [][]byte) {
	header := make([]byte, PageSize)
	copy(header[0xfe0:], image[0x1004:0x100c])
	copy(header[0xff8:], image[0x101c:0x1024])
	return nativeRecord(header, make([]int, 65536)), nativeImageRecords(image, transformed)
}

func nativeImageRecords(image []byte, transformed bool) [][]byte {
	history := make([]int, 65536)
	count := len(image) / PageSize
	records := make([][]byte, count)
	for i := range records {
		page := image[i*PageSize : (i+1)*PageSize]
		if transformed {
			page = transformPage(page, i, count)
		}
		records[i] = nativeRecord(page, history)
	}
	return records
}

// NativeRecordAt encodes one image page using the same rolling compressor
// history as NativeRecords. It is useful for a narrow read-only probe whose
// candidate changes only one native record; callers do not need to rebuild all
// other records for every candidate.
func NativeRecordAt(image []byte, index int, transformed bool) ([]byte, error) {
	if len(image) == 0 || len(image)%PageSize != 0 {
		return nil, fmt.Errorf("image size %#x is not a whole-page image", len(image))
	}
	count := len(image) / PageSize
	if index < 0 || index >= count {
		return nil, fmt.Errorf("native record %#x is outside the image", index)
	}
	history := make([]int, 65536)
	for i := 0; i <= index; i++ {
		page := image[i*PageSize : (i+1)*PageSize]
		if transformed {
			page = transformPage(page, i, count)
		}
		record := nativeRecord(page, history)
		if i == index {
			return record, nil
		}
	}
	return nil, fmt.Errorf("native record %#x was not encoded", index)
}
