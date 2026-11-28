package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// envFlags wraps a FlagSet so every flag defaults to a SUNLIGHT_* variable.
type envFlags struct{ *flag.FlagSet }

func newFlags(name string) envFlags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	return envFlags{fs}
}

func envName(flagName string) string {
	return "SUNLIGHT_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

func (f envFlags) String(p *string, name, def, help string) {
	if v, ok := os.LookupEnv(envName(name)); ok {
		def = v
	}
	f.StringVar(p, name, def, help+" ($"+envName(name)+")")
}

func (f envFlags) Bool(p *bool, name string, def bool, help string) {
	if v, ok := os.LookupEnv(envName(name)); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			def = b
		}
	}
	f.BoolVar(p, name, def, help+" ($"+envName(name)+")")
}

func (f envFlags) Duration(p *time.Duration, name string, def time.Duration, help string) {
	if v, ok := os.LookupEnv(envName(name)); ok {
		if d, err := time.ParseDuration(v); err == nil {
			def = d
		}
	}
	f.DurationVar(p, name, def, help+" ($"+envName(name)+")")
}

// secret reads a value directly or from a file (Docker secrets): the flag
// name-file / SUNLIGHT_NAME_FILE wins when set.
func (f envFlags) Secret(p *string, name, help string) func() error {
	var file string
	f.String(p, name, "", help)
	f.String(&file, name+"-file", "", "file containing the "+name)
	return func() error {
		if file == "" {
			return nil
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("--%s-file: %w", name, err)
		}
		*p = strings.TrimSpace(string(b))
		return nil
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func defaultDataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "sunlight")
	}
	return ".sunlight"
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(level)); err != nil {
		lv = slog.LevelInfo
	}
	l := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
	slog.SetDefault(l)
	return l
}
