package vecu

import (
	"bytes"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

func TestSavedProfileIgnitionResponder(t *testing.T) {
	p := Builtins()[0]
	p.Name = "CUW E9 capture"
	p.Modules.Gateway = true
	p.Modules.Ignition = &ecu.VirtualIgnitionConfig{Settings: [2]byte{0x40, 0}}
	s := OpenStore(t.TempDir())
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Find(p.Name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Resolve(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
	if err != nil {
		t.Fatal(err)
	}
	port := b.Connect()
	defer port.Close()
	for _, tc := range []struct{ req, want []byte }{
		{[]byte{0x10, 3}, []byte{0x50, 3, 0, 0x32, 1, 0xf4}},
		{[]byte{0x22, 0x20, 1}, []byte{0x62, 0x20, 1, 0x40, 0}},
		{[]byte{0x2e, 0x20, 1, 0x40, 0x40}, []byte{0x6e, 0x20, 1}},
	} {
		r := port.Request(0x750, 0xe9, tc.req)
		if len(r) != 1 {
			t.Fatalf("request: %v", r)
		}
		if !bytes.Equal(r[0].Data, tc.want) {
			t.Fatalf("%x -> %x want %x", tc.req, r[0].Data, tc.want)
		}
	}
}
