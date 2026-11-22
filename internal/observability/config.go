package observability

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultServiceName = "coder-tui"
	logfireUSBaseURL   = "https://logfire-us.pydantic.dev"
	logfireEUBaseURL   = "https://logfire-eu.pydantic.dev"
)

// Config contains resolved OpenTelemetry settings. Credentials discovered in
// a project-local Logfire file stay in memory and are passed directly to the
// exporters; they are never copied into the process environment inherited by
// shell tools.
type Config struct {
	Enabled        bool
	ServiceName    string
	ServiceVersion string

	traceEndpoint  string
	metricEndpoint string
	logsEndpoint   string
	traceHeaders   map[string]string
	metricHeaders  map[string]string
	logsHeaders    map[string]string
}

type logfireCredentials struct {
	Token  string `json:"token"`
	APIURL string `json:"logfire_api_url"`
}

// loadConfig resolves the current process environment and project-local
// Logfire CLI credentials using the operating system filesystem.
func loadConfig(serviceVersion string, getenv func(string) string) Config {
	return loadConfigWithFiles(serviceVersion, getenv, os.Getwd, os.ReadFile)
}

func loadConfigWithFiles(
	serviceVersion string,
	getenv func(string) string,
	getwd func() (string, error),
	readFile func(string) ([]byte, error),
) Config {
	if getenv == nil {
		getenv = os.Getenv
	}
	if getwd == nil {
		getwd = os.Getwd
	}
	if readFile == nil {
		readFile = os.ReadFile
	}

	cfg := Config{ServiceVersion: strings.TrimSpace(serviceVersion)}
	if strings.EqualFold(strings.TrimSpace(getenv("OTEL_SDK_DISABLED")), "true") {
		return cfg
	}

	cfg.ServiceName = firstNonEmpty(getenv("OTEL_SERVICE_NAME"), getenv("LOGFIRE_SERVICE_NAME"), defaultServiceName)
	cfg.ServiceVersion = firstNonEmpty(getenv("OTEL_SERVICE_VERSION"), getenv("LOGFIRE_SERVICE_VERSION"), cfg.ServiceVersion)

	baseEndpoint := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	traceEndpoint := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	metricEndpoint := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"))
	logsEndpoint := strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"))
	endpointConfigured := baseEndpoint != "" || traceEndpoint != "" || metricEndpoint != "" || logsEndpoint != ""

	// Explicit OTel headers always win. LOGFIRE_TOKEN is a deliberate user
	// supplied credential and takes precedence over the project-local token.
	logfireToken := strings.TrimSpace(getenv("LOGFIRE_TOKEN"))
	localCredentials := readProjectCredentials(getenv, getwd, readFile)
	token := firstNonEmpty(logfireToken, localCredentials.Token)

	// Do not send a project-local token to an arbitrary OTLP collector merely
	// because OTEL_EXPORTER_OTLP_ENDPOINT is set. The user may explicitly
	// configure auth through OTEL_EXPORTER_OTLP_HEADERS for that collector.
	logfireBaseURL := strings.TrimSpace(getenv("LOGFIRE_BASE_URL"))
	if logfireBaseURL == "" && logfireToken != "" {
		// Prefer the environment token's region when it is encoded in the token.
		logfireBaseURL = baseURLForToken(logfireToken)
	}
	if logfireBaseURL == "" {
		// An environment token may override the local token while the project
		// file still supplies the correct region for opaque token formats.
		logfireBaseURL = trustedProjectBaseURL(localCredentials.APIURL)
	}
	if logfireBaseURL == "" {
		logfireBaseURL = baseURLForToken(token)
	}
	if !validHTTPBaseURL(logfireBaseURL) {
		logfireBaseURL = ""
	}

	if endpointConfigured {
		cfg.Enabled = true
		// Only auto-add Logfire credentials when the configured endpoint is
		// explicitly a Logfire endpoint, or LOGFIRE_BASE_URL was supplied.
		if token != "" && logfireBaseURL != "" {
			applyFallbackHeaders(&cfg, getenv, token, baseEndpoint, traceEndpoint, metricEndpoint, logsEndpoint, logfireBaseURL)
		}
		return cfg
	}

	if token == "" || logfireBaseURL == "" {
		return cfg
	}

	cfg.Enabled = true
	cfg.traceEndpoint = strings.TrimRight(logfireBaseURL, "/") + "/v1/traces"
	cfg.metricEndpoint = strings.TrimRight(logfireBaseURL, "/") + "/v1/metrics"
	cfg.logsEndpoint = strings.TrimRight(logfireBaseURL, "/") + "/v1/logs"
	applyFallbackHeaders(&cfg, getenv, token, "", cfg.traceEndpoint, cfg.metricEndpoint, cfg.logsEndpoint, logfireBaseURL)
	return cfg
}

func applyFallbackHeaders(cfg *Config, getenv func(string) string, token, baseEndpoint, traceEndpoint, metricEndpoint, logsEndpoint, expectedBase string) {
	if endpointTargetsBase(firstNonEmpty(traceEndpoint, baseEndpoint), expectedBase) && !hasAny(getenv,
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_HEADERS") {
		cfg.traceHeaders = map[string]string{"Authorization": token}
	}
	if endpointTargetsBase(firstNonEmpty(metricEndpoint, baseEndpoint), expectedBase) && !hasAny(getenv,
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_METRICS_HEADERS") {
		cfg.metricHeaders = map[string]string{"Authorization": token}
	}
	if endpointTargetsBase(firstNonEmpty(logsEndpoint, baseEndpoint), expectedBase) && !hasAny(getenv,
		"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_LOGS_HEADERS") {
		cfg.logsHeaders = map[string]string{"Authorization": token}
	}
}

func hasAny(getenv func(string) string, keys ...string) bool {
	for _, key := range keys {
		if strings.TrimSpace(getenv(key)) != "" {
			return true
		}
	}
	return false
}

func readProjectCredentials(getenv func(string) string, getwd func() (string, error), readFile func(string) ([]byte, error)) logfireCredentials {
	for _, path := range credentialPaths(getenv, getwd) {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		var credentials logfireCredentials
		if json.Unmarshal(data, &credentials) != nil {
			continue
		}
		if token := strings.TrimSpace(credentials.Token); token != "" {
			credentials.Token = token
			credentials.APIURL = strings.TrimSpace(credentials.APIURL)
			return credentials
		}
	}
	return logfireCredentials{}
}

func credentialPaths(getenv func(string) string, getwd func() (string, error)) []string {
	var paths []string
	if dir := strings.TrimSpace(getenv("LOGFIRE_CREDENTIALS_DIR")); dir != "" {
		paths = append(paths, filepath.Join(dir, "logfire_credentials.json"))
	}
	if dir := strings.TrimSpace(getenv("LOGFIRE_CONFIG_DIR")); dir != "" {
		paths = append(paths,
			filepath.Join(dir, ".logfire", "logfire_credentials.json"),
			filepath.Join(dir, "logfire_credentials.json"),
		)
	}
	if cwd, err := getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		paths = append(paths, filepath.Join(cwd, ".logfire", "logfire_credentials.json"))
	}
	return uniquePaths(paths)
}

func uniquePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	unique := make([]string, 0, len(paths))
	for _, path := range paths {
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		unique = append(unique, clean)
	}
	return unique
}

// trustedProjectBaseURL accepts only Pydantic's public Logfire ingestion hosts.
// A project-local credentials file is user-controlled workspace data; never
// forward its write token to a custom host unless the user explicitly opts in
// through LOGFIRE_BASE_URL.
func trustedProjectBaseURL(value string) string {
	value = strings.TrimSpace(value)
	if !validHTTPBaseURL(value) {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || (parsed.Path != "" && parsed.Path != "/") {
		return ""
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "logfire-us.pydantic.dev", "logfire-eu.pydantic.dev", "logfire-api.pydantic.dev":
		return strings.TrimRight(value, "/")
	default:
		return ""
	}
}

func baseURLForToken(token string) string {
	switch {
	case strings.HasPrefix(token, "pylf_v1_us_"):
		return logfireUSBaseURL
	case strings.HasPrefix(token, "pylf_v1_eu_"):
		return logfireEUBaseURL
	default:
		return ""
	}
}

func validHTTPBaseURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Host != "" && parsed.User == nil &&
		(parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.RawQuery == "" && parsed.Fragment == ""
}

func endpointTargetsBase(endpoint, expectedBase string) bool {
	if endpoint == "" || expectedBase == "" {
		return false
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	baseURL, err := url.Parse(expectedBase)
	return err == nil && strings.EqualFold(parsed.Host, baseURL.Host) && strings.EqualFold(parsed.Scheme, baseURL.Scheme)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
