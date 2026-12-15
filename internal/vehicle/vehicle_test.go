package vehicle

import "testing"

func TestCheckDigit(t *testing.T) {
	for _, vin := range []string{"1M8GDM9AXKP042788", "11111111111111111", "3TMCZ5AN6LM000001"} {
		if got := checkDigit(vin); got != vin[8] {
			t.Errorf("%s: check digit %c, want %c", vin, got, vin[8])
		}
	}
}

func TestModelYear(t *testing.T) {
	for vin, want := range map[string]int{
		"3TMCZ5AN6LM000001": 2020, // position 7 is a letter: 2010–2039
		"1M8GDM9AXKP042788": 1989, // position 7 is a digit: 1980–2009
		"5TFAZ5CN0KX000001": 2019,
		"JTEBU5JR0A5000001": 2010, // A in position 10, letter at position 7
		"1M8GDM9A0A0000001": 1980, // A in position 10, digit at position 7
		"bad":               0,
		"3TMCZ5AN6IM000001": 0, // I is not a VIN character
	} {
		if got := ModelYear(vin); got != want {
			t.Errorf("%s: year %d, want %d", vin, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	info := Decode("3tmcz5an6lm000001", "89663-04B82")
	want := Info{VIN: "3TMCZ5AN6LM000001", Valid: true, CheckDigit: true, Year: 2020, Make: "Toyota", Model: "Tacoma",
		Generation: "third generation (2016–2023)", Country: "Mexico", Image: "tacoma-2020-2023"}
	if info != want {
		t.Fatalf("got %+v\nwant %+v", info, want)
	}
	if got := Decode("5TFAZ5CN0KX000001", "8966304B3100"); got.Year != 2019 || got.Image != "tacoma-2016-2019" || got.Country != "United States" {
		t.Fatalf("2019 Texas-built Tacoma: %+v", got)
	}
	// A wrong check digit is reported; the rest still decodes.
	if got := Decode("3TMCZ5AN0LM000001", "89663-04B82"); got.Valid || got.Year != 2020 {
		t.Fatalf("bad check digit: %+v", got)
	}
	// A blank VIN (an unprogrammed spare ECM) still names the model from the calibration.
	if got := Decode("", "89663-04B82"); got.VIN != "" || got.Model != "Tacoma" || got.Make != "Toyota" || got.Image != "" || !got.Known() {
		t.Fatalf("blank VIN: %+v", got)
	}
	// Another make's VIN, with no Toyota calibration, gives only the country.
	if got := Decode("1M8GDM9AXKP042788", ""); got.Make != "" || got.Model != "" || got.Country != "United States" || got.Year != 1989 {
		t.Fatalf("non-Toyota: %+v", got)
	}
	if got := Decode("SIMULATEDECU00001", "nonsense"); got.Known() {
		t.Fatalf("garbage decoded: %+v", got)
	}
}

// The candidate vehicles' model codes are unverified, so the VIN's make must agree.
func TestDecodeCandidateVehicles(t *testing.T) {
	for _, tc := range []struct {
		vin, calibration, model, image string
	}{
		{"JTJBZMCA0L2000001", "89663-48A10", "RX", "rx-2020-2022"}, // Lexus VIN, RX code
		{"5TDDZRFH0KS000001", "89663-0E123", "Highlander", "highlander-2017-2019"},
		{"58ABZ1B10KU000001", "89663-33A00", "ES", "es-2019-2021"},
		{"SB1ZS3JE0GE000001", "89663-02A00", "Auris", "auris-2015-2018"}, // UK-built, shared Corolla code
		{"3TMCZ5AN6LM000001", "89663-48A10", "", ""},                     // a Toyota VIN with a Lexus code
	} {
		got := Decode(tc.vin, tc.calibration)
		if got.Model != tc.model || got.Image != tc.image {
			t.Errorf("%s + %s: model %q image %q, want %q %q", tc.vin, tc.calibration, got.Model, got.Image, tc.model, tc.image)
		}
	}
	if len(Images()) != 26 {
		t.Fatalf("%d pictures named, want 26: %v", len(Images()), Images())
	}
}
