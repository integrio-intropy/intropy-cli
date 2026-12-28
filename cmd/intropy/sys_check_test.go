package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestSysCheckOutsideAHostFails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	resetRootIO(t, &stdout, &stderr)
	t.Chdir(t.TempDir())

	rootCmd.SetArgs([]string{"sys", "check"})
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "not in a system host") {
		t.Fatalf("error = %v, want a refusal outside a host", err)
	}
	if exitCode(err) != 1 {
		t.Errorf("exitCode = %d, want 1", exitCode(err))
	}
}
