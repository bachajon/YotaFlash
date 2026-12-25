package diagnostics

import (
	"strings"
	"testing"
)

func TestOperationTraceRequiresCompleteLifecycle(t *testing.T) {
	trace := OperationTrace{OperationKey: "p5.active-test.single", Source: "native-capture"}
	for _, phase := range requiredTracePhases {
		trace.Events = append(trace.Events, TraceEvent{Phase: phase, Direction: "ecu", Outcome: "positive", Request: "3e00"})
	}
	if err := trace.Validate(); err != nil {
		t.Fatal(err)
	}
	trace.Events = trace.Events[:len(trace.Events)-1]
	if err := trace.Validate(); err == nil {
		t.Fatal("accepted incomplete operation trace")
	}
}

func TestOperationTraceRejectsUnsafeOrMalformedPayload(t *testing.T) {
	trace := OperationTrace{OperationKey: "p5.active-test.single", Source: "native-capture"}
	for _, phase := range requiredTracePhases {
		trace.Events = append(trace.Events, TraceEvent{Phase: phase, Direction: "ecu", Outcome: "positive", Request: "3e00"})
	}
	trace.Events[2].Request = "not-hex"
	if err := trace.Validate(); err == nil {
		t.Fatal("accepted malformed trace payload")
	}
	trace.Events[2].Request = "3e00"
	trace.Events[2].Phase = "execute-unknown"
	if err := trace.Validate(); err == nil {
		t.Fatal("accepted unknown trace phase")
	}
}

func TestLoadOperationTraceIsStrict(t *testing.T) {
	trace := `{"operation_key":"p5.active-test.single","source":"capture","events":[{"phase":"discover","direction":"tx","request":"3e00","outcome":"positive"},{"phase":"support","direction":"rx","response":"7e00","outcome":"positive"},{"phase":"start","direction":"tx","request":"3101","outcome":"positive"},{"phase":"poll","direction":"rx","response":"7101","outcome":"positive"},{"phase":"stop","direction":"tx","request":"3102","outcome":"positive"},{"phase":"restore","direction":"tx","request":"1001","outcome":"positive"}]}`
	if _, err := LoadOperationTrace(strings.NewReader(trace)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOperationTrace(strings.NewReader(trace + trace)); err == nil {
		t.Fatal("accepted trailing JSON")
	}
	if _, err := LoadOperationTrace(strings.NewReader(strings.Replace(trace, "\"source\":\"capture\"", "\"unexpected\":true", 1))); err == nil {
		t.Fatal("accepted unknown JSON field")
	}
}

func TestOperationTraceBindsToReferenceOperation(t *testing.T) {
	trace := OperationTrace{OperationKey: "p5.active-test.single", Source: "capture"}
	for _, phase := range requiredTracePhases {
		trace.Events = append(trace.Events, TraceEvent{Phase: phase, Direction: "ecu", Outcome: "positive"})
	}
	operation := Operation{Key: "p5.active-test.single", Executable: false}
	if err := trace.ValidateAgainstOperation(operation); err != nil {
		t.Fatal(err)
	}
	operation.Key = "p5.active-test.stop"
	if err := trace.ValidateAgainstOperation(operation); err == nil {
		t.Fatal("accepted trace for a different operation")
	}
}
