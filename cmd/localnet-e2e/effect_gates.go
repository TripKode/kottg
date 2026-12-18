package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type effectsPolicy struct {
	Version   int                 `json:"version"`
	Functions map[string][]string `json:"functions"`
}

func runContractEffectMatrix(repoRoot, workDir, kottgExe string) error {
	paths, err := filepath.Glob(filepath.Join(repoRoot, "contracts", "*.kg"))
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no contract sources found for effects matrix")
	}
	requiredEffects := map[string][]string{
		"BeaconAnchor.latestRoot":        {"context.read"},
		"CPV.addLiquidity":               {"context.read", "event.emit", "external.call", "state.read", "state.write"},
		"Crowdfund.donate":               {"context.read", "event.emit", "external.call", "state.read", "state.write"},
		"DonationToken.transferFrom":     {"context.read", "event.emit", "state.read", "state.write"},
		"KLPFactory.createPool":          {"context.read", "contract.create", "external.call", "state.read", "state.write"},
		"Registry.deposit":               {"context.read", "state.read", "state.write"},
		"StakingQuery.getValidatorStake": {"context.read", "event.emit", "staking.read", "state.read", "state.write"},
		"ValueInstrument.mint":           {"context.read", "event.emit", "state.read", "state.write"},
	}
	for _, source := range paths {
		name := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
		checkOut, err := commandOutput(repoRoot, kottgExe, "check", "--json", source)
		if err != nil {
			return fmt.Errorf("%s check --json failed: %w: %s", name, err, checkOut)
		}
		var checked checkResult
		if err := json.Unmarshal(checkOut, &checked); err != nil {
			return fmt.Errorf("%s check JSON is invalid: %w", name, err)
		}
		if !checked.OK || checked.SchemaVersion != 2 || checked.BytecodeSize == nil || *checked.BytecodeSize == 0 || len(checked.Effects) == 0 {
			return fmt.Errorf("%s check report is incomplete: %+v", name, checked)
		}

		policy := effectsPolicy{Version: 1, Functions: make(map[string][]string, len(checked.Effects))}
		for _, report := range checked.Effects {
			declaration := report.Contract + "." + report.Function
			if report.Contract != name || len(report.FunctionHash) != 64 || report.FunctionHashAlgorithm != "sha256" || report.FunctionHashKind != "canonical-ast-v1" || report.GasEstimate == nil || report.GasEstimate.Status != "unknown" {
				return fmt.Errorf("%s.%s is missing check metadata", name, report.Function)
			}
			for _, effect := range report.Effects {
				if effect == "unknown" {
					return fmt.Errorf("%s.%s has an unknown inferred effect", name, report.Function)
				}
			}
			policy.Functions[declaration] = append([]string{}, report.Effects...)
			for _, required := range requiredEffects[declaration] {
				if !containsString(report.Effects, required) {
					return fmt.Errorf("%s.%s is missing required inferred effect %s", name, report.Function, required)
				}
			}
		}
		for declaration := range requiredEffects {
			if !strings.HasPrefix(declaration, name+".") {
				continue
			}
			found := false
			for _, report := range checked.Effects {
				found = found || report.Contract+"."+report.Function == declaration
			}
			if !found {
				return fmt.Errorf("%s check report omitted required declaration %s", name, declaration)
			}
		}

		baselinePath := filepath.Join(workDir, name+"-effects-baseline.json")
		if err := os.WriteFile(baselinePath, checkOut, 0o600); err != nil {
			return err
		}
		baselineOut, err := commandOutput(repoRoot, kottgExe, "check", "--json", "--baseline", baselinePath, source)
		if err != nil {
			return fmt.Errorf("%s hash baseline comparison failed: %w", name, err)
		}
		var compared checkResult
		if err := json.Unmarshal(baselineOut, &compared); err != nil {
			return fmt.Errorf("%s baseline JSON is invalid: %w", name, err)
		}
		for _, report := range compared.Effects {
			if report.Delta == nil || report.Delta.Status != "compared" || report.Delta.HashStatus != "compared" || report.Delta.FunctionHashChanged == nil || *report.Delta.FunctionHashChanged {
				return fmt.Errorf("%s.%s failed its unchanged hash baseline", name, report.Function)
			}
		}

		policyPath := filepath.Join(workDir, name+"-effects-policy.json")
		policyBytes, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		if err := os.WriteFile(policyPath, policyBytes, 0o600); err != nil {
			return err
		}
		policyOut, err := commandOutput(repoRoot, kottgExe, "check", "--json", "--effects-policy", policyPath, source)
		if err != nil {
			return fmt.Errorf("%s exact effects policy was rejected: %w: %s", name, err, policyOut)
		}

		negative := effectsPolicy{Version: policy.Version, Functions: make(map[string][]string, len(policy.Functions))}
		for key, effects := range policy.Functions {
			negative.Functions[key] = append([]string{}, effects...)
		}
		denialTarget := ""
		for _, report := range checked.Effects {
			if len(report.Effects) == 0 {
				continue
			}
			denialTarget = report.Contract + "." + report.Function
			negative.Functions[denialTarget] = append([]string{}, report.Effects[:len(report.Effects)-1]...)
			break
		}
		if denialTarget == "" {
			return fmt.Errorf("%s contains no effectful declaration for negative policy test", name)
		}
		negativeBytes, err := json.Marshal(negative)
		if err != nil {
			return err
		}
		negativePath := filepath.Join(workDir, name+"-denied-effects-policy.json")
		if err := os.WriteFile(negativePath, negativeBytes, 0o600); err != nil {
			return err
		}
		negativeOut, negativeErr := commandOutput(repoRoot, kottgExe, "check", "--json", "--effects-policy", negativePath, source)
		if negativeErr == nil {
			return fmt.Errorf("%s policy accepted removed effect for %s", name, denialTarget)
		}
		var denied checkResult
		if err := json.Unmarshal(negativeOut, &denied); err != nil || denied.OK {
			return fmt.Errorf("%s negative policy returned invalid diagnostics: %s (%v)", name, negativeOut, err)
		}
		foundDenial := false
		for _, diagnostic := range denied.Diagnostics {
			foundDenial = foundDenial || diagnostic.Code == "policy.effect-not-allowed"
		}
		if !foundDenial {
			return fmt.Errorf("%s negative policy did not report policy.effect-not-allowed: %s", name, negativeOut)
		}
		fmt.Printf("PASS effects/policy %s: %d declarations; baseline hashes and allowed/denied policy\n", name, len(checked.Effects))
	}
	return nil
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func runPythonGate(python, repoRoot, path string, env []string) error {
	cmd := exec.Command(python, path)
	cmd.Dir = repoRoot
	cmd.Env = replaceEnv(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
