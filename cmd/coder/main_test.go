package main

import "testing"

func TestParseCLIModelStartupOverrides(t *testing.T) {
	parsed, err := parseCLI([]string{
		"--provider", "openai",
		"--model", "gpt-6-luna",
		"--api-key-env", "CODER_OPENAI_KEY",
		"--base-url", "https://api.example.com/v1",
	})
	if err != nil {
		t.Fatalf("parseCLI() error = %v", err)
	}
	if parsed.Options.Provider != "openai" {
		t.Errorf("provider = %q, want openai", parsed.Options.Provider)
	}
	if parsed.Options.Model != "gpt-6-luna" {
		t.Errorf("model = %q, want gpt-6-luna", parsed.Options.Model)
	}
	if parsed.Options.APIKeyEnv != "CODER_OPENAI_KEY" {
		t.Errorf("api key env = %q, want CODER_OPENAI_KEY", parsed.Options.APIKeyEnv)
	}
	if parsed.Options.BaseURL != "https://api.example.com/v1" {
		t.Errorf("base URL = %q, want configured endpoint", parsed.Options.BaseURL)
	}
	if parsed.Options.Version != version {
		t.Errorf("version = %q, want %q", parsed.Options.Version, version)
	}
}

func TestParseCLIHelpAndUnexpectedArguments(t *testing.T) {
	parsed, err := parseCLI([]string{"--help"})
	if err != nil {
		t.Fatalf("parseCLI(--help) error = %v", err)
	}
	if !parsed.ShowHelp {
		t.Fatal("--help did not set ShowHelp")
	}
	if _, err := parseCLI([]string{"unexpected"}); err == nil {
		t.Fatal("unexpected positional argument was accepted")
	}
}
