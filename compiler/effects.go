package compiler

import "sort"

// Effect names the externally observable capabilities used by a function.
// Effects are compile-time policy metadata; the VM still enforces its own
// execution rules.
type Effect string

const (
	EffectStateRead      Effect = "state.read"
	EffectStateWrite     Effect = "state.write"
	EffectEventEmit      Effect = "event.emit"
	EffectExternalCall   Effect = "external.call"
	EffectContractCreate Effect = "contract.create"
	EffectStakingRead    Effect = "staking.read"
	EffectStakingWrite   Effect = "staking.write"
	EffectContextRead    Effect = "context.read"
	EffectUnknown        Effect = "unknown"
)

// EffectReport contains the inferred, transitive effects of one declaration.
type EffectReport struct {
	Contract              string         `json:"contract"`
	Function              string         `json:"function"`
	Effects               []Effect       `json:"effects"`
	Span                  *SourceSpan    `json:"span,omitempty"`
	FunctionHash          string         `json:"functionHash,omitempty"`
	FunctionHashAlgorithm string         `json:"functionHashAlgorithm,omitempty"`
	FunctionHashKind      string         `json:"functionHashKind,omitempty"`
	BytecodeSize          *int           `json:"bytecodeSize"`
	GasEstimate           *GasEstimate   `json:"gasEstimate,omitempty"`
	Delta                 *FunctionDelta `json:"delta,omitempty"`
}

type GasEstimate struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type FunctionDelta struct {
	Status               string   `json:"status"`
	Added                bool     `json:"added,omitempty"`
	HashStatus           string   `json:"hashStatus,omitempty"`
	PreviousFunctionHash string   `json:"previousFunctionHash,omitempty"`
	FunctionHashChanged  *bool    `json:"functionHashChanged,omitempty"`
	PreviousBytecodeSize *int     `json:"previousBytecodeSize,omitempty"`
	BytecodeSizeChange   *int     `json:"bytecodeSizeChange,omitempty"`
	EffectsAdded         []Effect `json:"effectsAdded"`
	EffectsRemoved       []Effect `json:"effectsRemoved"`
}

// EffectsPolicy defines the maximum effects permitted for each declaration.
// Missing declarations have an empty capability set.
type EffectsPolicy struct {
	Version   int                 `json:"version"`
	Functions map[string][]Effect `json:"functions"`
}

type effectNode struct {
	contract string
	name     string
	local    map[Effect]bool
	edges    map[string]bool
	locals   []map[string]bool
}

type effectAnalyzer struct {
	contract  *ContractDecl
	state     map[string]bool
	functions map[string]string
	modifiers map[string]string
	nodes     map[string]*effectNode
}

// InferEffects calculates direct and transitive effects for every function,
// init block, and modifier. Calls between declarations are resolved to a
// fixed point, including recursive call graphs.
func InferEffects(program *Program) []EffectReport {
	if program == nil {
		return nil
	}
	var reports []EffectReport
	for _, contract := range program.Contracts {
		reports = append(reports, inferContractEffects(program, contract)...)
	}
	sort.Slice(reports, func(i, j int) bool {
		if reports[i].Contract == reports[j].Contract {
			return reports[i].Function < reports[j].Function
		}
		return reports[i].Contract < reports[j].Contract
	})
	return reports
}

func inferContractEffects(program *Program, contract *ContractDecl) []EffectReport {
	if contract == nil {
		return nil
	}
	a := &effectAnalyzer{
		contract:  contract,
		state:     make(map[string]bool),
		functions: make(map[string]string),
		modifiers: make(map[string]string),
		nodes:     make(map[string]*effectNode),
	}
	if contract.State != nil {
		for _, state := range contract.State.Variables {
			a.state[state.Name] = true
		}
	}
	for _, fn := range contract.Functions {
		id := "fn:" + fn.Name
		a.functions[fn.Name] = id
		a.nodes[id] = a.newNode(fn.Name)
	}
	for _, modifier := range contract.Modifiers {
		id := "modifier:" + modifier.Name
		a.modifiers[modifier.Name] = id
		a.nodes[id] = a.newNode("modifier:" + modifier.Name)
	}
	if contract.Init != nil {
		a.nodes["init"] = a.newNode("init")
	}

	for _, fn := range contract.Functions {
		node := a.nodes[a.functions[fn.Name]]
		node.pushLocals()
		for _, param := range fn.Parameters {
			node.declareLocal(param.Name)
		}
		for _, modifier := range fn.Modifiers {
			if target, ok := a.modifiers[modifier]; ok {
				node.edges[target] = true
			} else {
				node.local[EffectUnknown] = true
			}
		}
		a.walkBlock(node, fn.Body)
		node.popLocals()
	}
	for _, modifier := range contract.Modifiers {
		node := a.nodes[a.modifiers[modifier.Name]]
		node.pushLocals()
		a.walkBlock(node, modifier.Body)
		node.popLocals()
	}
	if contract.Init != nil {
		node := a.nodes["init"]
		node.pushLocals()
		for _, param := range contract.Init.Parameters {
			node.declareLocal(param.Name)
		}
		a.walkBlock(node, contract.Init.Body)
		node.popLocals()
	}

	all := make(map[string]map[Effect]bool, len(a.nodes))
	for id, node := range a.nodes {
		all[id] = make(map[Effect]bool, len(node.local))
		for effect := range node.local {
			all[id][effect] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for id, node := range a.nodes {
			for edge := range node.edges {
				for effect := range all[edge] {
					if !all[id][effect] {
						all[id][effect] = true
						changed = true
					}
				}
			}
		}
	}

	var reports []EffectReport
	for _, fn := range contract.Functions {
		report := makeEffectReport(contract.Name, fn.Name, all[a.functions[fn.Name]])
		attachEffectSpan(program, &report, fn)
		reports = append(reports, report)
	}
	for _, modifier := range contract.Modifiers {
		report := makeEffectReport(contract.Name, "modifier:"+modifier.Name, all[a.modifiers[modifier.Name]])
		attachEffectSpan(program, &report, modifier)
		reports = append(reports, report)
	}
	if contract.Init != nil {
		report := makeEffectReport(contract.Name, "init", all["init"])
		attachEffectSpan(program, &report, contract.Init)
		reports = append(reports, report)
	}
	return reports
}

func attachEffectSpan(program *Program, report *EffectReport, node Node) {
	if span, ok := program.SpanOf(node); ok {
		spanCopy := span
		report.Span = &spanCopy
	}
}

// CheckEffectPolicy verifies that inferred capabilities stay within a
// versioned allowlist. Unlisted functions receive no capabilities.
func CheckEffectPolicy(reports []EffectReport, policy EffectsPolicy) []Diagnostic {
	var diagnostics []Diagnostic
	if policy.Version != 1 {
		diagnostics = append(diagnostics, Diagnostic{
			Code: "policy.unsupported-version", Severity: "error",
			Message: "effects policy version must be 1",
		})
	}
	if policy.Functions == nil {
		policy.Functions = map[string][]Effect{}
	}
	valid := map[Effect]bool{
		EffectStateRead: true, EffectStateWrite: true, EffectEventEmit: true,
		EffectExternalCall: true, EffectContractCreate: true,
		EffectStakingRead: true, EffectStakingWrite: true,
		EffectContextRead: true, EffectUnknown: true,
	}
	keys := make([]string, 0, len(policy.Functions))
	for key := range policy.Functions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		for _, effect := range policy.Functions[key] {
			if !valid[effect] {
				diagnostics = append(diagnostics, Diagnostic{
					Code: "policy.unknown-effect", Severity: "error",
					Message: "effects policy for " + key + " names unknown effect " + string(effect),
				})
			} else if effect == EffectUnknown {
				diagnostics = append(diagnostics, Diagnostic{
					Code: "policy.unknown-not-grantable", Severity: "error",
					Message: "effects policy cannot grant unknown effects to " + key,
				})
			}
		}
	}

	seen := make(map[string]bool, len(reports))
	for _, report := range reports {
		key := report.Contract + "." + report.Function
		seen[key] = true
		allowed := make(map[Effect]bool, len(policy.Functions[key]))
		for _, effect := range policy.Functions[key] {
			if effect == EffectUnknown {
				continue
			}
			allowed[effect] = true
		}
		for _, effect := range report.Effects {
			if allowed[effect] {
				continue
			}
			diagnostic := Diagnostic{
				Code: "policy.effect-not-allowed", Severity: "error",
				Message: key + " uses effect " + string(effect) + " outside its policy",
			}
			if report.Span != nil {
				spanCopy := *report.Span
				diagnostic.Span = &spanCopy
			}
			diagnostics = append(diagnostics, diagnostic)
		}
	}
	for _, key := range keys {
		if !seen[key] {
			diagnostics = append(diagnostics, Diagnostic{
				Code: "policy.unknown-function", Severity: "error",
				Message: "effects policy refers to missing declaration " + key,
			})
		}
	}
	return diagnostics
}

func (a *effectAnalyzer) newNode(name string) *effectNode {
	return &effectNode{contract: a.contract.Name, name: name, local: make(map[Effect]bool), edges: make(map[string]bool)}
}

func makeEffectReport(contract, function string, effects map[Effect]bool) EffectReport {
	ordered := make([]Effect, 0, len(effects))
	for effect := range effects {
		ordered = append(ordered, effect)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	return EffectReport{Contract: contract, Function: function, Effects: ordered}
}

func (a *effectAnalyzer) walkBlock(node *effectNode, block *BlockStmt) {
	if block == nil {
		node.local[EffectUnknown] = true
		return
	}
	for _, stmt := range block.Statements {
		a.walkStatement(node, stmt)
	}
}

func (a *effectAnalyzer) walkStatement(node *effectNode, stmt Statement) {
	switch s := stmt.(type) {
	case *BlockStmt:
		node.pushLocals()
		a.walkBlock(node, s)
		node.popLocals()
	case *LetStmt:
		a.walkExpr(node, s.Value)
		node.declareLocal(s.Name)
	case *AssignStmt:
		if a.isStateAccess(node, s.Target) {
			node.local[EffectStateWrite] = true
			a.walkTargetIndices(node, s.Target)
		} else if ident, ok := s.Target.(*Identifier); !ok || !node.isLocal(ident.Name) {
			node.local[EffectUnknown] = true
			a.walkExpr(node, s.Target)
		}
		a.walkExpr(node, s.Value)
	case *CompoundAssignStmt:
		if a.isStateAccess(node, s.Target) {
			node.local[EffectStateRead] = true
			node.local[EffectStateWrite] = true
			a.walkTargetIndices(node, s.Target)
		} else if ident, ok := s.Target.(*Identifier); !ok || !node.isLocal(ident.Name) {
			node.local[EffectUnknown] = true
			a.walkExpr(node, s.Target)
		}
		a.walkExpr(node, s.Value)
	case *ReturnStmt:
		a.walkExpr(node, s.Value)
	case *IfStmt:
		a.walkExpr(node, s.Condition)
		node.pushLocals()
		a.walkBlock(node, s.ThenBranch)
		node.popLocals()
		if s.ElseBranch != nil {
			node.pushLocals()
			a.walkStatement(node, s.ElseBranch)
			node.popLocals()
		}
	case *LoopStmt:
		a.walkExpr(node, s.Start)
		a.walkExpr(node, s.End)
		node.pushLocals()
		node.declareLocal(s.Iterator)
		a.walkBlock(node, s.Body)
		node.popLocals()
	case *WhileStmt:
		a.walkExpr(node, s.Condition)
		node.pushLocals()
		a.walkBlock(node, s.Body)
		node.popLocals()
	case *EmitStmt:
		node.local[EffectEventEmit] = true
		for _, field := range s.Fields {
			a.walkExpr(node, field.Value)
		}
	case *AssertStmt:
		a.walkExpr(node, s.Condition)
		a.walkExpr(node, s.Message)
	case *RequireStmt:
		a.walkExpr(node, s.Condition)
		a.walkExpr(node, s.Message)
	case *RevertStmt:
		a.walkExpr(node, s.Message)
	case *ExprStmt:
		a.walkExpr(node, s.Expr)
	case *MatchStmt:
		a.walkExpr(node, s.Value)
		for _, arm := range s.Arms {
			if arm == nil {
				node.local[EffectUnknown] = true
				continue
			}
			a.walkExpr(node, arm.Pattern)
			node.pushLocals()
			a.walkBlock(node, arm.Body)
			node.popLocals()
		}
	case *BreakStmt, *ContinueStmt:
		// Control flow alone does not create an effect.
	default:
		node.local[EffectUnknown] = true
	}
}

func (a *effectAnalyzer) walkTargetIndices(node *effectNode, target Expression) {
	switch t := target.(type) {
	case *IndexExpr:
		a.walkTargetIndices(node, t.Object)
		a.walkExpr(node, t.Index)
	case *MemberExpr:
		if !a.isStateAccess(node, t) {
			node.local[EffectUnknown] = true
		}
	case *Identifier:
		// The parent assignment already classified this as a bare state slot.
	default:
		node.local[EffectUnknown] = true
	}
}

func (a *effectAnalyzer) walkExpr(node *effectNode, expr Expression) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *MemberExpr:
		if a.isStateAccess(node, e) {
			node.local[EffectStateRead] = true
		} else if a.isContextAccess(e) || a.isSelfContextAccess(e) {
			node.local[EffectContextRead] = true
		} else if a.isUnknownSelfAccess(e) {
			node.local[EffectUnknown] = true
		} else {
			a.walkExpr(node, e.Object)
		}
	case *CallExpr:
		a.walkCall(node, e)
	case *BinaryExpr:
		a.walkExpr(node, e.Left)
		a.walkExpr(node, e.Right)
	case *UnaryExpr:
		a.walkExpr(node, e.Operand)
	case *IndexExpr:
		a.walkExpr(node, e.Object)
		a.walkExpr(node, e.Index)
	case *CastExpr:
		a.walkExpr(node, e.Value)
	case *RangeExpr:
		a.walkExpr(node, e.Start)
		a.walkExpr(node, e.End)
	case *VecLiteral:
		for _, value := range e.Elements {
			a.walkExpr(node, value)
		}
	case *StructLiteral:
		for _, field := range e.Fields {
			if field == nil {
				node.local[EffectUnknown] = true
				continue
			}
			a.walkExpr(node, field.Value)
		}
	case *Identifier:
		if a.state[e.Name] && !node.isLocal(e.Name) {
			node.local[EffectStateRead] = true
		}
	case *IntegerLiteral, *BoolLiteral, *StringLiteral, *AddressLiteral:
		// Literals are effect free.
	default:
		node.local[EffectUnknown] = true
	}
}

func (a *effectAnalyzer) walkCall(node *effectNode, call *CallExpr) {
	for _, arg := range call.Arguments {
		a.walkExpr(node, arg)
	}
	switch fn := call.Function.(type) {
	case *Identifier:
		if target, ok := a.functions[fn.Name]; ok {
			node.edges[target] = true
			// Direct calls are not emitted by the current bytecode backend.
			node.local[EffectUnknown] = true
		} else {
			node.local[EffectUnknown] = true
		}
	case *MemberExpr:
		base, isIdent := fn.Object.(*Identifier)
		if !isIdent {
			a.walkExpr(node, fn.Object)
			node.local[EffectUnknown] = true
			return
		}
		switch base.Name {
		case "ext":
			switch fn.Member {
			case "call":
				node.local[EffectExternalCall] = true
			case "create":
				node.local[EffectContractCreate] = true
			default:
				node.local[EffectUnknown] = true
			}
		case "precompiled":
			switch fn.Member {
			case "getStake", "isValidator", "getValidatorInfo":
				node.local[EffectStakingRead] = true
			case "distributeFees":
				node.local[EffectStakingWrite] = true
			case "beaconRoot", "beaconHeight":
				node.local[EffectContextRead] = true
			default:
				node.local[EffectUnknown] = true
			}
		case "sec":
			if fn.Member != "qsh" {
				node.local[EffectUnknown] = true
			}
		case "self":
			if target, ok := a.functions[fn.Member]; ok {
				node.edges[target] = true
				node.local[EffectUnknown] = true
			} else {
				node.local[EffectUnknown] = true
			}
		case "msg", "block", "tx":
			node.local[EffectContextRead] = true
			node.local[EffectUnknown] = true
		default:
			node.local[EffectUnknown] = true
		}
	default:
		a.walkExpr(node, call.Function)
		node.local[EffectUnknown] = true
	}
}

func (a *effectAnalyzer) isStateAccess(node *effectNode, expr Expression) bool {
	for {
		switch e := expr.(type) {
		case *Identifier:
			return a.state[e.Name] && !node.isLocal(e.Name)
		case *IndexExpr:
			expr = e.Object
		case *MemberExpr:
			if base, ok := e.Object.(*Identifier); ok && base.Name == "self" {
				return a.state[e.Member]
			}
			expr = e.Object
		default:
			return false
		}
	}
}

func (node *effectNode) pushLocals() {
	node.locals = append(node.locals, make(map[string]bool))
}

func (node *effectNode) popLocals() {
	if len(node.locals) > 0 {
		node.locals = node.locals[:len(node.locals)-1]
	}
}

func (node *effectNode) declareLocal(name string) {
	if len(node.locals) == 0 {
		node.pushLocals()
	}
	node.locals[len(node.locals)-1][name] = true
}

func (node *effectNode) isLocal(name string) bool {
	for i := len(node.locals) - 1; i >= 0; i-- {
		if node.locals[i][name] {
			return true
		}
	}
	return false
}

func (a *effectAnalyzer) isContextAccess(expr Expression) bool {
	for {
		switch e := expr.(type) {
		case *MemberExpr:
			if base, ok := e.Object.(*Identifier); ok && (base.Name == "msg" || base.Name == "block" || base.Name == "tx") {
				return true
			}
			expr = e.Object
		case *IndexExpr:
			expr = e.Object
		default:
			return false
		}
	}
}

func (a *effectAnalyzer) isSelfContextAccess(expr Expression) bool {
	member, ok := expr.(*MemberExpr)
	if !ok {
		return false
	}
	base, ok := member.Object.(*Identifier)
	return ok && base.Name == "self" && (member.Member == "address" || member.Member == "balance")
}

func (a *effectAnalyzer) isUnknownSelfAccess(expr Expression) bool {
	for {
		switch e := expr.(type) {
		case *MemberExpr:
			if base, ok := e.Object.(*Identifier); ok && base.Name == "self" {
				return !a.state[e.Member] && e.Member != "address" && e.Member != "balance"
			}
			expr = e.Object
		case *IndexExpr:
			expr = e.Object
		default:
			return false
		}
	}
}
