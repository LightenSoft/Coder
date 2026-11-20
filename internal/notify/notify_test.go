package notify

import (
	"strings"
	"testing"
)

func TestSanitizeTextCollapsesWhitespaceAndLimitsLength(t *testing.T) {
	got := sanitizeText("  command\nreview\tneeded\x00 now  ")
	if got != "command review needed now" {
		t.Fatalf("sanitizeText() = %q", got)
	}

	long := strings.Repeat("x", maxNotificationRunes+10)
	got = sanitizeText(long)
	if len([]rune(got)) != maxNotificationRunes+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long notification was not bounded: rune length=%d, value=%q", len([]rune(got)), got)
	}
}

func TestAppleScriptStringEscapesQuotesAndBackslashes(t *testing.T) {
	got := appleScriptString(`Coder said "hello" \ now`)
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("AppleScript string is not quoted: %q", got)
	}
	if !strings.Contains(got, `\"hello\"`) {
		t.Fatalf("AppleScript quotes were not escaped: %q", got)
	}
	if !strings.Contains(got, `\\ now`) {
		t.Fatalf("AppleScript backslash was not escaped: %q", got)
	}
}

func TestXMLEscapesNotificationText(t *testing.T) {
	got := xmlEscape(`Coder <review> & "approve"`)
	if got != `Coder &lt;review&gt; &amp; &#34;approve&#34;` {
		t.Fatalf("xmlEscape() = %q", got)
	}
}
