package main

import (
	"context"
	"os"
	"os/exec"
)

// runCommandSimple runs a command and returns its output
func runCommandSimple(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// runCommandWithOutput runs a command and streams output to stdout
func runCommandWithOutput(ctx context.Context, dir string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
