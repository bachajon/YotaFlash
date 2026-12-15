package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
	"github.com/bachajon/YotaFlash/internal/vecu"
	"github.com/bachajon/YotaFlash/webui"
)

// read dumps a module's flash: the engine ECM's (0x700) or the TCM's (0x701).
func read(address, output string, module ecu.Module, start, end, block int, expected string) error {
	var digest []byte
	if expected != "" {
		var err error
		digest, err = hex.DecodeString(expected)
		if err != nil || len(digest) != sha256.Size {
			return fmt.Errorf("expected SHA-256 must be 64 hex characters")
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	if end == 0 {
		end, err = ecu.DetectModuleSize(ctx, link, module)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Detected %s flash size: %#x bytes\n", module.Label(), end)
	}
	data, err := ecu.DumpModule(ctx, link, module, start, end, block, func(done, total int, rate float64) {
		fmt.Fprintf(os.Stderr, "\r%d / %d bytes · %.1f KiB/s", done, total, rate)
	})
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if digest != nil {
		actual := sha256.Sum256(data)
		if !bytes.Equal(actual[:], digest) {
			return fmt.Errorf("readback SHA-256 mismatch: got %x, want %x", actual, digest)
		}
	}
	if start == 0 && module.Sized(len(data)) {
		source := "read"
		if address == "sim://" {
			source = "virtual"
		}
		return saveCompletedRead(output, data, module.Name, source)
	}
	return saveImage(output, data)
}

func saveCompletedRead(output string, data []byte, module, source string) error {
	entry, registryErr := registry.SaveBIN(data, filepath.Base(output), source, module)
	if registryErr != nil {
		registryErr = fmt.Errorf("could not save read to Registry: %w", registryErr)
	} else {
		fmt.Fprintf(os.Stderr, "Saved to Registry (%s)\n", entry.SHA256)
	}
	return errors.Join(registryErr, saveImage(output, data))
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

func serve(port int, transport string, openUI bool) error {
	if os.Getenv("YOTAFLASH_CUW_DIR") == "" {
		if err := os.MkdirAll(apppaths.CUWDirs()[0], 0700); err != nil {
			fmt.Fprintln(os.Stderr, "Could not create the CUW directory:", err)
		}
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	host := listener.Addr().String()
	url := fmt.Sprintf("http://%s/", host)
	fmt.Printf("YotaFlash at %s\n", url)
	if openUI {
		openBrowser(url)
	}
	server := &http.Server{Handler: webui.NewHandler(host, transport), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// openBrowser opens the system's default web browser at url. Failure is non-fatal: the URL
// is already printed, so the user can open it by hand.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "could not open a browser (%v); open %s manually\n", err, url)
		return
	}
	go cmd.Wait() // reap the launcher without blocking the server
}

// program writes a BIN to the module it belongs to, or applies a CUW update
// (every part, or the one module names). Recovering a CUW writes the decoded
// destination of the part its journal names.
func program(address, input, journal, module string, recover bool) error {
	image, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	var update *ecu.CUWUpdate
	if firmware.IsCUW(image) {
		checked, err := ecu.CheckCUW(image)
		if err == nil {
			checked, err = checked.Select(module)
		}
		if err != nil {
			return err
		}
		update, image = &checked, checked.Parts[0].Image.Data
		if recover {
			target, err := ecu.JournalTarget(journal)
			if err != nil {
				return err
			}
			found := false
			for _, p := range checked.Parts {
				if p.Plan == target {
					image, found = p.Image.Data, true
				}
			}
			if !found {
				return fmt.Errorf("the journal's target %s is not a part of this CUW", target.Calibration)
			}
		}
	} else if module != "" {
		want, err := ecu.ModuleNamed(module)
		if err != nil {
			return err
		}
		if m, err := ecu.ModuleOf(image); err == nil && m.Name != want.Name {
			return fmt.Errorf("%s is a %s image, not %s", firmware.Calibration(image), m.Name, want.Name)
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer func() {
		// Closing the serial adapter after a write has taken minutes; the
		// write itself is over once its result is printed.
		started := time.Now()
		link.Close()
		if took := time.Since(started); took > time.Second {
			fmt.Fprintf(os.Stderr, "Closing the adapter took %v.\n", took.Round(100*time.Millisecond))
		}
	}()
	if recover {
		fmt.Fprintln(os.Stderr, "Listening for a recovery boot. Power on the isolated bench ECM now if it is off.")
	}
	describe := func(module string, plan firmware.Plan, installed string) {
		fmt.Fprintf(os.Stderr, "Adapter %s, %s: installed %s, target %s, image SHA-256 %s\n", address, module, installed, plan.Calibration, plan.SHA256)
		if ecu.IsDowngrade(installed, plan.Calibration) {
			fmt.Fprintf(os.Stderr, "WARNING: calibration downgrade %s -> %s.\n", installed, plan.Calibration)
		}
	}
	askChanges := func(changes []ecu.Change) error {
		for _, c := range changes {
			describe(c.Module, c.Plan, c.Installed)
		}
		return confirmPhrase(recover)
	}
	ask := func(plan firmware.Plan, installed string) error {
		m, _ := ecu.ModuleOf(image)
		describe(m.Name, plan, installed)
		return confirmPhrase(recover)
	}
	phase := func(phase string) { fmt.Fprintln(os.Stderr, phase) }
	if update != nil && !recover {
		if err = ecu.ProgramCUW(ctx, link, address, journal, *update, askChanges, nil, phase, nil); err != nil {
			return err
		}
		fmt.Println("The loaders verified the update and reprogramming ended. Cold boot the ECM and compare a full readback of each updated module to the CUW's destination.")
		return nil
	}
	err = ecu.ProgramBIN(ctx, link, address, journal, image, recover, ask, phase, nil)
	if err != nil {
		return err
	}
	fmt.Println("Loader acknowledged finalization. Cold boot the ECM and compare a full readback to the target.")
	return nil
}

// resetLearned clears the engine's, the transmission's or both modules'
// learned values with Techstream's routines.
func resetLearned(address, which string) error {
	var modules []ecu.Module
	if strings.EqualFold(which, "both") {
		modules = []ecu.Module{ecu.Engine, ecu.Transmission}
	} else {
		m, err := ecu.ModuleNamed(which)
		if err != nil {
			return err
		}
		modules = []ecu.Module{m}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	for _, m := range modules {
		if err := ecu.ResetLearning(ctx, link, m, func(note string) { fmt.Fprintln(os.Stderr, note) }); err != nil {
			return err
		}
		fmt.Printf("%s: learned values reset\n", m.Label())
	}
	return nil
}

// probeLoaders reports each native loader's identity and memory map. The ECM
// then waits in its loaders until it is power-cycled.
func probeLoaders(address, module string) error {
	var requested []ecu.Module
	if module != "" {
		target, err := ecu.ModuleNamed(module)
		if err != nil {
			return err
		}
		requested = []ecu.Module{target}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	reports, err := ecu.ProbeLoaders(ctx, link, func(note string) {
		if note == "security_delay" {
			fmt.Fprintln(os.Stderr, "Security lockout after power-up (7F 27 37); asking again every second for up to 10 s")
		}
	}, requested...)
	if err != nil {
		return err
	}
	var probeErr error
	for _, r := range reports {
		if r.Error != "" {
			fmt.Printf("%s: installed %s: %s\n", r.Module, r.Installed, r.Error)
			probeErr = fmt.Errorf("loader probe incomplete")
			continue
		}
		format := "plaintext ZV"
		if r.Transformed {
			format = "transformed ZV"
		}
		fmt.Printf("%s: loader %s, flash %#06x-%#06x, memory info %s (%s)\n", r.Module, r.Loader, r.Start, r.End, r.MemoryText(), format)
	}
	fmt.Println("The ECM now waits in its loaders: power-cycle it before anything else.")
	return probeErr
}

// confirmPhrase asks for the typed phrase before an erase.
func confirmPhrase(recover bool) error {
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
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "wican" {
		if err := runWiCAN(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "cuw" {
		if err := runCUW(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	address := flag.String("transport", "", "CAN transport (serial://, tcp://, j2534:// or j2534dll://); ?gap=1ms on serial or tcp sets the frame spacing of writes")
	output := flag.String("out", "ecu_dump.bin", "new output file")
	start := flag.Int("start", 0, "first flash offset")
	end := flag.Int("end", 0, "exclusive flash end offset, overrides -size")
	size := flag.String("size", "2M", "flash size: auto, 1.28M, 1.5M or 2M")
	block := flag.Int("block", 250, "maximum bytes per read request (1–250)")
	expected := flag.String("expect-sha256", "", "verify the dump before saving it")
	selftest := flag.Bool("self-test", false, "verify a virtual flash read without hardware")
	probe := flag.Bool("probe", false, "arm a cold-booted ECM, read native loader memory maps (optionally select -module) and stop (nothing is erased)")
	resetLearning := flag.String("reset-learning", "", "clear learned values as Techstream does: engine, transmission or both")
	dryRun := flag.Bool("dry-run", false, "verify every record of the installed image with native 0x17; use -transport and -image, then power-cycle after completion")
	verifyPageList := flag.String("verify-pages", "", "verify selected native 4 KiB records only with 0x17 (comma-separated, e.g. 1,3,0x52,0x1ff); nothing is erased or written")
	patchPageList := flag.String("patch-pages", "", "experimentally erase/write selected native 4 KiB records from -image after verifying them (bench ECM only)")
	patchLoaded := flag.Bool("patch-loaded", false, "with -patch-pages: use the already logged-in loader left by a selected-page probe")
	throughput := flag.Bool("throughput", false, "arm a cold-booted ECM and time verify-only passes (17) of -image, the installed calibration's BIN or CUW (nothing is erased)")
	gaps := flag.String("gaps", defaultGaps, "with -throughput: frame spacings to try, slowest first")
	sample := flag.Int("sample", 24, "with -throughput: records per spacing")
	fullPass := flag.Bool("full", false, "with -throughput: then verify every record at the fastest spacing that passed")
	web := flag.Bool("web", false, "serve the browser UI on loopback")
	port := flag.Int("port", 8765, "web UI port; with -blackbox, the listener port (default 6809, or 3333 for slcan)")
	noBrowser := flag.Bool("no-browser", false, "when serving the UI, do not open a web browser")
	input := flag.String("image", "", "BIN, native ZV or CUW for offline preparation")
	correct := flag.Bool("fix-checksum", false, "write a checksum-corrected copy of -image to -out")
	record := flag.String("check-plan", "", "validate -image against a previously recorded offline plan")
	write := flag.Bool("write", false, "program -image (a BIN, or a CUW update) on an isolated bench ECM")
	recover := flag.Bool("recover", false, "restart a journaled write on the same isolated bench ECM")
	journal := flag.String("journal", "", "interrupted-write journal (default: pending/cli-journal.json in the user data directory)")
	options := imageOptions{}
	flag.StringVar(&options.module, "module", "", "engine or transmission (gearbox, tcm): the module to read or write, or the CUW attachment to select")
	flag.StringVar(&options.calibration, "calibration", "", "select exact calibration ID")
	flag.StringVar(&options.stock, "stock-reference", "", "trusted plaintext BIN to compare against")
	flag.StringVar(&options.reference, "checksum-reference", "", "trusted original BIN or CUW to derive a destination checksum profile")
	flag.BoolVar(&options.adlerOnly, "adler-only", false, "with -fix-checksum, preserve the 16-bit field and repair only Adler-32")
	flag.BoolVar(&options.inspect, "inspect", false, "report image and checksum metadata")
	blackbox := flag.Bool("blackbox", false, "serve a Virtual ECU profile on a network listener or isolated bench adapter")
	mode := flag.String("mode", vecu.ModeJ2534, "with -blackbox: j2534, slcan or adapter (serve an isolated CAN bus via -transport)")
	bind := flag.String("bind", "", "with -blackbox: IPv4 address to listen on (0.0.0.0 for every interface)")
	profile := flag.String("profile", "", "with -blackbox: Virtual ECU profile name (default: the web UI's active profile)")
	capture := flag.String("log", "", "with -blackbox: capture file (default: a new file in the user data directory under logs/)")
	dumpDir := flag.String("capture-bins", "", "with -blackbox: save each completed virtual write as a BIN in this directory")
	mirror := flag.String("mirror", "", "with -blackbox -mode adapter: optional second SLCAN view of the same bus, receive only")
	flag.Parse()
	if *dumpDir != "" && !*blackbox {
		fmt.Fprintln(os.Stderr, "-capture-bins requires -blackbox")
		os.Exit(2)
	}
	if *mirror != "" && (!*blackbox || *mode != vecu.ModeAdapter) {
		fmt.Fprintln(os.Stderr, "-mirror requires -blackbox -mode adapter")
		os.Exit(2)
	}
	if *blackbox {
		listenerPort := 0 // the mode's WiCAN port unless -port is given
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "port" {
				listenerPort = *port
			}
		})
		if *write || *recover || *web || *selftest || *input != "" || (*mode != vecu.ModeAdapter && *address != "") {
			fmt.Fprintln(os.Stderr, "-blackbox runs by itself; a CAN transport requires -mode adapter")
			os.Exit(2)
		}
		cfg := vecu.ListenerConfig{Mode: *mode, Bind: *bind, Port: listenerPort, Profile: *profile, Capture: *capture, Transport: *address, Mirror: *mirror}
		if err := runBlackbox(cfg, *dumpDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *selftest {
		if *write || *recover || *web || *input != "" || *address != "" {
			fmt.Fprintln(os.Stderr, "-self-test runs by itself without hardware")
			os.Exit(2)
		}
		image := ecu.VirtualImage(5003)
		actual, err := ecu.Dump(context.Background(), ecu.NewVirtual(image), 0, len(image), nil)
		if err != nil || !bytes.Equal(image, actual) {
			fmt.Fprintf(os.Stderr, "virtual read self-test failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Virtual ECU self-test passed (%d bytes)\n", len(actual))
		return
	}
	// -module selects the module a read or write targets (and a CUW part); the
	// other image options are offline-only.
	offline := options
	offline.module = ""
	if *resetLearning != "" {
		if *address == "" || *write || *recover || *web || *input != "" || *probe {
			fmt.Fprintln(os.Stderr, "use -reset-learning with -transport alone")
			os.Exit(2)
		}
		if err := resetLearned(*address, *resetLearning); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *verifyPageList != "" {
		if *address == "" || *input == "" || *write || *recover || *web || *probe || *dryRun || *throughput || *patchPageList != "" || *correct || *record != "" || offline != (imageOptions{}) {
			fmt.Fprintln(os.Stderr, "use -verify-pages with -transport and -image (and optionally -module)")
			os.Exit(2)
		}
		if err := verifyPages(*address, *input, options.module, *verifyPageList); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *patchPageList != "" {
		if *address == "" || *input == "" || *write || *recover || *web || *probe || *dryRun || *throughput || *verifyPageList != "" || *correct || *record != "" || offline != (imageOptions{}) {
			fmt.Fprintln(os.Stderr, "use -patch-pages with -transport and -image on an isolated bench ECM")
			os.Exit(2)
		}
		if *patchLoaded && *patchPageList == "" {
			fmt.Fprintln(os.Stderr, "-patch-loaded requires -patch-pages")
			os.Exit(2)
		}
		if err := patchPages(*address, *input, options.module, *patchPageList, *patchLoaded); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *throughput || *dryRun {
		if *address == "" || *input == "" || *write || *recover || *web || *probe || *correct || *record != "" {
			fmt.Fprintln(os.Stderr, "use -throughput with -transport and -image (and optionally -module, -gaps, -sample, -full)")
			os.Exit(2)
		}
		if *dryRun {
			if *throughput {
				fmt.Fprintln(os.Stderr, "select either -dry-run or -throughput")
				os.Exit(2)
			}
			if *gaps == defaultGaps {
				*gaps = "1ms"
			}
			if strings.Contains(*gaps, ",") {
				fmt.Fprintln(os.Stderr, "-dry-run accepts one -gaps spacing")
				os.Exit(2)
			}
			*sample, *fullPass = 0, false
		}
		if err := measureThroughput(*address, *input, options.module, *gaps, *sample, *fullPass); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *probe {
		if *address == "" || *write || *recover || *web || *input != "" {
			fmt.Fprintln(os.Stderr, "use -probe with -transport and optionally -module")
			os.Exit(2)
		}
		if err := probeLoaders(*address, options.module); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *write || *recover {
		if *write == *recover || *input == "" || *address == "" || *web || *correct || *record != "" || offline != (imageOptions{}) {
			fmt.Fprintln(os.Stderr, "use one of -write or -recover with -transport and -image")
			os.Exit(2)
		}
		if *journal == "" {
			dir := filepath.Join(apppaths.Root(), "pending")
			if err := os.MkdirAll(dir, 0700); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			*journal = filepath.Join(dir, "cli-journal.json")
		}
		if err := program(*address, *input, *journal, options.module, *recover); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if (*input != "" && (*web || *address != "")) || (*input == "" && (*correct || *record != "" || offline != (imageOptions{}))) || (*correct && *record != "") || (options.adlerOnly && !*correct) || (options.inspect && (*correct || *record != "")) {
		fmt.Fprintln(os.Stderr, "choose one mode: ECU read, -web, or offline -image inspection, correction, or plan comparison")
		os.Exit(2)
	}
	var err error
	if *input != "" {
		err = prepare(*input, *output, *record, *correct, options)
	} else if *web || *address == "" {
		// -web, or a bare run with no -transport: serve the browser UI (the page starts on
		// the virtual ECU). A read needs an explicit target, so with none we open the UI
		// rather than guessing a WiCAN address and timing out.
		err = serve(*port, *address, !*noBrowser)
	} else {
		module, merr := ecu.ModuleNamed(options.module)
		sized := false
		flag.Visit(func(f *flag.Flag) { sized = sized || f.Name == "size" })
		if !sized && module.Name == ecu.Transmission.Name {
			*size = "1.28M" // the TCM has one flash size
		}
		if *end == 0 {
			*end = map[string]int{"1.28M": 0x140000, "1.5M": 0x180000, "2M": 0x200000}[*size]
		}
		switch {
		case merr != nil:
			err = merr
		case *end == 0 && *size != "auto":
			err = fmt.Errorf("unsupported flash size %q", *size)
		default:
			err = read(*address, *output, module, *start, *end, *block, *expected)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
