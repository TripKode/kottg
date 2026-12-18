//go:build linux

package main

import (
	"fmt"
	"os/exec"
	"syscall"
)

type localnetJob struct {
	processGroups []int
}

func configureHidden(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func newLocalnetJob() (*localnetJob, error) {
	return &localnetJob{}, nil
}

func (job *localnetJob) Assign(processID int) error {
	if processID <= 1 {
		return fmt.Errorf("invalid localnet process id %d", processID)
	}
	job.processGroups = append(job.processGroups, processID)
	return nil
}

func (job *localnetJob) Close() {
	if job == nil {
		return
	}
	for i := len(job.processGroups) - 1; i >= 0; i-- {
		_ = syscall.Kill(-job.processGroups[i], syscall.SIGKILL)
	}
	job.processGroups = nil
}
