package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/ubpat16/coder/internal/app"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "coder:", err)
		os.Exit(1)
	}
}

type parsedCLI struct {
	Options     app.Options
	ShowVersion bool
	ShowHelp    bool
}

func run(args []string) error {
	parsed, err := parseCLI(args)
	if err != nil {
		return err
	}
	if parsed.ShowHelp {
		return nil
	}
	if parsed.ShowVersion {
		fmt.Println("coder", version)
		return nil
	}
	return app.Run(context.Background(), parsed.Options)
}

func parseCLI(args []string) (parsedCLI, error) {
	flags := flag.NewFlagSet("coder", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	configPath := flags.String("config", "", "path to TOML configuration file")
	provider := flags.String("provider", "", "model provider: lm_studio, ollama, openai, or openai_compatible")
	modelID := flags.String("model", "", "model ID to use")
	baseURL := flags.String("base-url", "", "OpenAI-compatible API base URL")
	apiKeyEnv := flags.String("api-key-env", "", "environment variable containing the model API key (never the key itself)")
	selectModel := flags.Bool("select-model", false, "run interactive local model discovery and selection")
	showVersion := flags.Bool("version", false, "print version")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Coder — local-first AI software engineering agent")
		fmt.Fprintln(flags.Output(), "\nUsage: coder [options]")
		flags.PrintDefaults()
		fmt.Fprintln(flags.Output(), "\nStart Coder from the project directory you want it to work in.")
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return parsedCLI{ShowHelp: true}, nil
		}
		return parsedCLI{}, err
	}
	if flags.NArg() > 0 {
		return parsedCLI{}, fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	return parsedCLI{
		Options: app.Options{
			ConfigPath:  *configPath,
			Provider:    *provider,
			Model:       *modelID,
			BaseURL:     *baseURL,
			APIKeyEnv:   *apiKeyEnv,
			SelectModel: *selectModel,
			Version:     version,
		},
		ShowVersion: *showVersion,
	}, nil
}
