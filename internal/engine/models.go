package engine

// ProviderModelStatus is a safe, normalized provider discovery state.
type ProviderModelStatus string

const (
	ProviderModelStatusAvailable           ProviderModelStatus = "available"
	ProviderModelStatusUnavailable         ProviderModelStatus = "unavailable"
	ProviderModelStatusCredentialsRequired ProviderModelStatus = "credentials_required"
	ProviderModelStatusCredentialsInvalid  ProviderModelStatus = "credentials_invalid"
	ProviderModelStatusUnsupported         ProviderModelStatus = "unsupported"
)

// ProviderModelOption contains only non-secret provider metadata and model IDs.
// Message is a bounded, user-actionable summary, never a raw provider response.
type ProviderModelOption struct {
	Provider           string              `json:"provider"`
	Label              string              `json:"label"`
	BaseURL            string              `json:"base_url,omitempty"`
	DiscoverySupported bool                `json:"discovery_supported"`
	Status             ProviderModelStatus `json:"status"`
	Models             []string            `json:"models,omitempty"`
	Message            string              `json:"message,omitempty"`
}

// ModelSnapshot is the authoritative configured model and provider availability
// view. It intentionally reports credential presence, never credential values or
// environment-variable contents.
type ModelSnapshot struct {
	Provider          string                `json:"provider"`
	Model             string                `json:"model"`
	BaseURL           string                `json:"base_url"`
	CredentialPresent bool                  `json:"credential_present"`
	Providers         []ProviderModelOption `json:"providers"`
}

// SelectModelRequest selects a provider endpoint and model. Credentials remain
// configured through the engine's existing secret/environment configuration.
type SelectModelRequest struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}
