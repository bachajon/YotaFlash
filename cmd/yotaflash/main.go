package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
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
	return saveImage(output, data)
}

func saveImage(output string, data []byte) error {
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

func prepare(input, output, record string, correct bool) error {
	image, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	if correct {
		profile, err := firmware.Lookup(image)
		if err != nil {
			return err
		}
		image, err = firmware.Fix(image, profile)
		if err != nil {
			return err
		}
		return saveImage(output, image)
	}
	if record != "" {
		data, err := os.ReadFile(record)
		if err != nil {
			return err
		}
		var plan firmware.Plan
		if err := json.Unmarshal(data, &plan); err != nil {
			return err
		}
		if err := plan.ValidateRecoveryImage(image); err != nil {
			return err
		}
		fmt.Println("Recovery image matches verification plan")
		return nil
	}
	plan, err := firmware.PlanWrite(image)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}

func program(address, input, journal string, recover bool) error {
	image, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	if recover {
		fmt.Fprintln(os.Stderr, "Listening for a recovery boot. Power on the isolated bench ECM now if it is off.")
	}
	err = ecu.ProgramEngine(ctx, link, address, journal, image, recover, func(plan firmware.Plan) error {
		fmt.Fprintf(os.Stderr, "Adapter %s, calibration %s, image SHA-256 %s\n", address, plan.Calibration, plan.SHA256)
		phrase := "WRITE THE BENCH ECM"
		if recover {
			phrase = "RECOVER THE SAME BENCH ECM"
		}
		fmt.Fprintf(os.Stderr, "Type %q to erase and program the isolated bench ECM: ", phrase)
		answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return err
		}
		if strings.TrimSpace(answer) != phrase {
			return fmt.Errorf("programming confirmation declined")
		}
		return nil
	}, func(phase string) { fmt.Fprintln(os.Stderr, phase) })
	if err != nil {
		return err
	}
	fmt.Println("Loader acknowledged finalization. Cold boot the ECM and compare a full readback to the target.")
	return nil
}

func main() {
	address := flag.String("transport", "", "SLCAN serial:// or tcp:// URL")
	output := flag.String("out", "ecu_dump.bin", "new output file")
	end := flag.Int("end", 0x200000, "exclusive flash end offset")
	web := flag.Bool("web", false, "serve the browser UI on loopback")
	port := flag.Int("port", 8765, "web UI port")
	input := flag.String("image", "", "plaintext BIN for offline inspection")
	correct := flag.Bool("fix-checksum", false, "write a checksum-corrected copy of -image to -out")
	record := flag.String("check-plan", "", "validate -image against a previously recorded offline plan")
	write := flag.Bool("write", false, "program -image on an isolated bench ECM")
	recover := flag.Bool("recover", false, "restart a journaled write on the same isolated bench ECM")
	journal := flag.String("journal", "", "path to the interrupted-write journal")
	flag.Parse()
	if *write || *recover {
		if *write == *recover || *input == "" || *address == "" || *journal == "" || *web || *correct || *record != "" {
			fmt.Fprintln(os.Stderr, "use one of -write or -recover with -transport, -image and -journal")
			os.Exit(2)
		}
		if err := program(*address, *input, *journal, *recover); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if (*input != "" && (*web || *address != "")) || (*input == "" && (*correct || *record != "")) || (*correct && *record != "") {
		fmt.Fprintln(os.Stderr, "choose one mode: ECU read, -web, or offline -image inspection, correction, or plan comparison")
		os.Exit(2)
	}
	var err error
	if *input != "" {
		err = prepare(*input, *output, *record, *correct)
	} else if *web {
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
