package ecu

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func loaderFrame(data ...byte) Frame { return Frame{ID: 2, Data: data} }

func loaderBytes(data ...byte) []byte {
	out := bytes.Repeat([]byte{0xaa}, 8)
	copy(out, data)
	return out
}

func loaderCall(payload []byte, replies ...Frame) exchange {
	return exchange{loaderBytes(append([]byte{byte(len(payload))}, payload...)...), replies}
}

func loaderACK() Frame { return loaderFrame(1, 0x3c) }

func loaderLink(t *testing.T, steps ...exchange) (*scripted, programmingBus) {
	t.Helper()
	link := &scripted{t: t, txID: 1, steps: steps}
	return link, programmingBus{ctx: context.Background(), link: link, fast: true}
}

func TestNativeWriteOrder(t *testing.T) {
	finalizer := [5]byte{0x55, 0xb6, 0x50, 0x46, 0x80}
	header := []byte{0x5a, 0x56, 1, 0x11}
	flash := []byte{0x5a, 0x56, 1, 0x22}
	ack := loaderACK()
	commit := []byte{0x50}
	link, bus := loaderLink(t,
		loaderCall([]byte{0x05}, ack),
		loaderCall([]byte{0x42, 0x01, 0xff, 0x01, 0xff, 0xff}, ack),
		loaderCall(header, ack),
		loaderCall(commit, ack, loaderFrame(1, 0x40), ack),
		loaderCall(commit, ack, loaderFrame(1, 0x00), ack),
		loaderCall([]byte{0x42, 0x00, 0x00, 0x01, 0xff, 0xff}, ack),
		loaderCall(flash, ack),
		loaderCall(commit, ack, loaderFrame(1, 0x00), ack),
		loaderCall(finalizer[:], ack),
	)
	var phases []string
	var frameCounts []int
	err := bus.write(firmware.Plan{Finalizer: finalizer}, header, [][]byte{flash}, func(phase string) error {
		phases = append(phases, phase)
		frameCounts = append(frameCounts, link.sent)
		return nil
	})
	if err != nil || len(link.steps) != 0 || len(link.queue) != 0 {
		t.Fatalf("write ended with %v, %d pending exchanges and %d unconsumed replies", err, len(link.steps), len(link.queue))
	}
	want := []string{"header_started", "header_committed", "flash_started", "flash_committed", "finalizing"}
	if !reflect.DeepEqual(phases, want) || !reflect.DeepEqual(frameCounts, []int{1, 5, 5, 8, 8}) {
		t.Fatalf("journal phases %v at frame counts %v", phases, frameCounts)
	}
}

func TestNativeWriteDoesNotEraseIfJournalFails(t *testing.T) {
	link, bus := loaderLink(t, loaderCall([]byte{5}, loaderACK()))
	denied := errors.New("simulated full filesystem")
	err := bus.write(firmware.Plan{}, nil, nil, func(phase string) error {
		if phase != "header_started" {
			t.Fatalf("first journal phase is %q", phase)
		}
		return denied
	})
	if !errors.Is(err, denied) || link.sent != 1 {
		t.Fatalf("journal failure returned %v after %d CAN frames", err, link.sent)
	}
}

func TestNativeCommitRejectsIncompleteOrInvalidReplies(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reply     []Frame
		errorText string
	}{
		{"wrong ACK", []Frame{loaderFrame(1, 0x00)}, "expected loader ACK"},
		{"invalid status", []Frame{loaderACK(), loaderFrame(1, 0x42), loaderACK()}, "invalid commit status"},
		{"missing trailer", []Frame{loaderACK(), loaderFrame(1, 0x00)}, "EOF"},
		{"invalid busy trailer", []Frame{loaderACK(), loaderFrame(1, 0x40), loaderFrame(1, 0x00)}, "expected loader ACK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link, bus := loaderLink(t, loaderCall([]byte{0x50}, tc.reply...))
			err := bus.commit()
			if err == nil || !strings.Contains(err.Error(), tc.errorText) || link.sent != 1 {
				t.Fatalf("commit returned %v after %d frames", err, link.sent)
			}
		})
	}
}

func TestNativeISOFlowControl(t *testing.T) {
	pdu := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	first := loaderBytes(0x10, 14, 1, 2, 3, 4, 5, 6)
	t.Run("honors receiver block size", func(t *testing.T) {
		link, bus := loaderLink(t,
			exchange{first, []Frame{loaderFrame(0x31, 0, 0), loaderFrame(0x30, 1, 0)}},
			exchange{loaderBytes(0x21, 7, 8, 9, 10, 11, 12, 13), []Frame{loaderFrame(0x30, 0, 0xf1)}},
			exchange{loaderBytes(0x22, 14), nil},
		)
		if err := bus.sendPDU(1, 2, pdu, time.Second); err != nil || len(link.steps) != 0 {
			t.Fatalf("transfer gave %v with %d remaining exchanges", err, len(link.steps))
		}
	})
	for _, control := range []Frame{loaderFrame(0x32, 0, 0), loaderFrame(0x30, 0, 0x80)} {
		link, bus := loaderLink(t, exchange{first, []Frame{control}})
		if err := bus.sendPDU(1, 2, pdu, time.Second); err == nil || link.sent != 1 {
			t.Errorf("flow control % X returned %v after %d frames", control.Data, err, link.sent)
		}
	}
}

func TestNativeMemoryProfileMustMatchBeforeErase(t *testing.T) {
	for _, tc := range []struct {
		name        string
		lastAddress byte
		encoding    byte
	}{
		{"different flash geometry", 0x17, 0x97},
		{"different loader encoding", 0x1f, 0x17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ack := loaderACK()
			link, bus := loaderLink(t,
				loaderCall([]byte{0x3c}, ack),
				loaderCall([]byte{0x05}, ack),
				loaderCall([]byte{0x75}, ack),
				loaderCall([]byte{0x76}, ack, loaderFrame(0x10, 9, 0, 0, 0, tc.lastAddress, 0xff, 0xff)),
				exchange{loaderBytes(0x30, 0, 0), []Frame{loaderFrame(0x21, 4, tc.encoding, 1)}},
			)
			err := bus.memory()
			if err == nil || !strings.Contains(err.Error(), "unsupported loader memory profile") || len(link.steps) != 0 {
				t.Fatalf("memory gate returned %v with %d remaining exchanges", err, len(link.steps))
			}
		})
	}
}
