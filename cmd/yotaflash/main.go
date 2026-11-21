package main

import (
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/webui"
)

func read(address, output string, end int) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	data, err := ecu.Dump(ctx, link, 0, end, func(done, total int, rate float64) {
		fmt.Fprintf(os.Stderr, "\r%d / %d bytes · %.1f KiB/s", done, total, rate)
	})
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(output), ".yotaflash-*.bin")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(file.Name(), output); err != nil {
		return err
	}
	fmt.Printf("%s  %d bytes  SHA-256 %x\n", output, len(data), sha256.Sum256(data))
	return nil
}

func serve(port int, transport string) error {
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	host := listener.Addr().String()
	fmt.Printf("YotaFlash at http://%s/\n", host)
	server := &http.Server{Handler: webui.NewHandler(host, transport), ReadHeaderTimeout: 5 * time.Second}
	return server.Serve(listener)
}

func main() {
	address := flag.String("transport", "", "SLCAN serial:// or tcp:// URL")
	output := flag.String("out", "ecu_dump.bin", "new output file")
	end := flag.Int("end", 0x200000, "exclusive flash end offset")
	web := flag.Bool("web", false, "serve the browser UI on loopback")
	port := flag.Int("port", 8765, "web UI port")
	flag.Parse()
	var err error
	if *web {
		if *address == "" {
			*address = "tcp://192.168.0.10:3333"
		}
		err = serve(*port, *address)
	} else {
		err = read(*address, *output, *end)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
