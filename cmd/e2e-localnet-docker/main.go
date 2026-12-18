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
	engineRoot, err := filepath.Abs(filepath.Join(repoRoot, "..", "kodechain"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(engineRoot, "go.mod")); err != nil {
		return fmt.Errorf("KodeChain engine directory %s is unavailable: %w", engineRoot, err)
	}

	mount := func(source, target string) string {
		return strings.Join([]string{"type=bind", "source=" + source, "target=" + target, "readonly"}, ",")
	}
	command := "cd /workspace/kodechain && go run ./cmd/gen_testnet_accounts -network localnet && " +
		"cd /workspace/kottg && go run ./cmd/localnet-e2e"
	args := []string{
		"run", "--rm", "--init",
		"--mount", mount(repoRoot, containerKottg),
		"--mount", mount(engineRoot, containerEngine),
		"--tmpfs", containerEngine + "/.local:rw,nosuid,size=128m",
		"--workdir", containerKottg,
		"--env", "KOTTG_KODECHAIN_DIR=" + containerEngine,
		"--env", "GOFLAGS=-mod=readonly",
		goImage, "sh", "-ec", command,
	}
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
