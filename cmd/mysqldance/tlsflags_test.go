package main

import (
	"errors"
	"io"
	"testing"

	"mysqldance/internal/source"
)

func TestTLSFlags(t *testing.T) {
	rules := writeFile(t, "rules.yaml", quasiRules, 0o600)
	// Each command that connects: parse args and return the connection settings.
	parsers := map[string]func(args []string) (source.Config, error){
		"dump": func(args []string) (source.Config, error) {
			opt, err := parseArgsTo(append(args, "-o", "out", "d"), noEnv, io.Discard)
			return opt.Source, err
		},
		"check": func(args []string) (source.Config, error) {
			opt, err := parseCheck(append(args, "d"), noEnv, io.Discard)
			return opt.Source, err
		},
		"scan": func(args []string) (source.Config, error) {
			opt, err := parseScan(append(args, "d"), noEnv, io.Discard)
			return opt.Source, err
		},
		"scan-k": func(args []string) (source.Config, error) {
			opt, err := parseScanK(append(args, "--mask-rules", rules, "d"), noEnv, io.Discard)
			return opt.Source, err
		},
	}
	for name, parse := range parsers {
		t.Run(name, func(t *testing.T) {
			got, err := parse([]string{"--tls-min-version", "1.0", "--tls-legacy-ciphers"})
			if err != nil || got.TLSMinVersion != "1.0" || !got.TLSLegacyCiphers {
				t.Errorf("parse = %q, %v, %v; want 1.0, true, nil", got.TLSMinVersion, got.TLSLegacyCiphers, err)
			}
			got, err = parse(nil)
			if err != nil || got.TLSMinVersion != "" || got.TLSLegacyCiphers {
				t.Errorf("defaults = %q, %v, %v; want empty, false, nil", got.TLSMinVersion, got.TLSLegacyCiphers, err)
			}
			for _, args := range [][]string{
				{"--tls-min-version", "1.4"},
				{"--ssl-mode", "disabled", "--tls-min-version", "1.0"},
				{"--ssl-mode", "disabled", "--tls-legacy-ciphers"},
				{"--socket", "/tmp/s.sock", "--tls-legacy-ciphers"},
				{"--tls-min-version", "1.3", "--tls-legacy-ciphers"},
			} {
				if _, err := parse(args); !errors.Is(err, errUsage) {
					t.Errorf("%v: error = %v, want a usage error", args, err)
				}
			}
		})
	}
}
