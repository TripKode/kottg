//go:build windows || linux

// Command localnet-e2e performs a cold Kottg deployment and VM run against an
// isolated KodeChain localnet using disposable localnet identities.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tc_node_validator_v2/security"
)

type nodeProcess struct {
	cmd *exec.Cmd
	log *os.File
}

type checkResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	OK            bool              `json:"ok"`
	BytecodeSize  *int              `json:"bytecodeSize"`
	GasEstimate   *gasEstimate      `json:"gasEstimate"`
	Effects       []effectReport    `json:"effects"`
	Diagnostics   []checkDiagnostic `json:"diagnostics"`
}

type checkDiagnostic struct {
	Code string `json:"code"`
}

type gasEstimate struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type effectReport struct {
	Contract              string         `json:"contract"`
	Function              string         `json:"function"`
	Effects               []string       `json:"effects"`
	FunctionHash          string         `json:"functionHash"`
	FunctionHashAlgorithm string         `json:"functionHashAlgorithm"`
	FunctionHashKind      string         `json:"functionHashKind"`
	BytecodeSize          *int           `json:"bytecodeSize"`
	GasEstimate           *gasEstimate   `json:"gasEstimate"`
	Delta                 *functionDelta `json:"delta"`
}

type functionDelta struct {
	Status              string `json:"status"`
	HashStatus          string `json:"hashStatus"`
	FunctionHashChanged *bool  `json:"functionHashChanged"`
}

type apiResponse struct {
	Success  bool `json:"success"`
	Contract struct {
		Address string `json:"address"`
	} `json:"contract"`
	Execution struct {
		Success    bool   `json:"success"`
		ReturnData string `json:"return_data"`
		Error      string `json:"error"`
	} `json:"execution"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "cold localnet E2E failed:", err)
		os.Exit(1)
	}
}

func run() (resultErr error) {
	repoRoot, err := os.Getwd()
	if err != nil {
		return err
	}
	engineRoot := strings.TrimSpace(os.Getenv("KOTTG_KODECHAIN_DIR"))
	if engineRoot == "" {
		engineRoot = filepath.Join(repoRoot, "..", "kodechain")
	}
	engineRoot, err = filepath.Abs(engineRoot)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(engineRoot, "go.mod")); err != nil {
		return fmt.Errorf("KodeChain engine directory %s is unavailable: %w", engineRoot, err)
	}
	localnetDir := filepath.Join(engineRoot, ".local", "localnet")
	accounts, err := readEnvFile(filepath.Join(localnetDir, "accounts.env"))
	if err != nil {
		return fmt.Errorf("read existing localnet accounts: %w", err)
	}
	for _, key := range []string{
		"LOCALNET_BOOTSTRAP_WALLET", "LOCALNET_FAUCET_PRIVATE_KEY",
		"LOCALNET_DPOS_VALIDATOR_ADDRESS", "LOCALNET_DPOS_VALIDATOR_SEED",
		"LOCALNET_PBFT_VALIDATOR_ADDRESS", "LOCALNET_PBFT_VALIDATOR_SEED",
	} {
		if accounts[key] == "" {
			return fmt.Errorf("localnet accounts file is missing %s", key)
		}
	}

	for _, port := range []string{"8181", "8182", "8184"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return fmt.Errorf("localnet port %s is already in use", port)
		}
	}

	workDir, err := os.MkdirTemp(os.TempDir(), "kottg-localnet-cold-")
	if err != nil {
		return err
	}
	fmt.Println("isolated E2E data:", workDir)
	logsDir := filepath.Join(workDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return err
	}
	job, err := newLocalnetJob()
	if err != nil {
		return fmt.Errorf("create localnet process job: %w", err)
	}
	nodes := make([]nodeProcess, 0, 3)
	defer func() {
		stopNodes(nodes)
		job.Close()
		if err := waitPortsClosed([]int{8181, 8182, 8184}, 8*time.Second); err != nil && resultErr == nil {
			resultErr = err
		}
	}()
	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}
	nodeExe := filepath.Join(workDir, "kodechain-node-validator"+exeSuffix)
	kottgExe := filepath.Join(workDir, "kottg"+exeSuffix)
	if err := runCommand(engineRoot, nil, nil, "go", "build", "-o", nodeExe, "main.go"); err != nil {
		return fmt.Errorf("build KodeChain node: %w", err)
	}
	if err := runCommand(repoRoot, nil, nil, "go", "build", "-o", kottgExe, "."); err != nil {
		return fmt.Errorf("build Kottg: %w", err)
	}

	bootstrapID := accounts["LOCALNET_BOOTSTRAP_WALLET"]
	bootstrapData := filepath.Join(workDir, "bootstrap", bootstrapID)
	bootstrapEnv := []string{"FAUCET_PRIVATE_KEY=" + accounts["LOCALNET_FAUCET_PRIVATE_KEY"]}
	if err := startNode(&nodes, nodeExe, engineRoot, logsDir, "bootstrap",
		[]string{"--network", "localnet", "-bootstrap", "-node_id", bootstrapID,
			"-port", "8184", "-p2p_port", "31403", "-udp_port", "31403",
			"-local-ip", "127.0.0.1", "-data_dir", bootstrapData}, bootstrapEnv, job); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	bootstrapNodes := "enode://" + bootstrapID + "@127.0.0.1:31403?http_port=8184"
	commonValidatorEnv := []string{"BOOTSTRAP_IP=127.0.0.1", "BOOTSTRAP_PORT=8184", "AUTO_REGISTER=true", "AUTO_ACTIVATE=true"}
	dposEnv := append(append([]string(nil), commonValidatorEnv...),
		"FAUCET_PRIVATE_KEY="+accounts["LOCALNET_FAUCET_PRIVATE_KEY"],
		"VALIDATOR_ADDRESS="+accounts["LOCALNET_DPOS_VALIDATOR_ADDRESS"],
		"KODECHAIN_VALIDATOR_WALLET_SEEDS="+accounts["LOCALNET_DPOS_VALIDATOR_SEED"])
	if err := startNode(&nodes, nodeExe, engineRoot, logsDir, "dpos",
		[]string{"--network", "localnet", "-node_id", accounts["LOCALNET_DPOS_VALIDATOR_ADDRESS"],
			"-consensus_type", "DPOS", "-bootstrap-nodes", bootstrapNodes,
			"-port", "8182", "-p2p_port", "31404", "-udp_port", "31404",
			"-local-ip", "127.0.0.1", "-data_dir", filepath.Join(workDir, "dpos", accounts["LOCALNET_DPOS_VALIDATOR_ADDRESS"])}, dposEnv, job); err != nil {
		return err
	}
	pbftEnv := append(append([]string(nil), commonValidatorEnv...),
		"FAUCET_PRIVATE_KEY="+accounts["LOCALNET_FAUCET_PRIVATE_KEY"],
		"VALIDATOR_ADDRESS="+accounts["LOCALNET_PBFT_VALIDATOR_ADDRESS"],
		"KODECHAIN_VALIDATOR_WALLET_SEEDS="+accounts["LOCALNET_PBFT_VALIDATOR_SEED"])
	if err := startNode(&nodes, nodeExe, engineRoot, logsDir, "pbft",
		[]string{"--network", "localnet", "-node_id", accounts["LOCALNET_PBFT_VALIDATOR_ADDRESS"],
			"-consensus_type", "PBFT", "-bootstrap-nodes", bootstrapNodes,
			"-port", "8181", "-p2p_port", "31405", "-udp_port", "31405",
			"-local-ip", "127.0.0.1", "-data_dir", filepath.Join(workDir, "pbft", accounts["LOCALNET_PBFT_VALIDATOR_ADDRESS"])}, pbftEnv, job); err != nil {
		return err
	}
	if err := waitHealthy(nodes, []int{8184, 8182, 8181}, 60*time.Second); err != nil {
		return err
	}
	fmt.Println("PASS localnet cold start: bootstrap/DPoS/PBFT healthy")

	source := filepath.Join(repoRoot, "contracts", "SimpleStorage.kg")
	policy := filepath.Join(repoRoot, "examples", "SimpleStorage.effects.json")
	checkOut, err := commandOutput(repoRoot, kottgExe, "check", "--json", "--effects-policy", policy, source)
	if err != nil {
		return fmt.Errorf("Kottg check JSON: %w: %s", err, checkOut)
	}
	var checked checkResult
	if err := json.Unmarshal(checkOut, &checked); err != nil {
		return fmt.Errorf("check stdout is not clean JSON: %w; output=%q", err, checkOut)
	}
	if !checked.OK || checked.SchemaVersion != 2 || checked.BytecodeSize == nil || *checked.BytecodeSize <= 0 || checked.GasEstimate == nil || checked.GasEstimate.Status != "unknown" || len(checked.Effects) != 7 {
		return fmt.Errorf("check schema/size/gas/effects validation failed: %+v", checked)
	}
	for _, report := range checked.Effects {
		if len(report.FunctionHash) != 64 || report.FunctionHashAlgorithm != "sha256" || report.FunctionHashKind != "canonical-ast-v1" || report.GasEstimate == nil || report.GasEstimate.Status != "unknown" || report.Delta == nil || report.Delta.Status != "not_compared" || report.Delta.HashStatus != "not_compared" {
			return fmt.Errorf("missing function gas/delta metadata for %s", report.Function)
		}
	}
	baselinePath := filepath.Join(workDir, "baseline.json")
	if err := os.WriteFile(baselinePath, checkOut, 0o600); err != nil {
		return err
	}
	baselineOut, err := commandOutput(repoRoot, kottgExe, "check", "--json", "--baseline", baselinePath, source)
	if err != nil {
		return fmt.Errorf("Kottg baseline comparison: %w: %s", err, baselineOut)
	}
	var compared checkResult
	if err := json.Unmarshal(baselineOut, &compared); err != nil {
		return fmt.Errorf("baseline stdout is not clean JSON: %w", err)
	}
	for _, report := range compared.Effects {
		if report.Delta == nil || report.Delta.Status != "compared" || report.Delta.HashStatus != "compared" || report.Delta.FunctionHashChanged == nil || *report.Delta.FunctionHashChanged {
			return fmt.Errorf("missing baseline delta for %s", report.Function)
		}
	}
	fmt.Println("PASS check JSON: schema v2, canonical function hashes, baseline deltas and effect policy")

	bytecodePath := filepath.Join(workDir, "SimpleStorage.bin")
	if _, err := commandOutput(repoRoot, kottgExe, "-input", source, "-output", bytecodePath); err != nil {
		return fmt.Errorf("compile SimpleStorage: %w", err)
	}
	selectors := map[string]string{
		"init":       security.GenerateKSEL8Hex("init(u256)"),
		"set":        security.GenerateKSEL8Hex("set(u256)"),
		"get":        security.GenerateKSEL8Hex("get()"),
		"increment":  security.GenerateKSEL8Hex("increment()"),
		"setU8":      security.GenerateKSEL8Hex("set(u8)"),
		"addToState": security.GenerateKSEL8Hex("addToState(u8)"),
		"localAdd":   security.GenerateKSEL8Hex("localAdd(u8)"),
		"returnAdd":  security.GenerateKSEL8Hex("returnAdd(u8)"),
	}
	creator := accounts["LOCALNET_BOOTSTRAP_WALLET"]
	storageAddress, err := deployContract("http://127.0.0.1:8184", creator, bytecodePath, "KottgColdLocalnet")
	if err != nil {
		return err
	}
	initResult, err := callContract(storageAddress, selectors["init"], creator, word(0))
	if err != nil || !initResult.Execution.Success {
		return fmt.Errorf("SimpleStorage init failed: %v / %s", err, initResult.Execution.Error)
	}
	setResult, err := callContract(storageAddress, selectors["set"], creator, word(42))
	if err != nil || !setResult.Execution.Success {
		return fmt.Errorf("SimpleStorage set(42) failed: %v / %s", err, setResult.Execution.Error)
	}
	getResult, err := callContract(storageAddress, selectors["get"], creator)
	if err != nil || !getResult.Execution.Success || returnWord(getResult) != 42 {
		return fmt.Errorf("SimpleStorage get() did not return 42: %v / %s", err, getResult.Execution.ReturnData)
	}
	incResult, err := callContract(storageAddress, selectors["increment"], creator)
	if err != nil || !incResult.Execution.Success {
		return fmt.Errorf("SimpleStorage increment failed: %v / %s", err, incResult.Execution.Error)
	}
	getResult, err = callContract(storageAddress, selectors["get"], creator)
	if err != nil || !getResult.Execution.Success || returnWord(getResult) != 43 {
		return fmt.Errorf("SimpleStorage get() after increment did not return 43: %v / %s", err, getResult.Execution.ReturnData)
	}
	unauthorized, err := callContract(storageAddress, selectors["set"], "0x"+strings.Repeat("f", 64), word(99))
	if err != nil || unauthorized.Execution.Success {
		return fmt.Errorf("onlyOwner accepted unauthorized localnet caller: %v", err)
	}
	fmt.Println("PASS localnet VM: deploy/init/set/get/increment/get and onlyOwner rejection (42 -> 43)")

	rangeSource := filepath.Join(workDir, "NarrowRange.kg")
	const rangeContract = `contract NarrowRange {
 state:
  value: u8
 pub fn set(input: u8) { self.value = input }
 pub fn addToState(input: u8) { value = input + 1 }
 pub fn localAdd(input: u8) -> u8 {
  let mut local: u8 = input
  local += 1
  return local
 }
 pub fn returnAdd(input: u8) -> u8 { return input + 1 }
 view fn get() -> u8 { return self.value }
}
`
	if err := os.WriteFile(rangeSource, []byte(rangeContract), 0o600); err != nil {
		return err
	}
	rangeBin := filepath.Join(workDir, "NarrowRange.bin")
	if _, err := commandOutput(repoRoot, kottgExe, "-input", rangeSource, "-output", rangeBin); err != nil {
		return fmt.Errorf("compile no-init u8 contract: %w", err)
	}
	rangeAddress, err := deployContract("http://127.0.0.1:8184", creator, rangeBin, "KottgColdU8")
	if err != nil {
		return err
	}
	valid, err := callContract(rangeAddress, selectors["setU8"], creator, word(255))
	if err != nil || !valid.Execution.Success {
		return fmt.Errorf("u8(255) failed: %v / %s", err, valid.Execution.Error)
	}
	overflow, err := callContract(rangeAddress, selectors["setU8"], creator, word(256))
	if err != nil || overflow.Execution.Success {
		return fmt.Errorf("u8(256) did not revert: %v", err)
	}
	rangeGet, err := callContract(rangeAddress, selectors["get"], creator)
	if err != nil || !rangeGet.Execution.Success || returnWord(rangeGet) != 255 {
		return fmt.Errorf("u8 overflow changed stored state: %v / %s", err, rangeGet.Execution.ReturnData)
	}
	stateAddition, err := callContract(rangeAddress, selectors["addToState"], creator, word(254))
	if err != nil || !stateAddition.Execution.Success {
		return fmt.Errorf("u8 state addition to 255 failed: %v / %s", err, stateAddition.Execution.Error)
	}
	stateOverflow, err := callContract(rangeAddress, selectors["addToState"], creator, word(255))
	if err != nil || stateOverflow.Execution.Success {
		return fmt.Errorf("u8 bare state assignment overflow did not revert: %v", err)
	}
	localMaximum, err := callContract(rangeAddress, selectors["localAdd"], creator, word(254))
	if err != nil || !localMaximum.Execution.Success || returnWord(localMaximum) != 255 {
		return fmt.Errorf("u8 local compound addition to 255 failed: %v / %s", err, localMaximum.Execution.Error)
	}
	localOverflow, err := callContract(rangeAddress, selectors["localAdd"], creator, word(255))
	if err != nil || localOverflow.Execution.Success {
		return fmt.Errorf("u8 local compound overflow did not revert: %v", err)
	}
	returnOverflow, err := callContract(rangeAddress, selectors["returnAdd"], creator, word(255))
	if err != nil || returnOverflow.Execution.Success {
		return fmt.Errorf("u8 return expression overflow did not revert: %v", err)
	}
	rangeGet, err = callContract(rangeAddress, selectors["get"], creator)
	if err != nil || !rangeGet.Execution.Success || returnWord(rangeGet) != 255 {
		return fmt.Errorf("u8 operation overflow changed stored state: %v / %s", err, rangeGet.Execution.ReturnData)
	}
	fmt.Println("PASS localnet VM: no-init contract, u8 boundaries, arithmetic/assignment/return overflow reverts without state mutation")
	if runtime.GOOS == "linux" {
		if err := runContractGates(repoRoot, workDir, kottgExe, accounts["LOCALNET_DPOS_VALIDATOR_ADDRESS"]); err != nil {
			return err
		}
	}
	return nil
}

func runContractGates(repoRoot, workDir, kottgExe, dposValidator string) error {
	python, err := exec.LookPath("python3")
	if err != nil {
		return fmt.Errorf("Linux contract gates require python3: %w", err)
	}
	kselBin := filepath.Join(workDir, "ksel8")
	if err := runCommand(repoRoot, nil, nil, "go", "build", "-o", kselBin, "./cmd/ksel8"); err != nil {
		return fmt.Errorf("build KSEL helper: %w", err)
	}
	binDir := filepath.Join(workDir, "contract-bytecode")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"Registry", "ValueInstrument", "BeaconAnchor", "KLPFactory", "CPV", "Crowdfund", "DonationToken", "StakingQuery"} {
		source := filepath.Join(repoRoot, "contracts", name+".kg")
		output := filepath.Join(binDir, name+".bin")
		if _, err := commandOutput(repoRoot, kottgExe, "-input", source, "-output", output); err != nil {
			return fmt.Errorf("compile %s for localnet gate: %w", name, err)
		}
	}
	if err := runContractEffectMatrix(repoRoot, workDir, kottgExe); err != nil {
		return err
	}
	env := []string{
		"KOTTG_E2E_ENGINE=http://127.0.0.1:8184",
		"KOTTG_E2E_BEACON=http://127.0.0.1:9184",
		"KOTTG_E2E_BIN_DIR=" + binDir,
		"KOTTG_KSEL_BIN=" + kselBin,
		"KOTTG_E2E_DPOS_VALIDATOR=" + dposValidator,
		"PYTHONUNBUFFERED=1",
	}
	gates := []string{
		"gate2_registry.py",
		"gate3_audit_kvi.py",
		"gate4_bcr.py",
		"gate5_amm.py",
		"gate7_crowdfund.py",
		"gate8_staking.py",
	}
	if selected := strings.TrimSpace(os.Getenv("KOTTG_E2E_GATES")); selected != "" {
		wanted := make(map[string]bool)
		for _, name := range strings.Split(selected, ",") {
			wanted[strings.TrimSpace(name)] = true
		}
		filtered := make([]string, 0, len(wanted))
		for _, name := range gates {
			if wanted[name] {
				filtered = append(filtered, name)
				delete(wanted, name)
			}
		}
		if len(wanted) != 0 || len(filtered) == 0 {
			return fmt.Errorf("KOTTG_E2E_GATES contains unknown or no gates: %q", selected)
		}
		gates = filtered
	}
	for _, script := range gates {
		path := filepath.Join(repoRoot, "scripts", script)
		fmt.Println("RUN localnet contract gate:", script)
		if err := runPythonGate(python, repoRoot, path, env); err != nil {
			return fmt.Errorf("localnet contract gate %s failed: %w", script, err)
		}
	}
	return nil
}

func readEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "\"'")
		}
	}
	return values, nil
}

func startNode(nodes *[]nodeProcess, executable, dir, logDir, name string, args, extraEnv []string, job *localnetJob) error {
	logFile, err := os.Create(filepath.Join(logDir, name+".log"))
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, args...)
	cmd.Dir = dir
	cmd.Env = replaceEnv(os.Environ(), extraEnv...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	configureHidden(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start %s node: %w", name, err)
	}
	if err := job.Assign(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
		return fmt.Errorf("assign %s node to cleanup job: %w", name, err)
	}
	*nodes = append(*nodes, nodeProcess{cmd: cmd, log: logFile})
	return nil
}

func replaceEnv(current []string, replacements ...string) []string {
	values := make(map[string]string, len(current)+len(replacements))
	for _, entry := range current {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[strings.ToUpper(key)] = key + "=" + value
		}
	}
	for _, entry := range replacements {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			values[strings.ToUpper(key)] = entry
		}
	}
	result := make([]string, 0, len(values))
	for _, entry := range values {
		result = append(result, entry)
	}
	return result
}

func stopNodes(nodes []nodeProcess) {
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].cmd.Process != nil {
			_ = nodes[i].cmd.Process.Kill()
			_ = nodes[i].cmd.Wait()
		}
		_ = nodes[i].log.Close()
	}
}

func waitHealthy(nodes []nodeProcess, ports []int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		allHealthy := true
		for _, port := range ports {
			request, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/node/health", port), nil)
			response, err := client.Do(request)
			if err != nil {
				allHealthy = false
				break
			}
			var payload struct {
				Health struct {
					Status string `json:"status"`
				} `json:"health"`
			}
			decodeErr := json.NewDecoder(response.Body).Decode(&payload)
			_ = response.Body.Close()
			if decodeErr != nil || response.StatusCode != http.StatusOK || payload.Health.Status != "healthy" {
				allHealthy = false
				break
			}
		}
		if allHealthy {
			return nil
		}
		for _, node := range nodes {
			if node.cmd.ProcessState != nil && node.cmd.ProcessState.Exited() {
				return fmt.Errorf("localnet child process exited; inspect isolated logs")
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("localnet health timeout; inspect isolated logs")
}

func waitPortsClosed(ports []int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		allClosed := true
		for _, port := range ports {
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)), 250*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				allClosed = false
				break
			}
		}
		if allClosed {
			fmt.Println("PASS localnet cleanup: ports 8181/8182/8184 are closed")
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("localnet child processes left ports open after cleanup")
}

func runCommand(dir string, env []string, stdin io.Reader, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, stdin
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, output)
	}
	return nil
}

func commandOutput(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		return stdout.Bytes(), fmt.Errorf("%w: %s", err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func deployContract(baseURL, creator, bytecodePath, name string) (string, error) {
	code, err := os.ReadFile(bytecodePath)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]any{
		"creator": creator, "bytecode": hex.EncodeToString(code), "name": name,
		"version": "cold-e2e", "gasLimit": 8_000_000,
	})
	if err != nil {
		return "", err
	}
	response, err := postJSON(baseURL+"/api/contract/deploy", body)
	if err != nil {
		return "", err
	}
	if !response.Success || response.Contract.Address == "" {
		return "", fmt.Errorf("deployment API returned success=%t", response.Success)
	}
	return response.Contract.Address, nil
}

func callContract(address, selector, caller string, arguments ...string) (apiResponse, error) {
	calldata := selector + strings.Repeat("0", 56)
	for _, argument := range arguments {
		calldata += argument
	}
	body, err := json.Marshal(map[string]any{
		"contract_address": address, "caller": caller, "input": calldata,
		"gas_limit": 4_000_000, "gas_price": 1,
	})
	if err != nil {
		return apiResponse{}, err
	}
	return postJSON("http://127.0.0.1:8184/api/contract/call", body)
}

func postJSON(url string, body []byte) (apiResponse, error) {
	request, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return apiResponse{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return apiResponse{}, err
	}
	defer response.Body.Close()
	var result apiResponse
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return apiResponse{}, fmt.Errorf("decode API status %d: %w", response.StatusCode, err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return result, fmt.Errorf("API returned HTTP %d", response.StatusCode)
	}
	return result, nil
}

func word(value int64) string { return fmt.Sprintf("%064x", big.NewInt(value)) }

func returnWord(result apiResponse) int64 {
	if len(result.Execution.ReturnData) < 66 {
		return -1
	}
	value, ok := new(big.Int).SetString(result.Execution.ReturnData[2:66], 16)
	if !ok || !value.IsInt64() {
		return -1
	}
	return value.Int64()
}
