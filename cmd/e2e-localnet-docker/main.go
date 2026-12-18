// Command e2e-localnet-docker runs the cold localnet E2E in a disposable Linux container.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	containerKottg  = "/workspace/kottg"
	containerEngine = "/workspace/kodechain"
	goImage         = "golang:1.24-bookworm"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "docker localnet E2E failed:", err)
		os.Exit(1)
	}
}

func run() error {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("Docker CLI is required: %w", err)
	}
	repoRoot, err := os.Getwd()
	if err != nil {
		return err
	}
	repoRoot, err = filepath.Abs(repoRoot)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		return fmt.Errorf("run this command from the Kottg repository root: %w", err)
	}
	engineRoot := strings.TrimSpace(os.Getenv("KOTTG_KODECHAIN_DIR"))
	if engineRoot == "" {
		engineRoot = filepath.Join(repoRoot, "..", "kodechain")
	} else if !filepath.IsAbs(engineRoot) {
		engineRoot = filepath.Join(repoRoot, engineRoot)
	}
	engineRoot, err = filepath.Abs(engineRoot)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(engineRoot, "go.mod")); err != nil {
		return fmt.Errorf("KodeChain engine directory %s is unavailable: %w", engineRoot, err)
	}
	goModuleCacheOutput, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return fmt.Errorf("locate the host Go module cache: %w", err)
	}
	goModuleCache := strings.TrimSpace(string(goModuleCacheOutput))
	if goModuleCache == "" {
		return fmt.Errorf("go env GOMODCACHE returned an empty path")
	}
	goModuleCache, err = filepath.Abs(goModuleCache)
	if err != nil {
		return err
	}
	if _, err := os.Stat(goModuleCache); err != nil {
		return fmt.Errorf("host Go module cache %s is unavailable: %w", goModuleCache, err)
	}

	mount := func(source, target string) string {
		return strings.Join([]string{"type=bind", "source=" + source, "target=" + target, "readonly"}, ",")
	}
	command := `
cd /workspace/kottg
module_dir="$(go list -m -f '{{.Dir}}' tc_node_validator_v2)"
if [ "$module_dir" != /workspace/kodechain ]; then
	echo "Kottg replace resolved to $module_dir; expected /workspace/kodechain" >&2
	exit 1
fi
cd /workspace/kodechain
go run ./cmd/gen_testnet_accounts -network localnet
cd /workspace/kottg
go run ./cmd/localnet-e2e
`
	args := []string{
		"run", "--rm", "--init",
		"--mount", mount(repoRoot, containerKottg),
		"--mount", mount(engineRoot, containerEngine),
		"--mount", strings.Join([]string{"type=bind", "source=" + goModuleCache, "target=/go/pkg/mod"}, ","),
		"--tmpfs", containerEngine + "/.local:rw,nosuid,size=128m",
		"--workdir", containerKottg,
		"--env", "KOTTG_KODECHAIN_DIR=" + containerEngine,
		"--env", "GOFLAGS=-mod=readonly",
		"--env", "GOMODCACHE=/go/pkg/mod",
	}
	if gates := strings.TrimSpace(os.Getenv("KOTTG_E2E_GATES")); gates != "" {
		args = append(args, "--env", "KOTTG_E2E_GATES="+gates)
	}
	args = append(args, goImage, "sh", "-ec", command)
	cmd := exec.Command(docker, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("container exited with status %d", exitErr.ExitCode())
		}
		return err
	}
	return nil
}
