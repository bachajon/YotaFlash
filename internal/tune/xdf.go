package tune

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"math/bits"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Definition is a set of maps for one image: what an XDF file carries.
type Definition struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Size        int    `json:"size,omitempty"` // of the image, for the XDF's region
	Maps        []Map  `json:"maps"`
	// Warnings lists what ParseXDF could not carry over.
	Warnings []string `json:"warnings,omitempty"`
}

// An XDF is TunerPro's XML definition format. The structs below hold the
// subset YotaFlash writes and reads: tables, constants and flags stored in the
// image, with a linear conversion. Numbers are text, hex (0x…) or decimal.
type xdfFile struct {
	XMLName   xml.Name      `xml:"XDFFORMAT"`
	Version   string        `xml:"version,attr"`
	Header    xdfHeader     `xml:"XDFHEADER"`
	Tables    []xdfTable    `xml:"XDFTABLE"`
	Constants []xdfConstant `xml:"XDFCONSTANT"`
	Flags     []xdfFlag     `xml:"XDFFLAG"`
}

type xdfHeader struct {
	Flags       string        `xml:"flags"`
	Title       string        `xml:"deftitle"`
	Description string        `xml:"description"`
	Author      string        `xml:"author"`
	BaseOld     string        `xml:"baseoffset,omitempty"` // files before 1.60
	Base        *xdfBase      `xml:"BASEOFFSET"`
	Defaults    *xdfDefaults  `xml:"DEFAULTS"`
	Region      *xdfRegion    `xml:"REGION"`
	Categories  []xdfCategory `xml:"CATEGORY"`
}

type xdfBase struct {
	Offset   string `xml:"offset,attr"`
	Subtract string `xml:"subtract,attr"`
}

type xdfDefaults struct {
	Bits       string `xml:"datasizeinbits,attr"`
	SigDigits  string `xml:"sigdigits,attr"`
	OutputType string `xml:"outputtype,attr"`
	Signed     string `xml:"signed,attr"`
	LSBFirst   string `xml:"lsbfirst,attr"`
	Float      string `xml:"float,attr"`
}

type xdfRegion struct {
	Type  string `xml:"type,attr"`
	Start string `xml:"startaddress,attr"`
	Size  string `xml:"size,attr"`
	Flags string `xml:"regionflags,attr"`
	Name  string `xml:"name,attr"`
	Desc  string `xml:"desc,attr"`
}

type xdfCategory struct {
	Index string `xml:"index,attr"`
	Name  string `xml:"name,attr"`
}

// xdfMember puts an item in a category: Category is the CATEGORY index plus one.
type xdfMember struct {
	Index    string `xml:"index,attr"`
	Category string `xml:"category,attr"`
}

type xdfData struct {
	TypeFlags string `xml:"mmedtypeflags,attr,omitempty"`
	Address   string `xml:"mmedaddress,attr,omitempty"`
	Bits      string `xml:"mmedelementsizebits,attr"`
	Rows      string `xml:"mmedrowcount,attr,omitempty"`
	Cols      string `xml:"mmedcolcount,attr,omitempty"`
	Major     string `xml:"mmedmajorstridebits,attr"`
	Minor     string `xml:"mmedminorstridebits,attr"`
}

type xdfMath struct {
	Equation string   `xml:"equation,attr"`
	Vars     []xdfVar `xml:"VAR"`
}

type xdfVar struct {
	ID   string `xml:"id,attr"`
	Type string `xml:"type,attr,omitempty"`
}

type xdfLabel struct {
	Index string `xml:"index,attr"`
	Value string `xml:"value,attr"`
}

type xdfEmbed struct {
	Type string `xml:"type,attr"`
}

type xdfLink struct {
	Index string `xml:"index,attr"`
}

type xdfAxis struct {
	ID         string     `xml:"id,attr"`
	UniqueID   string     `xml:"uniqueid,attr,omitempty"`
	Data       *xdfData   `xml:"EMBEDDEDDATA"`
	Units      string     `xml:"units,omitempty"`
	Count      string     `xml:"indexcount,omitempty"`
	Decimals   string     `xml:"decimalpl,omitempty"`
	OutputType string     `xml:"outputtype,omitempty"`
	Embed      *xdfEmbed  `xml:"embedinfo"`
	DataType   string     `xml:"datatype,omitempty"`
	UnitType   string     `xml:"unittype,omitempty"`
	Link       *xdfLink   `xml:"DALINK"`
	Labels     []xdfLabel `xml:"LABEL"`
	Math       *xdfMath   `xml:"MATH"`
}

type xdfTable struct {
	UniqueID    string      `xml:"uniqueid,attr"`
	Flags       string      `xml:"flags,attr"`
	Title       string      `xml:"title"`
	Description string      `xml:"description,omitempty"`
	Members     []xdfMember `xml:"CATEGORYMEM"`
	Axes        []xdfAxis   `xml:"XDFAXIS"`
}

type xdfConstant struct {
	UniqueID    string      `xml:"uniqueid,attr"`
	Flags       string      `xml:"flags,attr,omitempty"`
	Title       string      `xml:"title"`
	Description string      `xml:"description,omitempty"`
	Members     []xdfMember `xml:"CATEGORYMEM"`
	Data        *xdfData    `xml:"EMBEDDEDDATA"`
	Units       string      `xml:"units,omitempty"`
	Decimals    string      `xml:"decimalpl,omitempty"`
	DataType    string      `xml:"datatype,omitempty"`
	UnitType    string      `xml:"unittype,omitempty"`
	Link        *xdfLink    `xml:"DALINK"`
	Math        *xdfMath    `xml:"MATH"`
}

type xdfFlag struct {
	UniqueID    string      `xml:"uniqueid,attr"`
	Flags       string      `xml:"flags,attr,omitempty"`
	Title       string      `xml:"title"`
	Description string      `xml:"description,omitempty"`
	Members     []xdfMember `xml:"CATEGORYMEM"`
	Data        *xdfData    `xml:"EMBEDDEDDATA"`
	Mask        string      `xml:"mask"`
}

// EMBEDDEDDATA type flags.
const (
	xdfSigned      = 0x01
	xdfLSBFirst    = 0x02
	xdfColumnMajor = 0x04
	xdfFloat       = 0x10000
)

func hex(n int) string { return fmt.Sprintf("0x%X", n) }

// xdfAuthor marks the files YotaFlash writes.
const xdfAuthor = "YotaFlash"

// A table's output shift goes into its XDF equation as TunerPro computes it,
// X becoming (X/2^shift), so TunerPro shows the lookup's output; the Tacoma
// XDF generator writes shifts the same way. ParseXDF reads it back as a shift
// only from YotaFlash's own files: elsewhere (X/8) is a scale like any other.
var (
	xdfVariable   = regexp.MustCompile(`\b[Xx]\b`)
	xdfShiftGroup = regexp.MustCompile(`\(X/(\d+)\)`)
)

// shifted folds a table's output shift into its equation.
func shifted(math *xdfMath, shift int) *xdfMath {
	if shift > 0 {
		math.Equation = xdfVariable.ReplaceAllString(math.Equation, fmt.Sprintf("(X/%d)", 1<<shift))
	}
	return math
}

// unshifted takes the output shift back out of a table equation that
// shifted wrote: one (X/2^shift) group, and a scale and offset around it.
func unshifted(equation string) (string, int) {
	groups := xdfShiftGroup.FindAllStringSubmatch(equation, -1)
	if len(groups) != 1 {
		return equation, 0
	}
	n, err := strconv.Atoi(groups[0][1])
	if err != nil || n < 2 || n > 1<<maxShift || n&(n-1) != 0 {
		return equation, 0
	}
	rest := strings.Replace(equation, groups[0][0], "X", 1)
	if _, _, ok := linear(rest); !ok {
		return equation, 0
	}
	return rest, bits.TrailingZeros(uint(n))
}

// ---- writing --------------------------------------------------------------------

// check rejects an item the writer or the editor cannot lay out.
func (m Map) check() error {
	format := func(f Format) bool { return f.Bits == 32 || !f.Float && (f.Bits == 8 || f.Bits == 16) }
	axis := func(a Axis) bool {
		return a.Count >= 1 && a.Count <= 4096 && (a.Labels != nil && len(a.Labels) == a.Count || a.Labels == nil && format(a.Format) && a.Offset >= 0 && a.Stride > 0)
	}
	switch {
	case m.Kind != KindTable && m.Kind != KindValue && m.Kind != KindFlag:
		return fmt.Errorf("%q has unknown kind %q", m.Name, m.Kind)
	case !format(m.Data.Format) || m.Data.Offset < 0 || !axis(m.X) || !axis(m.Y) || m.Z != nil && !axis(*m.Z):
		return fmt.Errorf("%q has a layout that cannot be written", m.Name)
	case m.Kind != KindTable && (m.X.Count != 1 || m.Y.Count != 1 || m.Z != nil):
		return fmt.Errorf("%q is a single %s but has %d×%d cells", m.Name, m.Kind, m.X.Count, m.Y.Count)
	case m.Kind == KindFlag && m.Data.Float:
		return fmt.Errorf("flag %q requires integer storage", m.Name)
	case m.Kind == KindFlag && m.Mask == 0:
		return fmt.Errorf("flag %q has no bit mask", m.Name)
	case m.Shift < 0 || m.Shift > maxShift || m.Shift != 0 && m.Kind != KindTable:
		return fmt.Errorf("%q has an output shift of %d", m.Name, m.Shift)
	}
	return nil
}

func typeFlags(f Format) string {
	flags := 0
	if f.Float {
		flags |= xdfFloat
	}
	if f.Signed {
		flags |= xdfSigned
	}
	if !f.Big {
		flags |= xdfLSBFirst
	}
	return fmt.Sprintf("0x%02X", flags)
}

// stride is an XDF stride in bits: 0 when the elements are packed.
func stride(bytes, packed int) string {
	if bytes == packed {
		return "0"
	}
	return strconv.Itoa(8 * bytes)
}

func number(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// equation is raw*Scale+Add in XDF's notation, or the equation the XDF came with.
func equation(f Format) *xdfMath {
	eq := f.Math
	if eq == "" {
		eq = "X"
		if f.Scale != 1 {
			eq += "*" + number(f.Scale)
		}
		if f.Add > 0 {
			eq += "+" + number(f.Add)
		} else if f.Add < 0 {
			eq += number(f.Add)
		}
	}
	return &xdfMath{Equation: eq, Vars: []xdfVar{{ID: "X"}}}
}

// units joins a name and a unit the way splitUnits takes them apart.
func units(f Format) string {
	if f.Name != "" && f.Unit != "" {
		return f.Name + " (" + f.Unit + ")"
	}
	return f.Name + f.Unit
}

func (a Axis) xdf(id string) xdfAxis {
	out := xdfAxis{ID: id, UniqueID: "0x0", Units: units(a.Format), Count: strconv.Itoa(a.Count), Decimals: strconv.Itoa(a.Digits),
		DataType: "0", UnitType: "0", Link: &xdfLink{Index: "0"}}
	if a.Labels != nil {
		out.Data = &xdfData{Bits: "16", Major: "0", Minor: "0"}
		for i, v := range a.Labels {
			out.Labels = append(out.Labels, xdfLabel{Index: strconv.Itoa(i), Value: strconv.FormatFloat(v, 'f', max(a.Digits, 2), 64)})
		}
		out.Math = &xdfMath{Equation: "X", Vars: []xdfVar{{ID: "X"}}}
		return out
	}
	size := a.Bits / 8
	out.Data = &xdfData{TypeFlags: typeFlags(a.Format), Address: hex(a.Offset), Bits: strconv.Itoa(a.Bits), Major: "0", Minor: "0"}
	out.Embed = &xdfEmbed{Type: "1"}
	out.Data.Cols, out.Data.Major = strconv.Itoa(a.Count), stride(a.Stride, size)
	out.Math = equation(a.Format)
	return out
}

// cells is one plane of a map's values as an XDF data block.
func (m Map) cells(plane int) *xdfData {
	d, size := m.Data, m.Data.Bits/8
	out := &xdfData{Address: hex(d.Offset + plane*d.PlaneStride), Bits: strconv.Itoa(d.Bits),
		Rows: strconv.Itoa(m.Y.Count), Cols: strconv.Itoa(m.X.Count)}
	flags := 0
	if d.Float {
		flags |= xdfFloat
	}
	if d.Signed {
		flags |= xdfSigned
	}
	if !d.Big {
		flags |= xdfLSBFirst
	}
	major, minor, column := m.xdfStrides()
	if column {
		flags |= xdfColumnMajor
	}
	out.Major, out.Minor = stride(major, size), stride(minor, size)
	out.TypeFlags = fmt.Sprintf("0x%02X", flags)
	return out
}

func (m Map) xdfStrides() (major, minor int, column bool) {
	d := m.Data
	minor = d.RowStride - (m.X.Count-1)*d.ColStride
	columnMinor := d.ColStride - (m.Y.Count-1)*d.RowStride
	if columnMinor > 0 && (minor <= 0 || m.Y.Count > 1 && d.ColStride > d.RowStride) {
		return d.RowStride, columnMinor, true
	}
	return d.ColStride, minor, false
}

// XDF writes the definition as a TunerPro XDF. A map with planes becomes one
// table per plane, since an XDF table has two dimensions.
func (d Definition) XDF() ([]byte, error) {
	f := xdfFile{Version: "1.60", Header: xdfHeader{
		Flags: "0x1", Title: d.Title, Description: d.Description, Author: xdfAuthor,
		Base:     &xdfBase{Offset: "0", Subtract: "0"},
		Defaults: &xdfDefaults{Bits: "16", SigDigits: "2", OutputType: "1", Signed: "1", LSBFirst: "1", Float: "0"},
	}}
	if d.Size > 0 {
		f.Header.Region = &xdfRegion{Type: "0xFFFFFFFF", Start: "0x0", Size: hex(d.Size), Flags: "0x0",
			Name: "Binary File", Desc: "This region describes the bin file edited by this XDF"}
	}
	categories := map[string]int{}
	member := func(m Map) []xdfMember {
		name := m.Category
		if name == "" && m.Origin == OriginScan {
			name = "Found in the image"
		}
		if name == "" {
			return nil
		}
		index, ok := categories[name]
		if !ok {
			index = len(categories)
			categories[name] = index
			f.Header.Categories = append(f.Header.Categories, xdfCategory{Index: hex(index), Name: name})
		}
		return []xdfMember{{Index: "0", Category: strconv.Itoa(index + 1)}}
	}
	id := 0
	next := func() string {
		id++
		return hex(id)
	}
	for _, m := range d.Maps {
		major, minor, _ := m.xdfStrides()
		if m.Data.RowStride < 0 || m.Data.ColStride < 0 || m.Data.PlaneStride < 0 ||
			m.X.Stride < 0 || m.Y.Stride < 0 || m.Z != nil && m.Z.Stride < 0 ||
			m.Kind == KindTable && (major <= 0 || minor <= 0) {
			f.Header.Description += fmt.Sprintf("\n%s left out: unsupported XDF stride layout", m.Name)
			continue
		}
		if err := m.check(); err != nil {
			return nil, err
		}
		switch m.Kind {
		case KindValue:
			f.Constants = append(f.Constants, xdfConstant{UniqueID: next(), Flags: "0x0", Title: m.Name, Description: m.Note, Members: member(m),
				Data:  &xdfData{TypeFlags: typeFlags(m.Data.Format), Address: hex(m.Data.Offset), Bits: strconv.Itoa(m.Data.Bits), Major: "0", Minor: "0"},
				Units: units(m.Data.Format), Decimals: strconv.Itoa(m.Data.Digits), DataType: "0", UnitType: "0", Link: &xdfLink{Index: "0"},
				Math: equation(m.Data.Format)})
		case KindFlag:
			flags := m.Data.Format
			flags.Signed = false
			f.Flags = append(f.Flags, xdfFlag{UniqueID: next(), Flags: "0x0", Title: m.Name, Description: m.Note, Members: member(m),
				Data: &xdfData{TypeFlags: typeFlags(flags), Address: hex(m.Data.Offset), Bits: strconv.Itoa(m.Data.Bits), Major: "0", Minor: "0"},
				Mask: fmt.Sprintf("0x%02X", m.Mask)})
		default:
			planes := 1
			if m.Z != nil {
				planes = m.Z.Count
			}
			for plane := range planes {
				title := m.Name
				if planes > 1 {
					title = fmt.Sprintf("%s (plane %d of %d)", m.Name, plane+1, planes)
				}
				z := xdfAxis{ID: "z", Data: m.cells(plane), Units: units(m.Data.Format), Decimals: strconv.Itoa(m.Data.Digits),
					OutputType: "1", Math: shifted(equation(m.Data.Format), m.Shift)}
				f.Tables = append(f.Tables, xdfTable{UniqueID: next(), Flags: "0x0", Title: title, Description: m.Note, Members: member(m),
					Axes: []xdfAxis{m.X.xdf("x"), m.Y.xdf("y"), z}})
			}
		}
	}
	body, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte("<!-- Written by YotaFlash -->\n"), append(body, '\n')...), nil
}

// ---- reading --------------------------------------------------------------------

func integer(text string) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 0, 64)
	return int(n), err == nil && n >= math.MinInt32 && n <= math.MaxUint32
}

func integerOr(text string, fallback int) int {
	if n, ok := integer(text); ok {
		return n
	}
	return fallback
}

// linear reads an XDF equation of X as scale and offset. ok is false for
// anything else: another variable, a function, or a curve such as 14.7/X.
func linear(equation string) (scale, add float64, ok bool) {
	equation = strings.TrimSpace(equation)
	if equation == "" {
		return 1, 0, true
	}
	expr, err := parser.ParseExpr(equation)
	if err != nil {
		return 1, 0, false
	}
	var eval func(e ast.Expr, x float64) float64
	eval = func(e ast.Expr, x float64) float64 {
		switch e := e.(type) {
		case *ast.ParenExpr:
			return eval(e.X, x)
		case *ast.BasicLit:
			if e.Kind == token.INT || e.Kind == token.FLOAT {
				if v, err := strconv.ParseFloat(e.Value, 64); err == nil {
					return v
				}
			}
		case *ast.Ident:
			if strings.EqualFold(e.Name, "x") {
				return x
			}
		case *ast.UnaryExpr:
			switch e.Op {
			case token.SUB:
				return -eval(e.X, x)
			case token.ADD:
				return eval(e.X, x)
			}
		case *ast.BinaryExpr:
			a, b := eval(e.X, x), eval(e.Y, x)
			switch e.Op {
			case token.ADD:
				return a + b
			case token.SUB:
				return a - b
			case token.MUL:
				return a * b
			case token.QUO:
				return a / b
			}
		}
		return math.NaN()
	}
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
	add = eval(expr, 0)
	scale = eval(expr, 1) - add
	if !finite(add) || !finite(scale) || scale == 0 {
		return 1, 0, false
	}
	for _, x := range []float64{-7, 3, 1000} {
		got, want := eval(expr, x), scale*x+add
		if !finite(got) || math.Abs(got-want) > 1e-9*math.Max(1, math.Abs(want)) {
			return 1, 0, false
		}
	}
	return scale, add, true
}

// splitUnits takes an XDF units text apart: "Coolant temperature (°C)" is a
// name and a unit. Text without the brackets is a unit when it is short and
// has no space ("rpm", "°C"), else a name ("Row key").
func splitUnits(text string) (name, unit string) {
	text = strings.TrimSpace(text)
	if open := strings.LastIndex(text, " ("); open > 0 && strings.HasSuffix(text, ")") {
		return text[:open], text[open+2 : len(text)-1]
	}
	if strings.Contains(text, " ") || len([]rune(text)) > 8 {
		return text, ""
	}
	return "", text
}

type xdfReader struct {
	base       int
	categories map[int]string
	warnings   []string
	ours       bool // YotaFlash wrote the file
}

func (r *xdfReader) warn(format string, args ...any) {
	const limit = 40
	if len(r.warnings) < limit {
		r.warnings = append(r.warnings, fmt.Sprintf(format, args...))
	} else if len(r.warnings) == limit {
		r.warnings = append(r.warnings, "further notes are not listed")
	}
}

func (r *xdfReader) category(members []xdfMember) string {
	for _, m := range members {
		if n, ok := integer(m.Category); ok {
			if name, ok := r.categories[n-1]; ok {
				return name
			}
		}
	}
	return ""
}

// format reads how a data block's numbers are stored and shown.
func (r *xdfReader) format(title string, d *xdfData, unitsText, decimals string, math *xdfMath) (Format, error) {
	flags := integerOr(d.TypeFlags, 0)
	f := Format{Bits: integerOr(d.Bits, 8), Signed: flags&xdfSigned != 0, Big: flags&xdfLSBFirst == 0, Scale: 1,
		Digits: min(max(integerOr(decimals, 0), 0), 6)}
	f.Float = flags&xdfFloat != 0
	if f.Float && f.Bits != 32 {
		return f, errors.New("only 32-bit floating-point values are supported")
	}
	if f.Bits != 8 && f.Bits != 16 && f.Bits != 32 {
		return f, fmt.Errorf("its elements are %d bits", f.Bits)
	}
	if f.Bits == 8 {
		f.Big = false
	}
	f.Name, f.Unit = splitUnits(unitsText)
	if math != nil {
		scale, add, ok := linear(math.Equation)
		if ok {
			f.Scale, f.Add = scale, add
		} else {
			f.Math = math.Equation
			r.warn("%s: the equation %q is not a scale and offset, so its values show raw", title, math.Equation)
		}
	}
	return f, nil
}

// strideBytes is an XDF stride in bytes, or packed when the file says 0.
func strideBytes(text string, packed int) (int, error) {
	bits := integerOr(text, 0)
	switch {
	case bits == 0:
		return packed, nil
	case bits < 0 || bits%8 != 0:
		return 0, fmt.Errorf("it has a stride of %d bits", bits)
	}
	return bits / 8, nil
}

func (r *xdfReader) axis(title string, a *xdfAxis, count int) (Axis, error) {
	out := Axis{Count: count, Format: Format{Bits: 16, Signed: true, Scale: 1}}
	if a == nil {
		a = &xdfAxis{}
	}
	out.Digits = min(max(integerOr(a.Decimals, 0), 0), 6)
	address, stored := 0, false
	if a.Data != nil {
		address, stored = integer(a.Data.Address)
	}
	if !stored {
		// Fixed labels, or index numbers where a label is missing or is text.
		out.Name, out.Unit = splitUnits(a.Units)
		out.Labels = make([]float64, count)
		for i := range out.Labels {
			out.Labels[i] = float64(i)
		}
		for _, l := range a.Labels {
			i, ok := integer(l.Index)
			v, err := strconv.ParseFloat(strings.TrimSpace(l.Value), 64)
			if ok && err == nil && i >= 0 && i < count {
				out.Labels[i] = v
			}
		}
		return out, nil
	}
	f, err := r.format(title, a.Data, a.Units, a.Decimals, a.Math)
	if err != nil {
		return out, err
	}
	out.Format, out.Offset = f, address+r.base
	out.Stride, err = strideBytes(a.Data.Major, f.Bits/8)
	return out, err
}

func (r *xdfReader) table(t xdfTable, id string) (Map, error) {
	m := Map{ID: id, Kind: KindTable, Origin: OriginXDF, Name: strings.TrimSpace(t.Title), Note: strings.TrimSpace(t.Description), Category: r.category(t.Members)}
	axes := map[string]*xdfAxis{}
	for i := range t.Axes {
		axes[strings.ToLower(t.Axes[i].ID)] = &t.Axes[i]
	}
	z := axes["z"]
	if z == nil || z.Data == nil {
		return m, errors.New("it has no values in the image")
	}
	address, ok := integer(z.Data.Address)
	if !ok {
		return m, errors.New("it has no values in the image")
	}
	count := func(text string, a *xdfAxis) int {
		n := integerOr(text, 0)
		if n < 1 && a != nil {
			n = integerOr(a.Count, 0)
		}
		return max(n, 1)
	}
	cols, rows := count(z.Data.Cols, axes["x"]), count(z.Data.Rows, axes["y"])
	if cols > 4096 || rows > 4096 {
		return m, fmt.Errorf("it is %d×%d", cols, rows)
	}
	zMath := z.Math
	if r.ours && zMath != nil {
		if eq, shift := unshifted(zMath.Equation); shift > 0 {
			m.Shift, zMath = shift, &xdfMath{Equation: eq, Vars: zMath.Vars}
		}
	}
	f, err := r.format(m.Name, z.Data, z.Units, z.Decimals, zMath)
	if err != nil {
		return m, err
	}
	size := f.Bits / 8
	m.Address = address + r.base
	m.Data = Cells{Offset: m.Address, Format: f}
	major, err := strideBytes(z.Data.Major, size)
	if err != nil {
		return m, err
	}
	minor, err := strideBytes(z.Data.Minor, size)
	if err != nil {
		return m, err
	}
	if integerOr(z.Data.TypeFlags, 0)&xdfColumnMajor != 0 {
		m.Data.RowStride, m.Data.ColStride = major, (rows-1)*major+minor
	} else {
		m.Data.ColStride, m.Data.RowStride = major, (cols-1)*major+minor
	}
	if m.X, err = r.axis(m.Name, axes["x"], cols); err != nil {
		return m, err
	}
	m.Y, err = r.axis(m.Name, axes["y"], rows)
	return m, err
}

// single reads a constant or a flag: one number with no axes.
func (r *xdfReader) single(m Map, d *xdfData, unitsText, decimals string, math *xdfMath) (Map, error) {
	if d == nil {
		return m, errors.New("it has no value in the image")
	}
	address, ok := integer(d.Address)
	if !ok {
		return m, errors.New("it has no value in the image")
	}
	f, err := r.format(m.Name, d, unitsText, decimals, math)
	if err != nil {
		return m, err
	}
	one := Axis{Count: 1, Labels: []float64{0}, Format: Format{Bits: 16, Signed: true, Scale: 1}}
	m.Address, m.X, m.Y = address+r.base, one, one
	m.Data = Cells{Offset: m.Address, ColStride: f.Bits / 8, RowStride: f.Bits / 8, Format: f}
	return m, nil
}

// ParseXDF reads a TunerPro XDF. Items it cannot show (unsupported element
// sizes, nothing stored in the image) are left out and named in Warnings.
func ParseXDF(data []byte) (Definition, error) {
	if !utf8.Valid(data) { // TunerPro on Windows writes its code page: read it as Latin-1
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = rune(b)
		}
		data = []byte(string(runes))
	}
	var f xdfFile
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil } // UTF-8 by now
	if err := decoder.Decode(&f); err != nil {
		return Definition{}, fmt.Errorf("not an XDF definition: %w", err)
	}
	r := xdfReader{categories: map[int]string{}, ours: strings.TrimSpace(f.Header.Author) == xdfAuthor}
	if f.Header.Base != nil {
		r.base = integerOr(f.Header.Base.Offset, 0)
		if integerOr(f.Header.Base.Subtract, 0) != 0 {
			r.base = -r.base
		}
	} else {
		r.base = integerOr(f.Header.BaseOld, 0)
	}
	for _, c := range f.Header.Categories {
		if n, ok := integer(c.Index); ok {
			r.categories[n] = c.Name
		}
	}
	d := Definition{Title: strings.TrimSpace(f.Header.Title), Description: strings.TrimSpace(f.Header.Description), Maps: []Map{}}
	if f.Header.Region != nil {
		d.Size = integerOr(f.Header.Region.Size, 0)
	}
	add := func(m Map, err error) {
		if m.Name == "" {
			m.Name = fmt.Sprintf("Unnamed 0x%06X", m.Address)
		}
		if err == nil {
			err = m.check()
		}
		if err != nil {
			r.warn("%s left out: %v", m.Name, err)
			return
		}
		d.Maps = append(d.Maps, m)
	}
	id := func() string { return fmt.Sprintf("x%d", len(d.Maps)) }
	for _, t := range f.Tables {
		add(r.table(t, id()))
	}
	for _, c := range f.Constants {
		m := Map{ID: id(), Kind: KindValue, Origin: OriginXDF, Name: strings.TrimSpace(c.Title), Note: strings.TrimSpace(c.Description), Category: r.category(c.Members)}
		add(r.single(m, c.Data, c.Units, c.Decimals, c.Math))
	}
	for _, c := range f.Flags {
		m := Map{ID: id(), Kind: KindFlag, Origin: OriginXDF, Name: strings.TrimSpace(c.Title), Note: strings.TrimSpace(c.Description), Category: r.category(c.Members)}
		m, err := r.single(m, c.Data, "", "", nil)
		mask, ok := integer(c.Mask)
		if err == nil && (!ok || mask <= 0) {
			err = errors.New("it has no bit mask")
		}
		m.Mask, m.Data.Signed = uint32(mask), false
		add(m, err)
	}
	d.Warnings = r.warnings
	return d, nil
}
