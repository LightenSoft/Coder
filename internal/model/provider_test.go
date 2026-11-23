package model

import (
	"net/http"
	"testing"
)

func TestModelHTTPClientHasNoGenerationTimeouts(t *testing.T) {
	client := newModelHTTPClient()
	if client.Timeout != 0 {
		t.Fatalf("HTTP client timeout = %s, want no total request timeout", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("HTTP transport type = %T, want *http.Transport", client.Transport)
	}
	if transport.ResponseHeaderTimeout != 0 {
		t.Fatalf("response header timeout = %s, want no response-header deadline", transport.ResponseHeaderTimeout)
	}
}
