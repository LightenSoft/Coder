package runtime

import (
	"strings"
	"testing"
)

func TestSafeToolOutputStreamRedactsSecretsAcrossChunkBoundaries(t *testing.T) {
	var stream safeToolOutputStream
	if got := strings.Join(stream.Push("starting\npassword=split-"), ""); got != "starting\n" {
		t.Fatalf("first output = %q", got)
	}
	got := strings.Join(stream.Push("secret-value\nfinished\n"), "")
	if strings.Contains(got, "split-secret-value") || strings.Contains(got, "secret-value") {
		t.Fatalf("stream leaked a chunk-split secret: %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") || !strings.Contains(got, "finished") {
		t.Fatalf("stream output = %q", got)
	}
}

func TestSafeToolOutputStreamRedactsMultilineAndQuotedJSONSecrets(t *testing.T) {
	var stream safeToolOutputStream
	first := strings.Join(stream.Push("\"password\":\n"), "")
	second := strings.Join(stream.Push("  \"value spanning lines\"\n{\"api_key\":\"json-secret value\",\"status\":\"ok\"}\n"), "")
	combined := first + second
	for _, secret := range []string{"value spanning lines", "json-secret value"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("stream leaked %q: %q", secret, combined)
		}
	}
	if !strings.Contains(combined, "[REDACTED]") || !strings.Contains(combined, "\"status\":\"ok\"") {
		t.Fatalf("stream output = %q", combined)
	}
}

func TestSafeToolOutputStreamDropsOversizedLines(t *testing.T) {
	var stream safeToolOutputStream
	secret := strings.Repeat("secret-fragment", maxToolOutputStreamLineBytes/14+2)
	first := stream.Push("before\n" + secret)
	second := stream.Push("\nafter\n")
	got := strings.Join(append(first, second...), "")
	if strings.Contains(got, "secret-fragment") || !strings.Contains(got, "line omitted") ||
		!strings.Contains(got, "before") || !strings.Contains(got, "after") {
		t.Fatalf("oversized line handling = %q", got)
	}
}

func TestSafeToolOutputStreamCapsTotalAndEventChunkSizes(t *testing.T) {
	var stream safeToolOutputStream
	chunks := []string{
		strings.Repeat("x", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("y", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("z", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("q", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("r", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("s", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("t", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("u", maxToolOutputStreamLineBytes-1) + "\n",
		strings.Repeat("v", maxToolOutputStreamLineBytes-1) + "\n",
	}
	var got []string
	for _, chunk := range chunks {
		got = append(got, stream.Push(chunk)...)
	}
	total := 0
	for _, chunk := range got {
		if len(chunk) > maxToolOutputEventBytes {
			t.Fatalf("event output chunk is %d bytes", len(chunk))
		}
		total += len(chunk)
	}
	if total > maxToolOutputStreamBytes || !stream.truncated {
		t.Fatalf("emitted %d bytes, truncated=%v", total, stream.truncated)
	}
}
