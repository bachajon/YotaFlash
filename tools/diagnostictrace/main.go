package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
)

func main() {
	path := flag.String("trace", "", "operation trace JSON file")
	flag.Parse()
	if *path == "" {
		fail("-trace is required")
	}
	file, err := os.Open(*path)
	if err != nil {
		fail("open trace: %v", err)
	}
	defer file.Close()
	trace, err := diagnostics.LoadOperationTrace(file)
	if err != nil {
		fail("invalid trace: %v", err)
	}
	registry, err := diagnostics.Operations()
	if err != nil {
		fail("load operation registry: %v", err)
	}
	var operation *diagnostics.Operation
	for i := range registry.Operations {
		if registry.Operations[i].Key == trace.OperationKey {
			operation = &registry.Operations[i]
			break
		}
	}
	if operation == nil {
		fail("operation %q is not in the reference registry", trace.OperationKey)
	}
	if err := trace.ValidateAgainstOperation(*operation); err != nil {
		fail("trace does not match registry: %v", err)
	}
	out, err := json.MarshalIndent(struct {
		OperationKey string `json:"operation_key"`
		Source       string `json:"source"`
		Events       int    `json:"events"`
		Validated    bool   `json:"validated"`
	}{trace.OperationKey, trace.Source, len(trace.Events), true}, "", "  ")
	if err != nil {
		fail("encode result: %v", err)
	}
	fmt.Println(string(out))
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
