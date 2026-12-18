package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kodechain/kottg/compiler"
)

func invokeCheckJSON(t *testing.T, source string, extraArgs ...string) (int, checkResult) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "check.kg")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = write
	args := append([]string{"--json"}, extraArgs...)
	args = append(args, path)
	code := runCheck(args)
	_ = write.Close()
	os.Stdout = previous
	output, err := io.ReadAll(read)
	_ = read.Close()
	if err != nil {
		t.Fatal(err)
	}
	var result checkResult
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid JSON output %q: %v", output, err)
	}
	return code, result
}

func TestCheckJSONAcceptsValidSource(t *testing.T) {
	code, result := invokeCheckJSON(t, `contract Good { view fn read() -> u256 { return 1 } }`)
	if code != 0 || !result.OK || len(result.Diagnostics) != 0 {
		t.Fatalf("unexpected check result: code=%d result=%#v", code, result)
	}
	if result.SchemaVersion != 2 || result.BytecodeSize == nil || *result.BytecodeSize <= 0 {
		t.Fatalf("missing schema version or compiled bytecode size: %#v", result)
	}
	if result.GasEstimate == nil || result.GasEstimate.Status != "unknown" || result.GasEstimate.Reason == "" {
		t.Fatalf("gas estimate must be explicit and fail closed: %#v", result.GasEstimate)
	}
	if len(result.Effects) != 1 || result.Effects[0].Contract != "Good" || result.Effects[0].Function != "read" {
		t.Fatalf("check JSON omitted per-function effects: %#v", result.Effects)
	}
	if len(result.Effects[0].FunctionHash) != 64 || result.Effects[0].FunctionHashAlgorithm != "sha256" || result.Effects[0].FunctionHashKind != "canonical-ast-v1" {
		t.Fatalf("check JSON omitted canonical function hash metadata: %#v", result.Effects[0])
	}
	if result.Effects[0].BytecodeSize == nil || *result.Effects[0].BytecodeSize <= 0 || result.Effects[0].GasEstimate == nil || result.Effects[0].GasEstimate.Status != "unknown" || result.Effects[0].Delta == nil || result.Effects[0].Delta.Status != "not_compared" {
		t.Fatalf("per-function JSON lacks size, gas, or delta metadata: %#v", result.Effects[0])
	}
}

func TestCheckJSONBaselineReportsFunctionDeltas(t *testing.T) {
	baselineSource := `contract Delta {
    state:
        value: u256
    view fn inspect() -> u256 { return self.value }
    pub fn removed() { }
}`
	_, baseline := invokeCheckJSON(t, baselineSource)
	if !baseline.OK {
		t.Fatalf("baseline check failed: %#v", baseline)
	}
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")
	encoded, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselinePath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	currentSource := `contract Delta {
    state:
        value: u256
    pub fn inspect() { self.value = 1 }
    pub fn added() { self.value = 2 }
}`
	code, current := invokeCheckJSON(t, currentSource, "--baseline", baselinePath)
	if code != 0 || !current.OK || current.Baseline != baselinePath {
		t.Fatalf("baseline comparison failed: code=%d result=%#v", code, current)
	}
	var inspectDelta *compiler.FunctionDelta
	var addedDelta *compiler.FunctionDelta
	for _, report := range current.Effects {
		switch report.Function {
		case "inspect":
			inspectDelta = report.Delta
		case "added":
			addedDelta = report.Delta
		}
	}
	if inspectDelta == nil || inspectDelta.BytecodeSizeChange == nil || len(inspectDelta.EffectsAdded) != 1 || inspectDelta.EffectsAdded[0] != compiler.EffectStateWrite || len(inspectDelta.EffectsRemoved) != 1 || inspectDelta.EffectsRemoved[0] != compiler.EffectStateRead {
		t.Fatalf("existing function delta is incomplete: %#v", inspectDelta)
	}
	if inspectDelta.HashStatus != "compared" || inspectDelta.FunctionHashChanged == nil || !*inspectDelta.FunctionHashChanged {
		t.Fatalf("function logic change was not detected by hash: %#v", inspectDelta)
	}
	if addedDelta == nil || !addedDelta.Added {
		t.Fatalf("added function was not identified: %#v", addedDelta)
	}
	if len(current.RemovedFunctions) != 1 || current.RemovedFunctions[0].Function != "removed" {
		t.Fatalf("removed function was not identified: %#v", current.RemovedFunctions)
	}
}

func TestCheckJSONDetectsSameSizeSameEffectsCodeChange(t *testing.T) {
	baseSource := `contract Fingerprint { view fn read(input: u256) -> u256 { return input + 1 } }`
	_, baseline := invokeCheckJSON(t, baseSource)
	if !baseline.OK || len(baseline.Effects) != 1 {
		t.Fatalf("baseline check failed: %#v", baseline)
	}
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")
	encoded, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselinePath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	changedSource := `contract Fingerprint { view fn read(input: u256) -> u256 { return input + 2 } }`
	code, current := invokeCheckJSON(t, changedSource, "--baseline", baselinePath)
	if code != 0 || !current.OK || len(current.Effects) != 1 {
		t.Fatalf("changed function check failed: code=%d result=%#v", code, current)
	}
	oldReport, newReport := baseline.Effects[0], current.Effects[0]
	if *oldReport.BytecodeSize != *newReport.BytecodeSize || len(oldReport.Effects) != len(newReport.Effects) {
		t.Fatalf("fixture must preserve bytecode size and effects: old=%#v new=%#v", oldReport, newReport)
	}
	delta := newReport.Delta
	if delta == nil || delta.HashStatus != "compared" || delta.FunctionHashChanged == nil || !*delta.FunctionHashChanged {
		t.Fatalf("same-size logic change was not identified: %#v", delta)
	}
}

func TestCheckJSONFunctionHashIgnoresFormatting(t *testing.T) {
	compact := `contract Stable { view fn read(input: u256) -> u256 { return input + 1 } }`
	formatted := `contract Stable {
    view fn read(input: u256) -> u256 {
        return input + 1
    }
}`
	_, compactResult := invokeCheckJSON(t, compact)
	_, formattedResult := invokeCheckJSON(t, formatted)
	if compactResult.Effects[0].FunctionHash != formattedResult.Effects[0].FunctionHash {
		t.Fatalf("formatting changed function hash: %s != %s", compactResult.Effects[0].FunctionHash, formattedResult.Effects[0].FunctionHash)
	}
}

func TestCheckJSONReadsSchemaV1BaselineWithoutHash(t *testing.T) {
	source := `contract Legacy { view fn read() -> u256 { return 1 } }`
	_, baseline := invokeCheckJSON(t, source)
	baseline.SchemaVersion = 1
	for i := range baseline.Effects {
		baseline.Effects[i].FunctionHash = ""
		baseline.Effects[i].FunctionHashAlgorithm = ""
		baseline.Effects[i].FunctionHashKind = ""
		if baseline.Effects[i].Delta != nil {
			baseline.Effects[i].Delta.HashStatus = ""
			baseline.Effects[i].Delta.PreviousFunctionHash = ""
			baseline.Effects[i].Delta.FunctionHashChanged = nil
		}
	}
	baselinePath := filepath.Join(t.TempDir(), "baseline-v1.json")
	encoded, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselinePath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	code, current := invokeCheckJSON(t, source, "--baseline", baselinePath)
	if code != 0 || !current.OK || current.SchemaVersion != 2 {
		t.Fatalf("schema v1 baseline was not accepted: code=%d result=%#v", code, current)
	}
	delta := current.Effects[0].Delta
	if delta == nil || delta.HashStatus != "unavailable" || delta.FunctionHashChanged != nil {
		t.Fatalf("legacy hash comparison was not clearly marked unavailable: %#v", delta)
	}
}

func TestCheckJSONAppliesClosedEffectsPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "effects.json")
	policy := `{"version":1,"functions":{"Policy.set":[]}}`
	if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	source := `contract Policy {
    state:
        value: u256
    fn set() { self.value = 1 }
}`
	code, result := invokeCheckJSON(t, source, "--effects-policy", path)
	if code == 0 || result.OK {
		t.Fatalf("effects policy unexpectedly accepted state.write: %#v", result)
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "policy.effect-not-allowed" {
			if diagnostic.Span == nil || diagnostic.Span.Start.Line != 4 {
				t.Fatalf("policy diagnostic missing declaration span: %#v", diagnostic)
			}
			return
		}
	}
	t.Fatalf("missing policy.effect-not-allowed: %#v", result.Diagnostics)
}

func TestCheckJSONUnknownCallFailsClosedUnderPolicy(t *testing.T) {
	policyPath := filepath.Join(t.TempDir(), "effects.json")
	policy := `{"version":1,"functions":{"Unknown.inspect":[]}}`
	if err := os.WriteFile(policyPath, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	source := `contract Unknown {
    fn helper() { }
    view fn inspect() { helper() }
}`
	code, result := invokeCheckJSON(t, source, "--effects-policy", policyPath)
	if code == 0 || result.OK {
		t.Fatalf("unsupported internal call passed view and effects policy: %#v", result)
	}
	foundUnknown := false
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "semantic.effect" && diagnostic.Span != nil {
			foundUnknown = true
		}
	}
	for _, report := range result.Effects {
		if report.Function == "inspect" && report.GasEstimate != nil && report.GasEstimate.Status == "unknown" && report.Delta != nil {
			for _, effect := range report.Effects {
				foundUnknown = foundUnknown || effect == compiler.EffectUnknown
			}
		}
	}
	if !foundUnknown {
		t.Fatalf("unknown effect lacked a located view diagnostic/effect report: %#v", result)
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "unknown") {
			return
		}
	}
	t.Fatalf("unknown effect did not fail closed under policy: %#v", result.Diagnostics)
}

func TestCheckJSONReportsUnsupportedInternalCallAsBackendError(t *testing.T) {
	source := `contract InternalCall {
    fn helper() { }
    pub fn callHelper() { helper() }
}`
	code, result := invokeCheckJSON(t, source)
	if code == 0 || result.OK {
		t.Fatalf("unsupported internal call unexpectedly compiled: %#v", result)
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "backend.codegen" && strings.Contains(diagnostic.Message, "llamadas internas") {
			return
		}
	}
	t.Fatalf("unsupported internal call lacked a backend diagnostic: %#v", result.Diagnostics)
}

func TestCheckJSONReturnsLocatedSemanticDiagnostics(t *testing.T) {
	source := `contract Bad {
    state:
        value: u256
    view fn write() {
        self.value += 1
    }
}`
	code, result := invokeCheckJSON(t, source)
	if code == 0 || result.OK || len(result.Diagnostics) == 0 {
		t.Fatalf("invalid source unexpectedly passed: code=%d result=%#v", code, result)
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "semantic.effect" {
			if diagnostic.File == "" || diagnostic.Span == nil || diagnostic.Span.Start.Line != 4 {
				t.Fatalf("effect diagnostic lacks file/span: %#v", diagnostic)
			}
			return
		}
	}
	t.Fatalf("missing semantic.effect diagnostic: %#v", result.Diagnostics)
}
