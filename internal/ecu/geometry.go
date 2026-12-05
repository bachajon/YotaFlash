package ecu

import (
	"bytes"
	"context"
	"fmt"
)

const signatureSize = 36

// DetectFlashSize compares the engine ROM header with mirrored metadata at the
// supported Denso Gen-2 flash endpoints in an extended read session.
func DetectFlashSize(ctx context.Context, link Link) (int, error) {
	return DetectModuleSize(ctx, link, Engine)
}

// DetectModuleSize is DetectFlashSize for a module's flash.
func DetectModuleSize(ctx context.Context, link Link, m Module) (size int, resultErr error) {
	request := func(ctx context.Context, payload []byte) ([]byte, error) {
		return RequestTo(ctx, link, m.Name, payload)
	}
	reply, err := request(ctx, []byte{0x10, 3})
	if err != nil {
		return 0, fmt.Errorf("enter extended session: %w", err)
	}
	if !matches([]byte{0x10, 3}, reply) {
		return 0, fmt.Errorf("extended session refused: % X", reply)
	}
	defer func() {
		reply, err := request(ctx, []byte{0x10, 1})
		if err == nil && !matches([]byte{0x10, 1}, reply) {
			err = fmt.Errorf("unexpected session exit reply: % X", reply)
		}
		if err != nil {
			// A failed exit must never look like a read refusal eligible for
			// ProbeLoaders' stock-identity fallback.
			size, resultErr = 0, fmt.Errorf("exit extended session: %w", err)
		}
	}()

	read := func(offset int) ([]byte, error) {
		req := []byte{0x23, 0x15, 1, 0, byte(offset >> 16), byte(offset >> 8), byte(offset), signatureSize}
		reply, err := request(ctx, req)
		if err != nil {
			return nil, err
		}
		if offset != 0x1000 && bytes.Equal(reply, []byte{0x7f, 0x23, 0x31}) {
			return nil, nil
		}
		if refused := (&refusedError{request: req, reply: reply}); blockedMetadataRead(refused) {
			return nil, refused
		}
		if len(reply) != 1+signatureSize || reply[0] != 0x63 {
			return nil, fmt.Errorf("unexpected signature response at %#x: % X", offset, reply)
		}
		return reply[1:], nil
	}
	reference, err := read(0x1000)
	if err != nil {
		return 0, err
	}
	if len(reference) != signatureSize || !bytes.HasPrefix(reference[12:], []byte("89663-")) && !bytes.HasPrefix(reference[12:], []byte("89665-")) {
		return 0, fmt.Errorf("no recognizable flash signature; select an explicit flash size")
	}
	found := 0
	for _, size := range []int{0x140000, 0x180000, 0x200000} {
		signature, err := read(size - signatureSize)
		if err != nil {
			return 0, fmt.Errorf("probe flash end %#x: %w", size, err)
		}
		if !bytes.Equal(signature, reference) {
			continue
		}
		if found != 0 {
			return 0, fmt.Errorf("multiple matching flash signatures; select an explicit flash size")
		}
		found = size
	}
	if found == 0 {
		return 0, fmt.Errorf("no matching flash signature; select an explicit flash size")
	}
	return found, nil
}
