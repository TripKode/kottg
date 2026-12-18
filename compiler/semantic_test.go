package compiler

import (
	"fmt"
	"math/big"
	"strings"
	"testing"
)

func analyzeSource(t *testing.T, source string) (*Program, *SemanticAnalyzer, bool) {
	t.Helper()
	parser := NewParser(NewLexer(source))
	program := parser.ParseProgram()
	if errs := parser.Errors(); len(errs) != 0 {
		t.Fatalf("parse failed: %s", strings.Join(errs, "\n"))
	}
	analyzer := NewSemanticAnalyzer()
	ok := analyzer.Analyze(program)
	return program, analyzer, ok
}

func hasEffect(report EffectReport, want Effect) bool {
	for _, effect := range report.Effects {
		if effect == want {
			return true
		}
	}
	return false
}

func hasDiagnostic(analyzer *SemanticAnalyzer, fragment string) bool {
	for _, message := range analyzer.Errors() {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}

func TestInferEffectsIncludesTransitiveEffectsAndUnknownCalls(t *testing.T) {
	source := `contract Effects {
    state:
        count: u256
    event Changed { value: u256 }
    require fn mutator() { self.count += 1 }
    fn nested() -> u256 { return self.count }
    fn all() {
        mutator()
        let old = nested()
        emit Changed { value: old }
        let callResult = ext.call(self.address, "run()", old)
        let created = ext.create("0x00")
        let stake = precompiled.getStake(msg.sender)
        let paid = precompiled.distributeFees(self.address, stake)
        let height = precompiled.beaconHeight()
        let digest = sec.qsh(height)
        self.count += 1
        mystery.execute()
    }
}`
	parser := NewParser(NewLexer(source))
	program := parser.ParseProgram()
	if errs := parser.Errors(); len(errs) != 0 {
		t.Fatalf("parse failed: %s", strings.Join(errs, "\n"))
	}
	var all *EffectReport
	for _, report := range InferEffects(program) {
		if report.Function == "all" {
			copy := report
			all = &copy
		}
	}
	if all == nil {
		t.Fatal("missing effect report for all")
	}
	for _, want := range []Effect{
		EffectStateRead, EffectStateWrite, EffectEventEmit, EffectExternalCall,
		EffectContractCreate, EffectStakingRead, EffectStakingWrite,
		EffectContextRead, EffectUnknown,
	} {
		if !hasEffect(*all, want) {
			t.Errorf("effect report does not contain %q: %v", want, all.Effects)
		}
	}
}

func TestUnsupportedInternalCallIsUnknownAndBlocksView(t *testing.T) {
	source := `contract InternalCalls {
    state:
        value: u256
    fn helper() -> u256 { return self.value }
    view fn inspect() -> u256 { return helper() }
}`
	program, analyzer, ok := analyzeSource(t, source)
	if ok || !hasDiagnostic(analyzer, "forbidden effects") || !hasDiagnostic(analyzer, "unknown") {
		t.Fatalf("unsupported internal call did not block view: %v", analyzer.Errors())
	}
	for _, report := range InferEffects(program) {
		if report.Function == "inspect" && (!hasEffect(report, EffectUnknown) || !hasEffect(report, EffectStateRead)) {
			t.Fatalf("internal call did not preserve unknown and transitive effects: %v", report.Effects)
		}
	}
}

func TestBareStateIdentifiersAreEffectfulAndBlockViewWrites(t *testing.T) {
	source := `contract BareState {
    state:
        count: u256
    view fn read() -> u256 { return count }
    view fn write() { count = 1 }
    view fn increment() { count += 1 }
}`
	program, analyzer, ok := analyzeSource(t, source)
	if ok || !hasDiagnostic(analyzer, "forbidden effects") || !hasDiagnostic(analyzer, "state.write") {
		t.Fatalf("bare state writes unexpectedly passed view analysis: %v", analyzer.Errors())
	}
	reports := InferEffects(program)
	seen := make(map[string]EffectReport, len(reports))
	for _, report := range reports {
		seen[report.Function] = report
	}
	if !hasEffect(seen["read"], EffectStateRead) {
		t.Errorf("bare state read was omitted from effects: %v", seen["read"].Effects)
	}
	if !hasEffect(seen["write"], EffectStateWrite) {
		t.Errorf("bare state assignment was omitted from effects: %v", seen["write"].Effects)
	}
	if !hasEffect(seen["increment"], EffectStateRead) || !hasEffect(seen["increment"], EffectStateWrite) {
		t.Errorf("bare state compound assignment effects missing: %v", seen["increment"].Effects)
	}
	policyDiagnostics := CheckEffectPolicy(reports, EffectsPolicy{Version: 1, Functions: map[string][]Effect{}})
	for _, diagnostic := range policyDiagnostics {
		if diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "BareState.write uses effect state.write") {
			return
		}
	}
	t.Fatalf("closed effect policy did not reject a bare state write: %#v", policyDiagnostics)
}

func TestLocalShadowOfStateIdentifierIsNotAnEffect(t *testing.T) {
	source := `contract LocalShadow {
    state:
        count: u256
    view fn local() -> u256 {
        let mut count = 0
        count = 1
        count += 1
        return count
    }
}`
	program, analyzer, ok := analyzeSource(t, source)
	if !ok {
		t.Fatalf("local variable shadowing state was treated as a state effect: %v", analyzer.Errors())
	}
	for _, report := range InferEffects(program) {
		if report.Function == "local" && (hasEffect(report, EffectStateRead) || hasEffect(report, EffectStateWrite)) {
			t.Fatalf("local shadow produced a false state effect: %v", report.Effects)
		}
	}
}

func TestInitAndModifierEffectsAreReportedTransitively(t *testing.T) {
	source := `contract InitModifier {
    state:
        value: u256
    init() { self.value = msg.value }
    require fn before() { let current = self.value }
    pub fn update() before { self.value = 2 }
}`
	program, analyzer, ok := analyzeSource(t, source)
	if !ok {
		t.Fatalf("unexpected semantic errors: %v", analyzer.Errors())
	}
	reports := InferEffects(program)
	seen := map[string]EffectReport{}
	for _, report := range reports {
		seen[report.Function] = report
	}
	if !hasEffect(seen["init"], EffectStateWrite) || !hasEffect(seen["init"], EffectContextRead) {
		t.Fatalf("initializer effects missing: %v", seen["init"].Effects)
	}
	if !hasEffect(seen["modifier:before"], EffectStateRead) || !hasEffect(seen["update"], EffectStateRead) || !hasEffect(seen["update"], EffectStateWrite) {
		t.Fatalf("modifier effects were not included transitively: modifier=%v update=%v", seen["modifier:before"].Effects, seen["update"].Effects)
	}
	policyDiagnostics := CheckEffectPolicy(reports, EffectsPolicy{Version: 1, Functions: map[string][]Effect{
		"InitModifier.update": {EffectStateWrite},
	}})
	for _, diagnostic := range policyDiagnostics {
		if diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "unknown") {
			return
		}
	}
	// The modifier's state.read is independently subject to its own closed policy entry.
	foundModifierRead := false
	for _, diagnostic := range policyDiagnostics {
		if diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "modifier:before uses effect state.read") {
			foundModifierRead = true
		}
	}
	if !foundModifierRead {
		t.Fatalf("modifier and init effects were not checked against the closed policy: %#v", policyDiagnostics)
	}
}

func TestUnknownEffectsInModifierAndInitFailClosed(t *testing.T) {
	source := `contract UnknownCapabilities {
    fn unsupported() { }
    init() { unsupported() }
    require fn gate() { unsupported() }
    pub fn update() gate { }
}`
	program, _, _ := analyzeSource(t, source)
	reports := InferEffects(program)
	denied := map[string]bool{}
	for _, diagnostic := range CheckEffectPolicy(reports, EffectsPolicy{Version: 1}) {
		if diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "unknown") {
			for _, key := range []string{"UnknownCapabilities.init", "UnknownCapabilities.modifier:gate", "UnknownCapabilities.update"} {
				if strings.Contains(diagnostic.Message, key) {
					denied[key] = true
				}
			}
		}
	}
	for _, key := range []string{"UnknownCapabilities.init", "UnknownCapabilities.modifier:gate", "UnknownCapabilities.update"} {
		if !denied[key] {
			t.Errorf("unknown capability was not denied for %s", key)
		}
	}
}

func TestEffectsPolicyCannotGrantUnknown(t *testing.T) {
	diagnostics := CheckEffectPolicy([]EffectReport{{Contract: "C", Function: "f", Effects: []Effect{EffectUnknown}}}, EffectsPolicy{
		Version: 1, Functions: map[string][]Effect{"C.f": {EffectUnknown}},
	})
	unknownGrantRejected := false
	unknownUseRejected := false
	for _, diagnostic := range diagnostics {
		unknownGrantRejected = unknownGrantRejected || diagnostic.Code == "policy.unknown-not-grantable"
		unknownUseRejected = unknownUseRejected || (diagnostic.Code == "policy.effect-not-allowed" && strings.Contains(diagnostic.Message, "unknown"))
	}
	if !unknownGrantRejected || !unknownUseRejected {
		t.Fatalf("unknown effect was grantable under policy: %#v", diagnostics)
	}
}

func TestViewRejectsAllMutatingAndUnclassifiedEffects(t *testing.T) {
	cases := []struct {
		name, body, modifier, effect string
	}{
		{name: "direct assignment", body: "self.count = 1", effect: "state.write"},
		{name: "compound assignment", body: "self.count += 1", effect: "state.write"},
		{name: "event emit", body: "emit Changed { value: self.count }", effect: "event.emit"},
		{name: "external call", body: `let value = ext.call(self.address, "run()")`, effect: "external.call"},
		{name: "contract create", body: `let value = ext.create("0x00")`, effect: "contract.create"},
		{name: "staking write", body: "let value = precompiled.distributeFees(self.address, 1)", effect: "staking.write"},
		{name: "unclassified precompile", body: "let value = precompiled.mystery()", effect: "unknown"},
		{name: "unknown call", body: "mystery.execute()", effect: "unknown"},
		{name: "modifier mutation", body: "return self.count", modifier: " mutator", effect: "state.write"},
		{name: "indirect mutation", body: "writeCount()\nreturn self.count", effect: "state.write"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix := ""
			if tc.modifier != "" {
				prefix = "require fn mutator() { self.count += 1 }\n"
			}
			if tc.name == "indirect mutation" {
				prefix = "fn writeCount() { self.count += 1 }\n"
			}
			source := "contract ViewSafety {\n" +
				"state:\n    count: u256\n" +
				"event Changed { value: u256 }\n" + prefix +
				"view fn inspect() -> u256" + tc.modifier + " {\n" + tc.body + "\n}\n}"
			_, analyzer, ok := analyzeSource(t, source)
			if ok {
				t.Fatal("unsafe view unexpectedly passed semantic analysis")
			}
			if !hasDiagnostic(analyzer, "forbidden effects") || !hasDiagnostic(analyzer, tc.effect) {
				t.Fatalf("expected forbidden %s diagnostic, got %v", tc.effect, analyzer.Errors())
			}
		})
	}
}

func TestViewAllowsReadOnlyEffectsAndRevert(t *testing.T) {
	source := `contract ReadOnly {
    state:
        count: u256
    view fn inspect() -> u256 {
        require(msg.sender != 0, "sender required")
        let stake = precompiled.getStake(msg.sender)
        if stake > 0 { return self.count }
        revert("no stake")
    }
}`
	_, analyzer, ok := analyzeSource(t, source)
	if !ok {
		t.Fatalf("read-only view rejected: %v", analyzer.Errors())
	}
	for _, report := range analyzer.Effects() {
		if report.Function != "inspect" {
			continue
		}
		if !hasEffect(report, EffectStateRead) || !hasEffect(report, EffectContextRead) || !hasEffect(report, EffectStakingRead) {
			t.Fatalf("missing allowed read effect: %v", report.Effects)
		}
		return
	}
	t.Fatal("missing effect report for inspect")
}

func TestViewRejectsIndexedStateMutation(t *testing.T) {
	cases := []string{
		"self.balances[who] = 1",
		"self.balances[who] += 1",
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			source := `contract IndexedView {
    state:
        balances: map[address,u256]
    view fn mutate(who: address) {
        ` + body + `
    }
}`
			_, analyzer, ok := analyzeSource(t, source)
			if ok || !hasDiagnostic(analyzer, "state.write") {
				t.Fatalf("indexed write in view was not rejected: %v", analyzer.Errors())
			}
		})
	}
}

func TestTypesRequireExactNamedTypesAndAllowFittingLiterals(t *testing.T) {
	cases := []struct {
		name, body string
		wantOK     bool
	}{
		{name: "u64 literal", body: "self.small = 18446744073709551615", wantOK: true},
		{name: "u64 overflow literal", body: "self.small = 18446744073709551616"},
		{name: "different numeric widths", body: "self.small = wide", wantOK: false},
		{name: "address zero sentinel", body: "require(self.owner != 0, \"zero\")", wantOK: true},
		{name: "address and number", body: "require(self.owner == wide, \"mismatch\")"},
		{name: "explicit address cast", body: "let owner = wide as address", wantOK: true},
		{name: "address to numeric explicit cast", body: "let numeric = self.owner as u256", wantOK: true},
		{name: "hash to address explicit cast", body: "let identity = (wide as hash) as address", wantOK: true},
		{name: "explicit width cast", body: "self.small = wide as u64", wantOK: true},
		{name: "mixed width arithmetic", body: "let result = small + wide"},
		{name: "invalid bool cast", body: "let result = wide as bool"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := "contract StrictTypes {\n" +
				"state:\n    small: u64\n    owner: address\n" +
				"pub fn check(small: u64, wide: u256) {\n" + tc.body + "\n}\n}"
			_, analyzer, ok := analyzeSource(t, source)
			if ok != tc.wantOK {
				t.Fatalf("Analyze() = %t, want %t; diagnostics: %v", ok, tc.wantOK, analyzer.Errors())
			}
		})
	}
}

func TestUnsignedLiteralBoundsAcrossWidths(t *testing.T) {
	for _, bits := range []uint{8, 16, 32, 64, 128} {
		t.Run(fmt.Sprintf("u%d", bits), func(t *testing.T) {
			max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), bits), big.NewInt(1))
			maxPlusOne := new(big.Int).Add(new(big.Int).Set(max), big.NewInt(1))
			check := func(value string) (*SemanticAnalyzer, bool) {
				source := fmt.Sprintf("contract Bounds { state: value: u%d pub fn set() { self.value = %s } }", bits, value)
				_, analyzer, ok := analyzeSource(t, source)
				return analyzer, ok
			}
			if _, ok := check(max.String()); !ok {
				t.Fatalf("maximum u%d literal was rejected", bits)
			}
			if analyzer, ok := check(maxPlusOne.String()); ok || !hasDiagnostic(analyzer, "cannot assign") {
				t.Fatalf("u%d overflow literal was accepted or lacked a diagnostic: %v", bits, analyzer.Errors())
			}
		})
	}
}

func TestExplicitUnsignedCastsAcrossWidths(t *testing.T) {
	for _, typeName := range []string{"u8", "u16", "u32", "u64", "u128", "u256"} {
		t.Run(typeName, func(t *testing.T) {
			source := "contract Casts { pub fn narrow(value: u256) -> " + typeName + " { return value as " + typeName + " } }"
			_, analyzer, ok := analyzeSource(t, source)
			if !ok {
				t.Fatalf("explicit cast to %s failed: %v", typeName, analyzer.Errors())
			}
		})
	}
}

func TestNarrowUnsignedTypesGenerateRuntimeRangeChecks(t *testing.T) {
	for _, typeName := range []string{"u8", "u16", "u32", "u64", "u128"} {
		t.Run(typeName, func(t *testing.T) {
			source := "contract Narrow { state: value: " + typeName + " pub fn set(input: " + typeName + ") { self.value = input } }"
			parser := NewParser(NewLexer(source))
			program := parser.ParseProgram()
			if errs := parser.Errors(); len(errs) != 0 {
				t.Fatalf("parse failed: %s", strings.Join(errs, "\n"))
			}
			analyzer := NewSemanticAnalyzer()
			if !analyzer.Analyze(program) {
				t.Fatalf("semantic analysis failed: %v", analyzer.Errors())
			}
			generator := NewBytecodeGenerator()
			if _, err := generator.Generate(program); err != nil {
				t.Fatalf("bytecode generation failed: %v", err)
			}
			if !strings.Contains(generator.Disassemble(), "GT") {
				t.Fatalf("%s parameter/assignment generated no range check", typeName)
			}
		})
	}
}

func TestSignedIntegerTypesFailClosed(t *testing.T) {
	source := `contract Signed {
    pub fn set(value: i8) -> i8 { return value }
}`
	_, analyzer, ok := analyzeSource(t, source)
	if ok || !hasDiagnostic(analyzer, "unsupported or invalid parameter type") || !hasDiagnostic(analyzer, "unsupported or invalid return type") {
		t.Fatalf("unsupported signed type was not rejected clearly: %v", analyzer.Errors())
	}
}

func TestParserPreservesStatementSpans(t *testing.T) {
	source := `contract Positioned {
    state:
        count: u256
    fn update() {
        self.count += 1
    }
}`
	parser := NewParser(NewLexer(source))
	program := parser.ParseProgram()
	if errs := parser.Errors(); len(errs) != 0 {
		t.Fatalf("parse failed: %s", strings.Join(errs, "\n"))
	}
	stmt := program.Contracts[0].Functions[0].Body.Statements[0]
	span, ok := program.SpanOf(stmt)
	if !ok {
		t.Fatal("statement has no recorded source span")
	}
	if span.Start.Line != 5 || span.Start.Column != 9 {
		t.Fatalf("statement starts at %d:%d, want 5:9", span.Start.Line, span.Start.Column)
	}
	compound, ok := stmt.(*CompoundAssignStmt)
	if !ok {
		t.Fatalf("expected compound assignment, got %T", stmt)
	}
	targetSpan, ok := program.SpanOf(compound.Target)
	if !ok || targetSpan.Start.Line != 5 || targetSpan.Start.Column != 9 || targetSpan.End.Column != 19 {
		t.Fatalf("member expression span is incomplete: %#v, present=%t", targetSpan, ok)
	}
}

func TestSemanticDiagnosticsCarryCodeAndSourceSpan(t *testing.T) {
	source := `contract Positioned {
    state:
        count: u256
    view fn update() {
        self.count = true
    }
}`
	_, analyzer, ok := analyzeSource(t, source)
	if ok {
		t.Fatal("invalid view unexpectedly passed semantic analysis")
	}
	var foundType, foundEffect bool
	for _, diagnostic := range analyzer.Diagnostics() {
		switch diagnostic.Code {
		case "semantic.type":
			foundType = diagnostic.Span != nil && diagnostic.Span.Start.Line == 5
		case "semantic.effect":
			foundEffect = diagnostic.Span != nil && diagnostic.Span.Start.Line == 4
		}
	}
	if !foundType || !foundEffect {
		t.Fatalf("expected located type and effect diagnostics, got %#v", analyzer.Diagnostics())
	}
}

func TestParserDiagnosticsAreStructuredAndLocated(t *testing.T) {
	parser := NewParser(NewLexer("contract Broken {\n fn f( {\n}"))
	parser.ParseProgram()
	diagnostics := parser.Diagnostics()
	if len(diagnostics) == 0 {
		t.Fatal("expected parse diagnostics")
	}
	if diagnostics[0].Code == "" || diagnostics[0].Severity != "error" || diagnostics[0].Span == nil {
		t.Fatalf("diagnostic is missing structured location: %#v", diagnostics[0])
	}
}
