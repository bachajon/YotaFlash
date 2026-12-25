package diagnostics

import (
	"encoding/json"
	"os"
	"testing"
)

func TestIntegerConversionAgainstNativeTechstream(t *testing.T) {
	data, err := os.ReadFile("testdata/native-p5-integer.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		SchemaVersion int    `json:"schema_version"`
		SourceSHA256  string `json:"source_sha256"`
		FunctionRVA   string `json:"function_rva"`
		Cases         []struct {
			IntegerConversion
			Raw      uint32 `json:"raw"`
			Expected int32  `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || fixture.SourceSHA256 != "69b4984cff21632ace4e6b16829cb5197b68c169d3d2f3b0a832fca6ecf05118" || fixture.FunctionRVA != "00007480" || len(fixture.Cases) != 1521 {
		t.Fatal("unexpected native oracle fixture")
	}
	for i, tc := range fixture.Cases {
		got, err := tc.Convert(tc.Raw)
		if err != nil || got.Value != tc.Expected {
			t.Fatalf("native case %d %+v: got %+v, %v", i, tc, got, err)
		}
	}
}

func TestExtractMSBField(t *testing.T) {
	for _, tc := range []struct {
		payload     []byte
		first, last uint16
		want        uint32
	}{
		{[]byte{0x12, 0x34}, 0, 15, 0x1234},
		{[]byte{0x12, 0x34}, 4, 11, 0x23},
		{[]byte{0x80}, 0, 0, 1},
		{[]byte{1}, 7, 7, 1},
		{[]byte{0xff, 0xff, 0xff, 0xff}, 0, 31, 0xffffffff},
		{[]byte{0x09, 0x1a, 0x2b, 0x3c, 0x48}, 1, 32, 0x12345678},
	} {
		got, err := ExtractMSBField(tc.payload, tc.first, tc.last)
		if err != nil || got != tc.want {
			t.Fatalf("%x[%d:%d] = %x, %v; want %x", tc.payload, tc.first, tc.last, got, err, tc.want)
		}
	}
	for _, bounds := range [][2]uint16{{0, 8}, {3, 2}, {0, 32}, {65535, 65535}} {
		if _, err := ExtractMSBField([]byte{0}, bounds[0], bounds[1]); err == nil {
			t.Fatalf("accepted invalid range %v", bounds)
		}
	}
	if _, err := ExtractMSBField(nil, 0, 0); err == nil {
		t.Fatal("accepted empty payload")
	}
}

func TestIntegerConversionExamples(t *testing.T) {
	for _, tc := range []struct {
		c        IntegerConversion
		raw      uint32
		want     int32
		overflow bool
	}{
		{IntegerConversion{0, 16, 1, 4, 0}, 4000, 1000, false},
		{IntegerConversion{0, 8, 1, 1, -40}, 100, 60, false},
		{IntegerConversion{0, 16, 1, 100, 0}, 13500, 135, false},
		{IntegerConversion{1, 8, 3, 2, -40}, 0xff, -41, false},
		{IntegerConversion{3, 8, 1, 1, 0}, 0x85, -5, false},
		{IntegerConversion{3, 8, 1, 1, 0}, 0x80, 0, false},
		{IntegerConversion{0, 32, 1, 1, 0}, 0xffffffff, -1, true},
		{IntegerConversion{1, 32, 1, 1, 0}, 0xffffffff, -1, false},
	} {
		got, err := tc.c.Convert(tc.raw)
		if err != nil || got.Value != tc.want || got.Overflow != tc.overflow {
			t.Fatalf("%+v raw=%x: %+v %v", tc.c, tc.raw, got, err)
		}
	}
}

func TestIntegerConversionRejectsUnreviewedInputs(t *testing.T) {
	for _, c := range []IntegerConversion{
		{0, 0, 1, 1, 0}, {0, 33, 1, 1, 0}, {2, 8, 1, 1, 0},
		{0, 8, 1, 0, 0}, {0, 8, 1, 0x80000000, 0},
	} {
		if _, err := c.Convert(0); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if _, err := (IntegerConversion{0, 8, 1, 1, 0}).Convert(256); err == nil {
		t.Fatal("accepted out-of-width value")
	}
}
