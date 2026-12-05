package ecu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type passthruMessage struct {
	Protocol, RxStatus, TxFlags, Timestamp, DataSize, ExtraDataIndex uint32
	Data                                                             [4128]byte
}

type j2534DLL struct {
	dll                                                                     *windows.DLL
	lease                                                                   *os.File
	open, close, connect, disconnect, filter, write, read, lastError, ioctl *windows.Proc
	isoChannel                                                              uint32
	isoOpen                                                                 bool
	isoPairs                                                                map[uint16]uint16
	isoBatch                                                                []passthruMessage
	device, channel                                                         uint32
	deviceOpen, channelOpen                                                 bool
	// The channel passes all bus traffic, so a busy bus or a multi-frame
	// burst can overflow a driver's small receive buffer (0x12) while the
	// app asks for one message at a time: reads take a batch, and the
	// frames wait here for the protocol layer.
	batch        []passthruMessage
	queue        []passthruRX
	readMessages func([]passthruMessage, uint32) (uint32, uintptr)
}

// j2534Drivers lists the J2534 04.04 drivers registered in this executable's
// registry view, which holds only DLLs of its own bitness.
func j2534Drivers() []Device {
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\PassThruSupport.04.04`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer root.Close()
	names, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var devices []Device
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "/\\\x00") {
			continue
		}
		device := Device{Transport: "j2534dll://" + url.PathEscape(name), Kind: "j2534", Name: name}
		if key, err := registry.OpenKey(root, name, registry.QUERY_VALUE); err == nil {
			if vendor, _, err := key.GetStringValue("Vendor"); err == nil {
				device.Detail = vendor
			}
			if library, _, err := key.GetStringValue("FunctionLibrary"); err == nil {
				device.Detail = strings.TrimSpace(device.Detail + " " + filepath.Base(library))
			}
			key.Close()
		}
		devices = append(devices, device)
	}
	return devices
}

func openJ2534DLL(name string) (Link, error) {
	return startPassThruWorker(func() (passthruBackend, error) { return openJ2534Backend(name) })
}

func openJ2534Backend(name string) (*j2534DLL, error) {
	if name == "" || strings.ContainsAny(name, "/\\\x00") {
		return nil, fmt.Errorf("select a J2534 driver by its registry key name")
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\PassThruSupport.04.04\`+name, registry.QUERY_VALUE)
	if err != nil {
		return nil, fmt.Errorf("find J2534 driver %q in this executable's registry view (check driver bitness): %w", name, err)
	}
	defer key.Close()
	path, kind, err := key.GetStringValue("FunctionLibrary")
	if err != nil {
		return nil, err
	}
	if kind == registry.EXPAND_SZ {
		path, err = registry.ExpandString(path)
		if err != nil {
			return nil, err
		}
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("J2534 FunctionLibrary path must be absolute")
	}
	lease, err := acquireAdapter("j2534dll:" + strings.ToLower(name))
	if err != nil {
		return nil, err
	}
	dll, err := windows.LoadDLL(path)
	if err != nil {
		lease.Close()
		return nil, fmt.Errorf("load J2534 driver (check executable and DLL bitness): %w", err)
	}
	link := &j2534DLL{dll: dll, lease: lease, batch: make([]passthruMessage, 32)}
	for _, spec := range []struct {
		name string
		proc **windows.Proc
	}{
		{"PassThruIoctl", &link.ioctl}, {"PassThruOpen", &link.open}, {"PassThruClose", &link.close}, {"PassThruConnect", &link.connect},
		{"PassThruDisconnect", &link.disconnect}, {"PassThruStartMsgFilter", &link.filter},
		{"PassThruWriteMsgs", &link.write}, {"PassThruReadMsgs", &link.read}, {"PassThruGetLastError", &link.lastError},
	} {
		*spec.proc, err = dll.FindProc(spec.name)
		if err != nil {
			link.Close()
			return nil, err
		}
	}
	status, _, _ := link.open.Call(0, uintptr(unsafe.Pointer(&link.device)))
	if err = link.check("PassThruOpen", status); err != nil {
		link.Close()
		return nil, err
	}
	link.deviceOpen = true
	status, _, _ = link.connect.Call(uintptr(link.device), passthruCAN, 0, 500000, uintptr(unsafe.Pointer(&link.channel)))
	if err = link.check("PassThruConnect", status); err != nil {
		link.Close()
		return nil, err
	}
	link.channelOpen = true
	link.readMessages = link.readDLL
	mask := passthruMessage{Protocol: passthruCAN, DataSize: 4}
	pattern := mask
	var filter uint32
	status, _, _ = link.filter.Call(uintptr(link.channel), 1, uintptr(unsafe.Pointer(&mask)), uintptr(unsafe.Pointer(&pattern)), 0, uintptr(unsafe.Pointer(&filter)))
	if err = link.check("PassThruStartMsgFilter", status); err != nil {
		link.Close()
		return nil, err
	}
	return link, nil
}

func (l *j2534DLL) check(operation string, status uintptr) error {
	if uint32(status) == 0 {
		return nil
	}
	var detail [256]byte
	l.lastError.Call(uintptr(unsafe.Pointer(&detail[0])))
	return fmt.Errorf("%s failed (0x%02X): %s", operation, uint32(status), windows.ByteSliceToString(detail[:]))
}

// On the 04B04 bench ECM, spacing the two arm requests 30 ms apart
// reached the loader. Adding a full delay after the J2534 reply took 60 ms
// between requests on a run in which the application restarted.
func (*j2534DLL) coreArmInterval() time.Duration { return 30 * time.Millisecond }

func (l *j2534DLL) Send(frame Frame) error {
	data, err := packCAN(frame)
	if err != nil {
		return err
	}
	message := passthruMessage{Protocol: passthruCAN, DataSize: uint32(len(data)), ExtraDataIndex: uint32(len(data))}
	copy(message.Data[:], data)
	count := uint32(1)
	// A network-backed J2534 device may need TCP retransmission before its
	// delivery acknowledgment arrives. The bench capture showed a valid ACK
	// arriving after 1.03 seconds. Allow the same five-second budget used for
	// loader replies; a timeout still leaves delivery uncertain, so never retry
	// programming data automatically here.
	status, _, _ := l.write.Call(uintptr(l.channel), uintptr(unsafe.Pointer(&message)), uintptr(unsafe.Pointer(&count)), 5000)
	if err = l.check("PassThruWriteMsgs", status); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("PassThruWriteMsgs did not send the CAN frame")
	}
	return nil
}

func (l *j2534DLL) readDLL(messages []passthruMessage, timeout uint32) (uint32, uintptr) {
	count := uint32(len(messages))
	status, _, _ := l.read.Call(uintptr(l.channel), uintptr(unsafe.Pointer(&messages[0])), uintptr(unsafe.Pointer(&count)), uintptr(timeout))
	return count, status
}

func (l *j2534DLL) fillQueue(messages []passthruMessage, timeout uint32) error {
	// Some drivers leave the input count alone when the buffer is empty.
	// Invalidate old slots so that a timeout cannot replay an earlier reply.
	for i := range messages {
		messages[i].DataSize = 0
	}
	count, status := l.readMessages(messages, timeout)
	switch uint32(status) {
	case 0x00, 0x09, 0x10:
		// A timeout can still return valid frames.
	case 0x12:
		return fmt.Errorf("J2534 driver receive buffer overflow (0x12); frames may be lost")
	default:
		return l.check("PassThruReadMsgs", status)
	}
	for i := range min(count, uint32(len(messages))) {
		m := &messages[i]
		if m.DataSize >= 4 && m.DataSize <= 12 {
			if f, ok := unpackCAN(m.Protocol, m.RxStatus, m.Data[:m.DataSize]); ok {
				l.queue = append(l.queue, passthruRX{Frame: f, timestamp: m.Timestamp})
			}
		}
	}
	return nil
}

// poll is nonblocking, so an idle DLL read cannot hold up a queued send.
func (l *j2534DLL) poll() ([]passthruRX, error) {
	l.queue = nil
	err := l.fillQueue(l.batch, 0)
	frames := l.queue
	l.queue = nil
	return frames, err
}

func (l *j2534DLL) Close() error {
	var err error
	if l.isoOpen {
		status, _, _ := l.disconnect.Call(uintptr(l.isoChannel))
		err = l.check("PassThruDisconnect ISO15765", status)
	}
	if l.channelOpen {
		status, _, _ := l.disconnect.Call(uintptr(l.channel))
		err = errors.Join(err, l.check("PassThruDisconnect", status))
	}
	if l.deviceOpen {
		status, _, _ := l.close.Call(uintptr(l.device))
		err = errors.Join(err, l.check("PassThruClose", status))
	}
	return errors.Join(err, l.dll.Release(), l.lease.Close())
}

const passthruISO15765 = 6

type passthruConfig struct{ Parameter, Value uint32 }
type passthruConfigList struct {
	Count   uint32
	Configs *passthruConfig
}

func isoMessage(id uint16, payload []byte) passthruMessage {
	m := passthruMessage{Protocol: passthruISO15765, TxFlags: 0x40, DataSize: uint32(4 + len(payload))}
	binary.BigEndian.PutUint32(m.Data[:4], uint32(id))
	copy(m.Data[4:], payload)
	return m
}

func (l *j2534DLL) preparePDU(tx, rx uint16) error {
	if !nativePair(tx, rx) {
		return fmt.Errorf("unsupported ISO-TP pair %03X/%03X", tx, rx)
	}
	if want, ok := l.isoPairs[rx]; ok {
		if want != tx {
			return fmt.Errorf("conflicting ISO-TP filter")
		}
		return nil
	}
	if !l.isoOpen {
		status, _, _ := l.connect.Call(uintptr(l.device), passthruISO15765, 0, 500000, uintptr(unsafe.Pointer(&l.isoChannel)))
		if err := l.check("PassThruConnect ISO15765", status); err != nil {
			return err
		}
		l.isoOpen, l.isoPairs, l.isoBatch = true, make(map[uint16]uint16), make([]passthruMessage, 32)
		configs := []passthruConfig{{0x1e, 0}, {0x1f, 0}} // receive BS/STmin; transmit honors ECU's FC
		list := passthruConfigList{uint32(len(configs)), &configs[0]}
		status, _, _ = l.ioctl.Call(uintptr(l.isoChannel), 2, uintptr(unsafe.Pointer(&list)), 0)
		runtime.KeepAlive(configs)
		if err := l.check("PassThruIoctl ISO15765 flow control", status); err != nil {
			return err
		}
	}
	mask, pattern, flow := isoMessage(0, nil), isoMessage(rx, nil), isoMessage(tx, nil)
	binary.BigEndian.PutUint32(mask.Data[:4], 0xffffffff)
	var filter uint32
	status, _, _ := l.filter.Call(uintptr(l.isoChannel), 3, uintptr(unsafe.Pointer(&mask)), uintptr(unsafe.Pointer(&pattern)), uintptr(unsafe.Pointer(&flow)), uintptr(unsafe.Pointer(&filter)))
	if err := l.check("PassThruStartMsgFilter ISO15765", status); err != nil {
		return err
	}
	// Do not also queue thousands of PCI frames on the raw monitor. Keep
	// broadcasts (especially 1C4), gateway traffic and other raw pairs visible.
	for _, id := range []uint16{tx, rx} {
		m, p := passthruMessage{Protocol: passthruCAN, DataSize: 4}, passthruMessage{Protocol: passthruCAN, DataSize: 4}
		binary.BigEndian.PutUint32(m.Data[:4], 0xffffffff)
		binary.BigEndian.PutUint32(p.Data[:4], uint32(id))
		status, _, _ = l.filter.Call(uintptr(l.channel), 2, uintptr(unsafe.Pointer(&m)), uintptr(unsafe.Pointer(&p)), 0, uintptr(unsafe.Pointer(&filter)))
		if err := l.check("PassThruStartMsgFilter raw monitor exclusion", status); err != nil {
			return err
		}
	}
	l.isoPairs[rx] = tx
	return nil
}

func (l *j2534DLL) writePDU(tx, rx uint16, payload []byte, timeout time.Duration) error {
	if len(payload) == 0 || len(payload) > 4095 {
		return fmt.Errorf("invalid ISO-TP payload length")
	}
	if err := l.preparePDU(tx, rx); err != nil {
		return err
	}
	msg := isoMessage(tx, payload)
	count := uint32(1)
	// A synchronous ISO-TP write waits for adapter transmission completion;
	// application ACKs are read separately. Never retry an ambiguous timeout.
	ms := max(int64(5000), timeout.Milliseconds())
	if ms > 0xffffffff {
		return fmt.Errorf("ISO-TP timeout too large")
	}
	status, _, _ := l.write.Call(uintptr(l.isoChannel), uintptr(unsafe.Pointer(&msg)), uintptr(unsafe.Pointer(&count)), uintptr(ms))
	if err := l.check("PassThruWriteMsgs ISO15765 (delivery uncertain on timeout)", status); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("PassThruWriteMsgs did not complete ISO-TP payload")
	}
	return nil
}

func decodeISOMessages(messages []passthruMessage, count uint32, status uintptr) ([]passthruRX, error) {
	switch uint32(status) {
	case 0, 9, 0x10:
	case 0x12:
		return nil, fmt.Errorf("J2534 ISO-TP receive buffer overflow; payloads may be lost")
	default:
		return nil, fmt.Errorf("PassThruReadMsgs ISO15765 failed (0x%02X)", status)
	}
	var result []passthruRX
	for i := uint32(0); i < min(count, uint32(len(messages))); i++ {
		m := &messages[i]
		if m.Protocol != passthruISO15765 || m.RxStatus&ignoredRxStatus != 0 || m.DataSize == 0 {
			continue
		}
		if m.RxStatus&0x10 != 0 {
			return nil, fmt.Errorf("ISO-TP padding error")
		}
		if m.DataSize < 5 || m.DataSize > 4099 {
			return nil, fmt.Errorf("invalid ISO-TP receive length %d", m.DataSize)
		}
		id := binary.BigEndian.Uint32(m.Data[:4])
		if id > 0x7ff {
			return nil, fmt.Errorf("unexpected ISO-TP CAN ID")
		}
		result = append(result, passthruRX{Frame: Frame{ID: uint16(id), Data: bytes.Clone(m.Data[4:m.DataSize])}, timestamp: m.Timestamp})
	}
	return result, nil
}

func (l *j2534DLL) pollPDUs() ([]passthruRX, error) {
	if !l.isoOpen {
		return nil, nil
	}
	for i := range l.isoBatch {
		l.isoBatch[i].DataSize = 0
	}
	count := uint32(len(l.isoBatch))
	status, _, _ := l.read.Call(uintptr(l.isoChannel), uintptr(unsafe.Pointer(&l.isoBatch[0])), uintptr(unsafe.Pointer(&count)), 0)
	return decodeISOMessages(l.isoBatch, count, status)
}
