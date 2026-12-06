package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ubpat16/coder/internal/headless"
)

var version = "dev"

type parsedCLI struct {
	ConfigPath    string
	WorkspaceRoot string
	ShowVersion   bool
	ShowHelp      bool
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "coder-engine:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	parsed, err := parseCLI(args)
	if err != nil {
		return err
	}
	if parsed.ShowHelp {
		return writeUsage(stdout)
	}
	if parsed.ShowVersion {
		_, err := fmt.Fprintln(stdout, "coder-engine", version)
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return headless.Run(ctx, headless.Options{
		ConfigPath:    parsed.ConfigPath,
		WorkspaceRoot: parsed.WorkspaceRoot,
		Version:       version,
		Stdout:        stdout,
		Stderr:        stderr,
	})
}

func parseCLI(args []string) (parsedCLI, error) {
	flags := flag.NewFlagSet("coder-engine", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	var parsed parsedCLI
	flags.StringVar(&parsed.ConfigPath, "config", "", "path to TOML configuration file")
	flags.StringVar(&parsed.WorkspaceRoot, "workspace", "", "workspace directory (overrides workspace.root)")
	flags.BoolVar(&parsed.ShowVersion, "version", false, "print version")
	flags.BoolVar(&parsed.ShowHelp, "help", false, "print help")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			parsed.ShowHelp = true
			return parsed, nil
		}
		return parsedCLI{}, err
	}
	if flags.NArg() > 0 {
		return parsedCLI{}, fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	return parsed, nil
}

func writeUsage(w io.Writer) error {
	lines := []string{
		"Coder Engine — headless local application runtime",
		"",
		"Usage: coder-engine [options]",
		"",
		"Options:",
		"  -config string      path to TOML configuration file",
		"  -workspace string   workspace directory (overrides workspace.root)",
		"  -version            print version",
		"  -help               print help",
		"",
		"The configured model must be present in the TOML file. This process does not",
		"perform interactive model discovery or start the terminal UI.",
		"",
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n"))
	return err
}
