package tune

import (
	"reflect"
	"strings"
	"testing"
)

func demoImage() []byte {
	image := make([]byte, 0x80000)
	map2D(image, 0x20002, 0, []int{-48, -32, -16, 0, 8, 16, 32, 48, 64, 96, 128}, []int{0, 1180, 2359}, func(r, c int) int {
		return 100 + r*10 + c
	})
	map2D(image, 0x20202, 0, points(16, 512), points(12, 512), func(r, c int) int {
		return 1000 + r*100 + c
	})
	map3D(image, 0x20800, 0, points(8, 256), points(6, 384), []int{0, 4096}, func(k, r, c int) int {
		return 1000 + k*100 + r*10 + c
	})
	return image
}

func index(count int) Axis {
	labels := make([]float64, count)
	for i := range labels {
		labels[i] = float64(i)
	}
	return Axis{Count: count, Labels: labels, Format: Format{Bits: 16, Signed: true, Scale: 1}}
}

// The demo maps plus what a user can map: a byte table with stored and fixed
// axes, a scaled value and a flag.
func demoDefinition() Definition {
	maps := Scan(demoImage())
	maps[1].Name, maps[1].Origin, maps[1].Category = "Hill", OriginUser, "Demo"
	labels := index(3)
	labels.Labels, labels.Digits, labels.Unit = []float64{0.5, 1, 2.25}, 2, "bar"
	maps = append(maps,
		Map{ID: "u1", Kind: KindTable, Origin: OriginUser, Address: 0x30000, Name: "Bytes", Note: "A user's table", Category: "Demo",
			X:    Axis{Offset: 0x30100, Stride: 1, Count: 4, Format: Format{Bits: 8, Scale: 40, Digits: 0, Unit: "rpm", Name: "Engine speed"}},
			Y:    labels,
			Data: Cells{Offset: 0x30000, ColStride: 1, RowStride: 8, Format: Format{Bits: 8, Scale: 0.75, Add: -48, Digits: 2, Unit: "°", Name: "Advance"}}},
		Map{ID: "u2", Kind: KindValue, Origin: OriginUser, Address: 0x30200, Name: "Limiter", X: index(1), Y: index(1),
			Data: Cells{Offset: 0x30200, ColStride: 4, RowStride: 4, Format: Format{Bits: 32, Big: true, Scale: 0.25, Add: 100, Digits: 1, Unit: "rpm"}}},
		Map{ID: "u3", Kind: KindFlag, Origin: OriginUser, Address: 0x30210, Name: "Enable", Mask: 0x40, X: index(1), Y: index(1),
			Data: Cells{Offset: 0x30210, ColStride: 1, RowStride: 1, Format: Format{Bits: 8, Scale: 1}}},
	)
	return Definition{Title: "Demo", Description: "A test", Size: 0x80000, Maps: maps}
}

// layout is what must survive an XDF: where the numbers are and how they read.
func layout(m Map) Map {
	m.ID, m.Origin, m.Address, m.End, m.Confidence = "", "", 0, 0, ""
	return m
}

func TestXDFRoundTrip(t *testing.T) {
	want := demoDefinition()
	file, err := want.XDF()
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		`<XDFFORMAT version="1.60">`, `<deftitle>Demo</deftitle>`, `<BASEOFFSET offset="0" subtract="0"></BASEOFFSET>`,
		`size="0x80000"`,
		// The first table has 11 breakpoints, then three rows of a key and 11 values.
		`mmedtypeflags="0x03" mmedaddress="0x20008" mmedelementsizebits="16" mmedcolcount="11" mmedmajorstridebits="0" mmedminorstridebits="0"`,
		`mmedtypeflags="0x03" mmedaddress="0x2001E" mmedelementsizebits="16" mmedcolcount="3" mmedmajorstridebits="192" mmedminorstridebits="0"`,
		`mmedtypeflags="0x03" mmedaddress="0x20020" mmedelementsizebits="16" mmedrowcount="3" mmedcolcount="11" mmedmajorstridebits="0" mmedminorstridebits="32"`,
		`<MATH equation="X*0.75-48">`, `<MATH equation="X*0.25+100">`,
		`<LABEL index="2" value="2.25"></LABEL>`, `<mask>0x40</mask>`, `(plane 2 of 2)`,
	} {
		if !strings.Contains(string(file), text) {
			t.Errorf("the XDF lacks %s", text)
		}
	}

	got, err := ParseXDF(file)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != want.Title || got.Description != want.Description || got.Size != want.Size || len(got.Warnings) != 0 {
		t.Fatalf("header = %+v", got)
	}
	// The map with two planes comes back as two tables; tables precede values and flags.
	if len(got.Maps) != len(want.Maps)+1 {
		t.Fatalf("%d items came back from %d", len(got.Maps), len(want.Maps))
	}
	back := map[string]Map{}
	for i, m := range got.Maps {
		if m.Origin != OriginXDF || m.ID == "" || m.Address != m.Data.Offset || m.check() != nil {
			t.Errorf("item %d = %+v", i, m)
		}
		back[m.Name] = m
	}
	for _, m := range want.Maps {
		if m.Z != nil {
			for plane := range 2 {
				p, ok := back[m.Name+[]string{" (plane 1 of 2)", " (plane 2 of 2)"}[plane]]
				if !ok || p.Data.Offset != m.Data.Offset+plane*m.Data.PlaneStride || p.Data.RowStride != m.Data.RowStride || p.X.Offset != m.X.Offset || p.Y.Offset != m.Y.Offset || p.Z != nil {
					t.Errorf("plane %d = %+v", plane, p)
				}
			}
			continue
		}
		want, got := layout(m), layout(back[m.Name])
		if m.Origin == OriginScan {
			want.Category = "Found in the image"
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s\n got %+v\nwant %+v", m.Name, got, want)
		}
	}
}

func TestXDFRefusesWhatItCannotWrite(t *testing.T) {
	for name, change := range map[string]func(*Map){
		"an unknown kind":  func(m *Map) { m.Kind = "curve" },
		"24-bit numbers":   func(m *Map) { m.Data.Bits = 24 },
		"no columns":       func(m *Map) { m.X.Count = 0 },
		"a zero stride":    func(m *Map) { m.Y.Stride = 0 },
		"too few labels":   func(m *Map) { m.X.Labels = []float64{1} },
		"a flag of a grid": func(m *Map) { m.Kind, m.Mask = KindFlag, 1 },
	} {
		d := demoDefinition()
		change(&d.Maps[0])
		if _, err := d.XDF(); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

// A file as TunerPro users write them: a base offset, a column-major table,
// fixed labels, an equation that is not linear, Latin-1 text, and items this
// editor cannot show.
func TestParseForeignXDF(t *testing.T) {
	file := "<!-- Written by TunerPro RT -->\n" + `<XDFFORMAT version="1.50">
  <XDFHEADER>
    <flags>0x1</flags>
    <deftitle>Foreign</deftitle>
    <baseoffset>4096</baseoffset>
    <DEFAULTS datasizeinbits="8" sigdigits="2" outputtype="1" signed="0" lsbfirst="0" float="0" />
    <REGION type="0xFFFFFFFF" startaddress="0x0" size="0x10000" regionflags="0x0" name="Binary File" desc="" />
    <CATEGORY index="0x0" name="Fuel" />
    <CATEGORY index="0x3" name="Spark" />
  </XDFHEADER>
  <XDFTABLE uniqueid="0x1" flags="0x0">
    <title>Spark advance</title>
    <description>Degrees</description>
    <CATEGORYMEM index="0" category="4" />
    <XDFAXIS id="x" uniqueid="0x0">
      <EMBEDDEDDATA mmedaddress="0x100" mmedelementsizebits="8" mmedcolcount="3" mmedmajorstridebits="0" mmedminorstridebits="0" />
      <units>RPM</units>
      <indexcount>3</indexcount>
      <decimalpl>0</decimalpl>
      <MATH equation="X * 25"><VAR id="X" /></MATH>
    </XDFAXIS>
    <XDFAXIS id="y" uniqueid="0x0">
      <EMBEDDEDDATA mmedelementsizebits="16" mmedmajorstridebits="-32" mmedminorstridebits="0" />
      <units>Load (kPa)</units>
      <indexcount>2</indexcount>
      <LABEL index="0" value="40.00" />
      <LABEL index="1" value="idle" />
      <MATH equation="X"><VAR id="X" /></MATH>
    </XDFAXIS>
    <XDFAXIS id="z">
      <EMBEDDEDDATA mmedtypeflags="0x04" mmedaddress="0x110" mmedelementsizebits="16" mmedrowcount="2" mmedcolcount="3" mmedmajorstridebits="0" mmedminorstridebits="0" />
      <units>` + "\xb0" + `BTDC</units>
      <decimalpl>1</decimalpl>
      <MATH equation="(X-128)/2"><VAR id="X" /></MATH>
    </XDFAXIS>
  </XDFTABLE>
  <XDFTABLE uniqueid="0x2" flags="0x0">
    <title>Lambda</title>
    <XDFAXIS id="x"><indexcount>4</indexcount></XDFAXIS>
    <XDFAXIS id="y"><indexcount>1</indexcount></XDFAXIS>
    <XDFAXIS id="z">
      <EMBEDDEDDATA mmedtypeflags="0x02" mmedaddress="0x200" mmedelementsizebits="16" mmedrowcount="1" mmedcolcount="4" mmedmajorstridebits="0" mmedminorstridebits="32" />
      <MATH equation="14.7/X"><VAR id="X" /></MATH>
    </XDFAXIS>
  </XDFTABLE>
  <XDFTABLE uniqueid="0x3" flags="0x0">
    <title>Floats</title>
    <XDFAXIS id="z"><EMBEDDEDDATA mmedtypeflags="0x10000" mmedaddress="0x300" mmedelementsizebits="32" mmedrowcount="1" mmedcolcount="2" /></XDFAXIS>
  </XDFTABLE>
  <XDFTABLE uniqueid="0x4" flags="0x0">
    <title>Nowhere</title>
    <XDFAXIS id="z"><EMBEDDEDDATA mmedelementsizebits="8" mmedrowcount="1" mmedcolcount="2" /></XDFAXIS>
  </XDFTABLE>
  <XDFCONSTANT uniqueid="0x5" flags="0x0">
    <title>Rev limit</title>
    <CATEGORYMEM index="0" category="1" />
    <EMBEDDEDDATA mmedtypeflags="0x01" mmedaddress="0x400" mmedelementsizebits="16" mmedmajorstridebits="0" mmedminorstridebits="0" />
    <units>RPM</units>
    <decimalpl>0</decimalpl>
    <MATH equation="X*0.25+500"><VAR id="X" /></MATH>
  </XDFCONSTANT>
  <XDFFLAG uniqueid="0x6" flags="0x0">
    <title>Closed loop</title>
    <EMBEDDEDDATA mmedaddress="0x402" mmedelementsizebits="8" mmedmajorstridebits="0" mmedminorstridebits="0" />
    <mask>0x08</mask>
  </XDFFLAG>
  <XDFFLAG uniqueid="0x7" flags="0x0">
    <title>No mask</title>
    <EMBEDDEDDATA mmedaddress="0x403" mmedelementsizebits="8" />
  </XDFFLAG>
</XDFFORMAT>`
	d, err := ParseXDF([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Foreign" || d.Size != 0x10000 || len(d.Maps) != 5 {
		t.Fatalf("definition = %+v", d)
	}
	spark, lambda, floats, limit, loop := d.Maps[0], d.Maps[1], d.Maps[2], d.Maps[3], d.Maps[4]
	if !floats.Data.Float || !floats.Data.Big || floats.Data.Bits != 32 {
		t.Fatalf("float format = %+v", floats.Data.Format)
	}

	// Addresses carry the base offset; column-major data strides rows by one
	// element and columns by a column.
	if spark.Name != "Spark advance" || spark.Note != "Degrees" || spark.Category != "Spark" || spark.Kind != KindTable ||
		spark.Data.Offset != 0x1110 || spark.Data.RowStride != 2 || spark.Data.ColStride != 4 || spark.Data.Signed || !spark.Data.Big ||
		spark.Data.Scale != 0.5 || spark.Data.Add != -64 || spark.Data.Digits != 1 || spark.Data.Unit != "°BTDC" || spark.Data.Math != "" {
		t.Errorf("spark = %+v", spark)
	}
	if spark.X.Offset != 0x1100 || spark.X.Stride != 1 || spark.X.Count != 3 || spark.X.Bits != 8 || spark.X.Scale != 25 || spark.X.Unit != "RPM" || spark.X.Labels != nil {
		t.Errorf("spark X = %+v", spark.X)
	}
	// A label that is text falls back to its index.
	if !reflect.DeepEqual(spark.Y.Labels, []float64{40, 1}) || spark.Y.Name != "Load" || spark.Y.Unit != "kPa" || spark.Y.Count != 2 {
		t.Errorf("spark Y = %+v", spark.Y)
	}
	// An equation that is not linear is kept and the values read raw.
	if lambda.Data.Math != "14.7/X" || lambda.Data.Scale != 1 || lambda.Data.ColStride != 2 || lambda.Data.RowStride != 10 || lambda.Data.Big ||
		!reflect.DeepEqual(lambda.X.Labels, []float64{0, 1, 2, 3}) || lambda.Y.Count != 1 {
		t.Errorf("lambda = %+v", lambda)
	}
	if limit.Kind != KindValue || limit.Category != "Fuel" || limit.Data.Offset != 0x1400 || !limit.Data.Signed || limit.Data.Scale != 0.25 || limit.Data.Add != 500 || limit.Data.Unit != "RPM" {
		t.Errorf("limit = %+v", limit)
	}
	if loop.Kind != KindFlag || loop.Mask != 8 || loop.Data.Offset != 0x1402 || loop.Data.Bits != 8 || loop.X.Count != 1 {
		t.Errorf("loop = %+v", loop)
	}
	notes := strings.Join(d.Warnings, "\n")
	for _, text := range []string{`Lambda: the equation "14.7/X"`, "Nowhere left out: it has no values in the image", "No mask left out: it has no bit mask"} {
		if !strings.Contains(notes, text) {
			t.Errorf("no warning %q in:\n%s", text, notes)
		}
	}
	// What was kept writes back out, with the equation it could not read.
	again, err := Definition{Maps: d.Maps}.XDF()
	if err != nil || !strings.Contains(string(again), `<MATH equation="14.7/X">`) || !strings.Contains(string(again), `mmedtypeflags="0x04" mmedaddress="0x1110"`) || !strings.Contains(string(again), `mmedtypeflags="0x10000" mmedaddress="0x1300"`) {
		t.Fatalf("rewrite: %v\n%s", err, again)
	}

	for _, junk := range []string{"", "not xml", "<html></html>"} {
		if d, err := ParseXDF([]byte(junk)); err == nil {
			t.Errorf("%q parsed as %+v", junk, d)
		}
	}
}

func TestLinear(t *testing.T) {
	for equation, want := range map[string][2]float64{
		"":                  {1, 0},
		"X":                 {1, 0},
		"x*0.625":           {0.625, 0},
		"X * 0.75 - 48":     {0.75, -48},
		"(X-128)/1.28":      {1 / 1.28, -100},
		"-X+255":            {-1, 255},
		"X/4+X/4":           {0.5, 0},
		"0.1e1*X":           {1, 0},
		"(X*9)/5+32":        {1.8, 32},
		"X*.05":             {0.05, 0},
		"(  X  ) * 100/255": {100.0 / 255, 0},
	} {
		scale, add, ok := linear(equation)
		if !ok || scale-want[0] > 1e-12 || want[0]-scale > 1e-12 || add-want[1] > 1e-9 || want[1]-add > 1e-9 {
			t.Errorf("%q = %v, %v, %v", equation, scale, add, ok)
		}
	}
	for _, equation := range []string{"14.7/X", "X*X", "X*Y", "ROUND(X)", "5", "X*0", "X^2", "IF(X>3,1,0)", "X*(", "CELL(0;0)"} {
		if scale, add, ok := linear(equation); ok {
			t.Errorf("%q read as %v, %v", equation, scale, add)
		}
	}
}

func TestXDFColumnStrideAndOmissions(t *testing.T) {
	m := demoDefinition().Maps[0]
	m.X, m.Y = index(3), index(2)
	m.Data.RowStride, m.Data.ColStride = 4, 10
	bad := m
	bad.Name = "Negative stride"
	bad.Data.RowStride = -4
	file, err := (Definition{Maps: []Map{m, bad}}).XDF()
	if err != nil {
		t.Fatal(err)
	}
	text := string(file)
	for _, want := range []string{`mmedtypeflags="0x07"`, `mmedmajorstridebits="32" mmedminorstridebits="48"`, "Negative stride left out"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in XDF", want)
		}
	}
	got, err := ParseXDF(file)
	if err != nil || len(got.Maps) != 1 || got.Maps[0].Data.RowStride != 4 || got.Maps[0].Data.ColStride != 10 {
		t.Fatalf("column layout: %+v, %v", got, err)
	}
	negative := strings.Replace(text, `mmedmajorstridebits="32" mmedminorstridebits="48"`, `mmedmajorstridebits="-32" mmedminorstridebits="48"`, 1)
	got, err = ParseXDF([]byte(negative))
	if err != nil || len(got.Maps) != 0 || len(got.Warnings) != 1 {
		t.Fatalf("negative stride: %+v, %v", got, err)
	}
}
