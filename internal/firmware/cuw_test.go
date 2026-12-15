package firmware

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIntegrationBundledCUWMatchesTacomaReference(t *testing.T) {
	fixture, err := os.ReadFile("testdata/cuw-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string][]struct {
		Calibration, Module, SHA256, Finalizer, CPU string
		Sources                                     []string
	}
	if err = json.Unmarshal(fixture, &expected); err != nil {
		t.Fatal(err)
	}
	packages, err := filepath.Glob("../../cuw/*.cuw")
	if err != nil || len(packages) == 0 {
		t.Skip("the repository ships no CUW packages; this needs them in cuw/")
	}
	if len(packages) != len(expected) {
		t.Fatalf("unexpected CUW fixture count %d, want %d", len(packages), len(expected))
	}
	for _, path := range packages {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			container, err := ParseCUW(data)
			if err != nil {
				t.Fatal(err)
			}
			rebuilt, err := BuildCUW(container)
			if err != nil || !bytes.Equal(data, rebuilt) {
				t.Fatalf("container did not rebuild byte-exactly: %v", err)
			}
			images, err := container.Images()
			want := expected[name]
			if err != nil || len(images) != len(want) {
				t.Fatalf("got %d images, expected %d: %v", len(images), len(want), err)
			}
			for index, image := range images {
				reference := want[index]
				plan, err := PlanWrite(image.Data)
				if err != nil {
					t.Fatal(err)
				}
				if image.Calibration != reference.Calibration || image.Module != reference.Module ||
					plan.SHA256 != reference.SHA256 || fmt.Sprintf("%x", plan.Finalizer) != reference.Finalizer ||
					image.Target.CPUType != reference.CPU || !slices.Equal(image.Target.Sources, reference.Sources) {
					t.Fatalf("attachment %d differs from Tacoma reference: %+v / %+v", index+1, plan, image.Target)
				}
			}
		})
	}
}

func TestCUWRejectsCorruptContainers(t *testing.T) {
	data, err := BuildCUW(CUW{Metadata: []byte("metadata"), Attachments: []Attachment{{"test", []byte("0F")}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{0, 13, 14, 18, 22, 34, 38, 42, 50, 55, len(data) - 1} {
		corrupt := bytes.Clone(data)
		corrupt[offset] ^= 0x80
		if offset >= 18 {
			binary.BigEndian.PutUint32(corrupt[14:], crc32.ChecksumIEEE(corrupt[18:]))
		}
		if _, err := ParseCUW(corrupt); err == nil {
			t.Errorf("accepted corruption at offset %d", offset)
		}
	}
	for offset := range len(data) {
		if _, err := ParseCUW(data[:offset]); err == nil {
			t.Fatalf("accepted truncation at %d", offset)
		}
	}
}

func TestCUWNativeRoundTripAndInvalidStreams(t *testing.T) {
	data := make([]byte, 3*PageSize)
	for i := range data {
		data[i] = byte(i * i >> 4)
	}
	for j := 0; j < PageSize; j += 32 {
		part := sha256.Sum256(binary.BigEndian.AppendUint32(nil, uint32(j)))
		copy(data[PageSize+j:], part[:])
	}
	encoded, err := EncodeCUWPayload(data)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeCUWPayload(encoded)
	if err != nil || !bytes.Equal(data, decoded) {
		t.Fatalf("native round-trip mismatch: %v", err)
	}
	for _, bad := range [][]byte{
		nil, []byte("X7"), []byte("5A5600"), []byte("5A56020000"),
		[]byte("5A56010001100020"), []byte("5A560100011000E0"),
		[]byte("5A5601000210002000"), []byte("5A5601000110001F"),
	} {
		if _, err := DecodeCUWPayload(bad); err == nil {
			t.Errorf("accepted invalid native stream %q", bad)
		}
	}
	if _, err := EncodeCUWPayload(data[:len(data)-1]); err == nil {
		t.Fatal("accepted incomplete page")
	}
}

func TestReferenceProfileConfirmsUnknownEngineRule(t *testing.T) {
	data := make([]byte, 0x200000)
	copy(data[0x100c:0x101d], "89663-TEST0-     ")
	data[0x40000] = 0x72
	expected := Profile{Size: len(data), UsesU16: true}
	stock, err := Fix(data, expected)
	if err != nil {
		t.Fatal(err)
	}
	reference, err := identify("stock", "plaintext BIN", stock)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReferenceProfile(reference)
	if err != nil || got != expected || WordSum(stock) != EngineWordSum {
		t.Fatalf("derived %+v, %v", got, err)
	}
	unbalanced := reference
	unbalanced.Data = bytes.Clone(stock)
	unbalanced.Data[0x3080] ^= 1
	if _, err := ReferenceProfile(unbalanced); err == nil || !strings.Contains(err.Error(), "word sum") {
		t.Fatalf("accepted an engine original whose word sum is not 0xAA55: %v", err)
	}
	target := reference
	target.Data = bytes.Clone(reference.Data)
	target.Data[0x3082] = 1
	if _, err := target.ProfileFrom(reference); err == nil {
		t.Fatal("accepted edit to auxiliary checksum field")
	}
	reference.Data[0x40000] ^= 1
	if _, err := ReferenceProfile(reference); err == nil {
		t.Fatal("accepted stock with invalid Adler-32")
	}
}
