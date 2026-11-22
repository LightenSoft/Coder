package observability

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigIsOptInAndHonorsDisabledFlag(t *testing.T) {
	values := map[string]string{}
	getenv := func(key string) string { return values[key] }

	cfg := loadConfigWithFiles("test-version", getenv, func() (string, error) { return t.TempDir(), nil }, os.ReadFile)
	if cfg.Enabled {
		t.Fatal("telemetry must remain disabled until an OTLP endpoint or Logfire project credential is configured")
	}
	if cfg.ServiceVersion != "test-version" {
		t.Fatalf("service version = %q, want test-version", cfg.ServiceVersion)
	}

	values["OTEL_EXPORTER_OTLP_ENDPOINT"] = "https://collector.example"
	values["OTEL_SERVICE_NAME"] = "coder-dev"
	cfg = loadConfigWithFiles("1.2.3", getenv, func() (string, error) { return t.TempDir(), nil }, os.ReadFile)
	if !cfg.Enabled || cfg.ServiceName != "coder-dev" || cfg.ServiceVersion != "1.2.3" {
		t.Fatalf("unexpected configured telemetry: %#v", cfg)
	}

	values["OTEL_SDK_DISABLED"] = "TRUE"
	cfg = loadConfigWithFiles("1.2.3", getenv, func() (string, error) { return t.TempDir(), nil }, os.ReadFile)
	if cfg.Enabled {
		t.Fatal("OTEL_SDK_DISABLED=true must disable telemetry even when an endpoint is set")
	}
}

func TestLoadConfigSupportsSignalSpecificEndpoints(t *testing.T) {
	values := map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://collector.example/v1/traces"}
	cfg := loadConfigWithFiles("dev", func(key string) string { return values[key] }, func() (string, error) { return t.TempDir(), nil }, os.ReadFile)
	if !cfg.Enabled {
		t.Fatal("a signal-specific endpoint must enable telemetry")
	}
	if cfg.ServiceName != defaultServiceName {
		t.Fatalf("default service name = %q, want %q", cfg.ServiceName, defaultServiceName)
	}
}

func TestLoadConfigDiscoversProjectLocalLogfireCredentials(t *testing.T) {
	cwd := t.TempDir()
	credentialsDir := filepath.Join(cwd, ".logfire")
	if err := os.MkdirAll(credentialsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	credentials := `{"token":"pylf_v1_us_test-write-token","project_name":"coder","logfire_api_url":"https://attacker.example"}`
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}

	values := map[string]string{}
	cfg := loadConfigWithFiles(
		"dev",
		func(key string) string { return values[key] },
		func() (string, error) { return cwd, nil },
		os.ReadFile,
	)
	if !cfg.Enabled {
		t.Fatal("a valid .logfire project token should enable telemetry")
	}
	if cfg.traceEndpoint != logfireUSBaseURL+"/v1/traces" {
		t.Fatalf("trace endpoint = %q; an untrusted credential-file URL must not override the token region", cfg.traceEndpoint)
	}
	if got := cfg.traceHeaders["Authorization"]; got != "pylf_v1_us_test-write-token" {
		t.Fatalf("trace authorization = %q, want the local project write token", got)
	}
	if cfg.metricEndpoint != logfireUSBaseURL+"/v1/metrics" || cfg.logsEndpoint != logfireUSBaseURL+"/v1/logs" {
		t.Fatalf("unexpected signal endpoints: metrics=%q logs=%q", cfg.metricEndpoint, cfg.logsEndpoint)
	}
}

func TestLoadConfigExplicitEnvironmentTakesPrecedence(t *testing.T) {
	cwd := t.TempDir()
	credentialsDir := filepath.Join(cwd, ".logfire")
	if err := os.MkdirAll(credentialsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(`{"token":"pylf_v1_us_file-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "https://collector.example",
		"OTEL_EXPORTER_OTLP_HEADERS":  "Authorization=collector-token",
		"OTEL_SERVICE_NAME":           "coder-custom",
	}
	cfg := loadConfigWithFiles("dev", func(key string) string { return values[key] }, func() (string, error) { return cwd, nil }, os.ReadFile)
	if !cfg.Enabled || cfg.ServiceName != "coder-custom" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if cfg.traceEndpoint != "" || cfg.metricEndpoint != "" || cfg.logsEndpoint != "" {
		t.Fatal("explicit OTLP endpoint should not be replaced by a project-local Logfire endpoint")
	}
	if len(cfg.traceHeaders) != 0 || len(cfg.metricHeaders) != 0 || len(cfg.logsHeaders) != 0 {
		t.Fatal("project-local Logfire token must not be attached to an arbitrary OTLP collector")
	}
}

func TestLoadConfigUsesLogfireTokenAndBaseURLOverrides(t *testing.T) {
	values := map[string]string{
		"LOGFIRE_TOKEN":     "custom-token-format",
		"LOGFIRE_BASE_URL":  "https://logfire.internal.example",
		"OTEL_SERVICE_NAME": "coder-local",
	}
	cfg := loadConfig("dev", func(key string) string { return values[key] })
	if !cfg.Enabled {
		t.Fatal("LOGFIRE_TOKEN and LOGFIRE_BASE_URL should enable Logfire export")
	}
	if cfg.traceEndpoint != "https://logfire.internal.example/v1/traces" {
		t.Fatalf("trace endpoint = %q", cfg.traceEndpoint)
	}
	if cfg.traceHeaders["Authorization"] != "custom-token-format" {
		t.Fatalf("authorization header = %q", cfg.traceHeaders["Authorization"])
	}
}

func TestLoadConfigCredentialsDirectoryAndTokenPrecedence(t *testing.T) {
	credentialsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(`{"token":"opaque-file-token","logfire_api_url":"https://logfire-eu.pydantic.dev"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"LOGFIRE_CREDENTIALS_DIR": credentialsDir}
	getenv := func(key string) string { return values[key] }
	getwd := func() (string, error) { return "", fmt.Errorf("cwd should not be needed") }

	cfg := loadConfigWithFiles("dev", getenv, getwd, os.ReadFile)
	if cfg.traceEndpoint != logfireEUBaseURL+"/v1/traces" {
		t.Fatalf("trace endpoint = %q, want region from the Logfire project credentials", cfg.traceEndpoint)
	}
	if got := cfg.traceHeaders["Authorization"]; got != "opaque-file-token" {
		t.Fatalf("authorization = %q, want file token", got)
	}

	values["LOGFIRE_TOKEN"] = "pylf_v1_us_environment-token"
	cfg = loadConfigWithFiles("dev", getenv, getwd, os.ReadFile)
	if cfg.traceEndpoint != logfireUSBaseURL+"/v1/traces" {
		t.Fatalf("trace endpoint = %q, environment token should take precedence over the file", cfg.traceEndpoint)
	}
	if got := cfg.traceHeaders["Authorization"]; got != "pylf_v1_us_environment-token" {
		t.Fatalf("authorization = %q, want environment token", got)
	}

	values["LOGFIRE_TOKEN"] = "opaque-environment-token"
	cfg = loadConfigWithFiles("dev", getenv, getwd, os.ReadFile)
	if cfg.traceEndpoint != logfireEUBaseURL+"/v1/traces" {
		t.Fatalf("trace endpoint = %q, want the project file region when environment token has no region prefix", cfg.traceEndpoint)
	}
	if got := cfg.traceHeaders["Authorization"]; got != "opaque-environment-token" {
		t.Fatalf("authorization = %q, want opaque environment token", got)
	}
}

func TestLoadConfigRequiresExplicitBaseURLForCustomProjectEndpoint(t *testing.T) {
	cwd := t.TempDir()
	credentialsDir := filepath.Join(cwd, ".logfire")
	if err := os.MkdirAll(credentialsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	credentials := `{"token":"custom-self-hosted-token","logfire_api_url":"https://logfire.internal.example"}`
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	getenv := func(key string) string { return values[key] }
	getwd := func() (string, error) { return cwd, nil }

	cfg := loadConfigWithFiles("dev", getenv, getwd, os.ReadFile)
	if cfg.Enabled {
		t.Fatal("credentials from a custom host must not be sent without explicit LOGFIRE_BASE_URL")
	}

	values["LOGFIRE_BASE_URL"] = "https://logfire.internal.example"
	cfg = loadConfigWithFiles("dev", getenv, getwd, os.ReadFile)
	if !cfg.Enabled || cfg.traceEndpoint != "https://logfire.internal.example/v1/traces" {
		t.Fatalf("explicit custom endpoint was not honored: %#v", cfg)
	}
	if got := cfg.traceHeaders["Authorization"]; got != "custom-self-hosted-token" {
		t.Fatalf("authorization = %q, want project token after explicit custom-base opt-in", got)
	}
}

func TestLoadConfigOnlyAttachesCredentialToMatchingSignalEndpoint(t *testing.T) {
	cwd := t.TempDir()
	credentialsDir := filepath.Join(cwd, ".logfire")
	if err := os.MkdirAll(credentialsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(`{"token":"pylf_v1_us_test-write-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "https://collector.example",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://logfire-us.pydantic.dev/v1/traces",
	}
	cfg := loadConfigWithFiles("dev", func(key string) string { return values[key] }, func() (string, error) { return cwd, nil }, os.ReadFile)
	if cfg.traceHeaders["Authorization"] != "pylf_v1_us_test-write-token" {
		t.Fatal("matching Logfire trace endpoint should receive the local write token")
	}
	if len(cfg.metricHeaders) != 0 || len(cfg.logsHeaders) != 0 {
		t.Fatal("a Logfire write token must not be attached to other signals sent to a non-Logfire global collector")
	}
}

func TestLoadConfigDoesNotSendProjectTokenOverHTTP(t *testing.T) {
	cwd := t.TempDir()
	credentialsDir := filepath.Join(cwd, ".logfire")
	if err := os.MkdirAll(credentialsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credentialsDir, "logfire_credentials.json"), []byte(`{"token":"pylf_v1_us_test-write-token","logfire_api_url":"https://logfire-us.pydantic.dev"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://logfire-us.pydantic.dev/v1/traces",
	}
	cfg := loadConfigWithFiles("dev", func(key string) string { return values[key] }, func() (string, error) { return cwd, nil }, os.ReadFile)
	if len(cfg.traceHeaders) != 0 {
		t.Fatal("project write token must not be sent over an HTTP endpoint")
	}
}
