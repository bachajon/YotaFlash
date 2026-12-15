package ecu

import "testing"

func TestSerialDevicesSortNumerically(t *testing.T) {
	got := serialDevices([]Device{serialDevice("COM10", ""), serialDevice("COM9", ""), serialDevice("/dev/cu.usbmodem1101", "USB 16D0:117E")})
	if got[0].Name != "COM9" || got[1].Name != "COM10" || got[2].Transport != "serial:///dev/cu.usbmodem1101" || got[2].Name != "cu.usbmodem1101" {
		t.Fatalf("got %+v", got)
	}
}

// SLCAN adapters answer V with their version or stream received frames;
// consoles and other devices do neither.
func TestSLCANReply(t *testing.T) {
	for reply, want := range map[string]string{
		"\a\a\aV1013\r": "V1013", "V1013\r": "V1013", "\r\r\rV0100\r": "V0100",
		// WiCAN ignores commands; the first line is cut by the input reset.
		"4A024A0F\rt0EE400005AA5\rt361800A000129600008B\r": "frames",
		"T1234567F2AABB\r": "frames", "r7DF0\r": "frames", "t7E8803410C0000000000ABCD\r": "frames",
		"V\r": "", "\r\r\rV\r": "", "Version 1.2\r": "", "": "", "t0EE400005AA5": "",
		"wican> \r\nwican> V\r\nUnknown command: V\r\nTry: help\r\nwican> ": "",
		"t0EE4\r": "", "t0EE900\r": "", "tGGG0\r": "", "test1234\r": "",
	} {
		ok, version := slcanReply([]byte(reply))
		got := ""
		switch {
		case version != "":
			got = "V" + version
		case ok:
			got = "frames"
		}
		if got != want {
			t.Errorf("reply %q gave %q, want %q", reply, got, want)
		}
	}
}
