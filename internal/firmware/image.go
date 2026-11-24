package firmware

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type CUWTarget struct {
	Protocol, CPUType, Destination string
	Sources                        []string
}

type Image struct {
	Name, Format, Calibration, Module string
	Data                              []byte
	Target                            *CUWTarget
	// Records are a CUW attachment's own native ZV records, in the order and
	// encoding Toyota's tool streams them to the loader.
	Records [][]byte
}

var calibrationPattern = regexp.MustCompile(`^8966[35]-[0-9A-Z]{5}-[0-9A-Z]?$`)
var manifestCID = regexp.MustCompile(`^[0-9A-Z]{12}$`)
var cpuSection = regexp.MustCompile(`^CPU[0-9]+$`)
var sourceKey = regexp.MustCompile(`^[0-9]+_targetcalibration$`)

type manifestSection struct {
	fields  map[string]string
	sources []string
}

func parseTargets(metadata []byte) (map[string]*CUWTarget, error) {
	if !ascii(metadata) {
		return nil, fmt.Errorf("CUW manifest is not ASCII")
	}
	sections := map[string]*manifestSection{}
	var current *manifestSection
	for _, line := range strings.Split(string(metadata), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := line[1 : len(line)-1]
			if sections[name] != nil {
				return nil, fmt.Errorf("duplicate CUW manifest section %s", name)
			}
			current = &manifestSection{fields: map[string]string{}}
			sections[name] = current
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if !ok || current == nil || key == "" {
			return nil, fmt.Errorf("invalid CUW manifest line %q", line)
		}
		if _, exists := current.fields[key]; exists {
			return nil, fmt.Errorf("duplicate CUW manifest field %s", key)
		}
		current.fields[key] = value
		if sourceKey.MatchString(key) {
			current.sources = append(current.sources, value)
		}
	}
	var protocol string
	if vehicle := sections["Vehicle"]; vehicle != nil {
		protocol = vehicle.fields["contacttype"]
	}
	if protocol == "" {
		return nil, fmt.Errorf("missing CUW manifest ContactType")
	}
	targets := map[string]*CUWTarget{}
	for name, section := range sections {
		if !cpuSection.MatchString(name) {
			continue
		}
		dest, cpu := section.fields["newcid"], section.fields["cputype"]
		count, err := strconv.Atoi(section.fields["numberoftargets"])
		if err != nil || count != len(section.sources) || !manifestCID.MatchString(dest) || cpu == "" || targets[dest] != nil {
			return nil, fmt.Errorf("invalid CUW manifest section %s", name)
		}
		for _, cid := range section.sources {
			if !manifestCID.MatchString(cid) {
				return nil, fmt.Errorf("invalid source CID in CUW manifest section %s", name)
			}
		}
		targets[dest] = &CUWTarget{Protocol: protocol, CPUType: cpu, Destination: dest, Sources: section.sources}
	}
	return targets, nil
}

func identify(name, format string, data []byte) (Image, error) {
	cal := Calibration(data)
	if !calibrationPattern.MatchString(cal) {
		return Image{}, fmt.Errorf("%s: no recognized Toyota Gen-2 calibration ID", name)
	}
	module := "engine"
	valid := len(data) == 0x180000 || len(data) == 0x200000
	if strings.HasPrefix(cal, "89665-") {
		module = "gearbox"
		valid = len(data) == 0x140000
	}
	if !valid {
		return Image{}, fmt.Errorf("%s: unsupported %s image size %#x", name, module, len(data))
	}
	return Image{Name: name, Format: format, Calibration: cal, Module: module, Data: data}, nil
}

func LoadImages(path string) ([]Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(filepath.Ext(path), ".cuw") || bytes.HasPrefix(data, []byte(cuwMagic)) {
		container, err := ParseCUW(data)
		if err != nil {
			return nil, err
		}
		return container.Images()
	}
	format := "plaintext BIN"
	if bytes.HasPrefix(data, []byte("ZV")) {
		data, err = DecodeNativeImage(data)
		if err != nil {
			return nil, err
		}
		format = "native ZV"
	}
	image, err := identify(filepath.Base(path), format, data)
	if err != nil {
		return nil, err
	}
	return []Image{image}, nil
}

func (c CUW) Images() ([]Image, error) {
	targets, err := parseTargets(c.Metadata)
	if err != nil {
		return nil, err
	}
	if len(c.Attachments) == 0 || len(c.Attachments) != len(targets) {
		return nil, fmt.Errorf("CUW manifest and attachment counts differ or are empty")
	}
	images := make([]Image, 0, len(c.Attachments))
	for i, a := range c.Attachments {
		stream, err := decodeCUWHex(a.Payload)
		var data []byte
		var records [][]byte
		if err == nil {
			data, err = DecodeNativeImage(stream)
		}
		if err == nil {
			records, err = NativeRecordList(stream)
		}
		if err != nil {
			return nil, fmt.Errorf("attachment %d (%s): %w", i+1, a.Name, err)
		}
		image, err := identify(fmt.Sprintf("attachment %d: %s", i+1, a.Name), "CUW", data)
		if err != nil {
			return nil, err
		}
		image.Records = records
		cid := image.CID()
		image.Target = targets[cid]
		if image.Target == nil {
			return nil, fmt.Errorf("%s: missing or duplicate CUW manifest destination %s", image.Name, cid)
		}
		delete(targets, cid)
		images = append(images, image)
	}
	return images, nil
}

func (i Image) CID() string {
	return strings.ReplaceAll(i.Calibration[:11], "-", "") + "00"
}

func SelectImage(images []Image, module, calibration string) (Image, error) {
	var selected []Image
	var available []string
	for _, image := range images {
		available = append(available, image.Module+" "+image.Calibration)
		if (module == "" || module == image.Module) && (calibration == "" || calibration == image.Calibration) {
			selected = append(selected, image)
		}
	}
	if len(selected) != 1 {
		return Image{}, fmt.Errorf("select one image with -module or -calibration (available: %s)", strings.Join(available, ", "))
	}
	return selected[0], nil
}

// ReferenceProfile derives a checksum profile only from an explicitly supplied trusted original.
// An unlisted engine original must already balance to EngineWordSum.
func ReferenceProfile(original Image) (Profile, error) {
	stored, err := Stored(original.Data)
	if err != nil {
		return Profile{}, err
	}
	if known, err := Lookup(original.Data); err == nil {
		actual, err := Calculate(original.Data, known)
		if err != nil || actual != stored {
			return Profile{}, fmt.Errorf("reference ROM checksum differs from known profile")
		}
		return known, nil
	}
	profile := Profile{Size: len(original.Data), UsesU16: original.Module == "engine"}
	actual, err := Calculate(original.Data, profile)
	if err != nil {
		return Profile{}, err
	}
	if actual.U32 != stored.U32 {
		return Profile{}, fmt.Errorf("reference Adler-32 does not match; use a stock image")
	}
	if original.Data[0x3082] != 0 || original.Data[0x3083] != 0 || !profile.UsesU16 && stored.U16 != 0 {
		return Profile{}, fmt.Errorf("reference uses an uncharacterized nonzero checksum field")
	}
	if actual.U16 != stored.U16 {
		return Profile{}, fmt.Errorf("reference word sum is %#06x, not %#06x; its 16-bit checksum is uncharacterized",
			WordSum(original.Data), EngineWordSum)
	}
	return profile, nil
}

func (i Image) ProfileFrom(original Image) (Profile, error) {
	if i.Calibration != original.Calibration || len(i.Data) != len(original.Data) {
		return Profile{}, fmt.Errorf("checksum reference must match the destination calibration and image size")
	}
	if !bytes.Equal(i.Data[0x3082:0x3084], original.Data[0x3082:0x3084]) {
		return Profile{}, fmt.Errorf("target changes the uncharacterized field at 0x3082")
	}
	return ReferenceProfile(original)
}
