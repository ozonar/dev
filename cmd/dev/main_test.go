package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// parseArgs собирает команду с флагом -p/--port и парсит аргументы так же,
// как это делает cobra при запуске, чтобы получить ArgsLenAtDash и позиционные
// аргументы для проверки разделения цели и хвоста после --.
func parseArgs(t *testing.T, raw ...string) (*cobra.Command, []string) {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().IntP("port", "p", 0, "")
	if err := cmd.ParseFlags(raw); err != nil {
		t.Fatalf("ParseFlags(%v) вернула ошибку: %v", raw, err)
	}
	return cmd, cmd.Flags().Args()
}

// TestSplitTargetArgs проверяет разделение аргументов команд run/build:
// до -- допускается только цель, всё после -- считается пробрасываемым хвостом.
func TestSplitTargetArgs(t *testing.T) {
	tests := []struct {
		name       string
		raw        []string
		wantTarget string
		wantExtra  []string
	}{
		{"no args", nil, "", nil},
		{"target only", []string{"./cmd/prod"}, "./cmd/prod", nil},
		{"target and extra", []string{"./cmd/prod", "--", "--param"}, "./cmd/prod", []string{"--param"}},
		{"extra only", []string{"--", "--param"}, "", []string{"--param"}},
		{"target, flag and extra", []string{"./cmd/prod", "-p", "8080", "--", "--param"}, "./cmd/prod", []string{"--param"}},
		{"flag and extra", []string{"-p", "8080", "--", "--param"}, "", []string{"--param"}},
		{"target with trailing dash", []string{"./cmd/prod", "--"}, "./cmd/prod", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, args := parseArgs(t, tt.raw...)
			target, extra := splitTargetArgs(cmd, args)
			if target != tt.wantTarget {
				t.Errorf("target = %q, want %q", target, tt.wantTarget)
			}
			if strings.Join(extra, ",") != strings.Join(tt.wantExtra, ",") {
				t.Errorf("extra = %v, want %v", extra, tt.wantExtra)
			}
		})
	}
}

// TestValidateTargetArgs проверяет ограничение цели: не более одного значения
// до --; количество аргументов после -- не ограничивается.
func TestValidateTargetArgs(t *testing.T) {
	valid := [][]string{
		nil,
		{"./cmd/prod"},
		{"--", "--param"},
		{"./cmd/prod", "--", "--param", "--other"},
		{"./cmd/prod", "-p", "8080", "--", "--param"},
	}
	for _, raw := range valid {
		cmd, args := parseArgs(t, raw...)
		if err := validateTargetArgs(cmd, args); err != nil {
			t.Errorf("validateTargetArgs(%v) = %v, want nil", raw, err)
		}
	}

	invalid := [][]string{
		{"./cmd/prod", "extra"},
		{"a", "b", "--", "c"},
	}
	for _, raw := range invalid {
		cmd, args := parseArgs(t, raw...)
		if err := validateTargetArgs(cmd, args); err == nil {
			t.Errorf("validateTargetArgs(%v) = nil, want error", raw)
		}
	}
}
