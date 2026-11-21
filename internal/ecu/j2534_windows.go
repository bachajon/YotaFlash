package ecu

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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
	dll                                                              *windows.DLL
	lease                                                            *os.File
	open, close, connect, disconnect, filter, write, read, lastError *windows.Proc
	device, channel                                                  uint32
	deviceOpen, channelOpen                                          bool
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
	link := &j2534DLL{dll: dll, lease: lease}
	for _, spec := range []struct {
		name string
		proc **windows.Proc
	}{
		{"PassThruOpen", &link.open}, {"PassThruClose", &link.close}, {"PassThruConnect", &link.connect},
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

func (l *j2534DLL) Send(frame Frame) error {
	data, err := packCAN(frame)
	if err != nil {
		return err
	}
	message := passthruMessage{Protocol: passthruCAN, DataSize: uint32(len(data))}
	copy(message.Data[:], data)
	count := uint32(1)
	status, _, _ := l.write.Call(uintptr(l.channel), uintptr(unsafe.Pointer(&message)), uintptr(unsafe.Pointer(&count)), 1000)
	if err = l.check("PassThruWriteMsgs", status); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("PassThruWriteMsgs did not send the CAN frame")
	}
	return nil
}

func (l *j2534DLL) Receive(deadline time.Time) (Frame, error) {
	for time.Now().Before(deadline) {
		message := passthruMessage{}
		count := uint32(1)
		millis := max(1, min(time.Until(deadline).Milliseconds(), 1000))
		status, _, _ := l.read.Call(uintptr(l.channel), uintptr(unsafe.Pointer(&message)), uintptr(unsafe.Pointer(&count)), uintptr(millis))
		if status != 0x09 && status != 0x10 {
			if err := l.check("PassThruReadMsgs", status); err != nil {
				return Frame{}, err
			}
		}
		if count == 1 && message.DataSize >= 4 && message.DataSize <= 12 {
			if frame, ok := unpackCAN(message.Protocol, message.RxStatus, message.Data[:message.DataSize]); ok {
				return frame, nil
			}
		}
		if left := time.Until(deadline); left > 0 && (status != 0 || count == 0) {
			time.Sleep(min(left, time.Millisecond))
		}
	}
	return Frame{}, os.ErrDeadlineExceeded
}

func (l *j2534DLL) Close() error {
	var err error
	if l.channelOpen {
		status, _, _ := l.disconnect.Call(uintptr(l.channel))
		err = l.check("PassThruDisconnect", status)
	}
	if l.deviceOpen {
		status, _, _ := l.close.Call(uintptr(l.device))
		err = errors.Join(err, l.check("PassThruClose", status))
	}
	return errors.Join(err, l.dll.Release(), l.lease.Close())
}
