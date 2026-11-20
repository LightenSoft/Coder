// Package notify sends native desktop notifications without a paid service or
// an additional runtime dependency.
package notify

import (
	"context"
	"encoding/xml"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"unicode"
)

const maxNotificationRunes = 180

func Send(ctx context.Context, title, message string) error {
	title = sanitizeText(title)
	message = sanitizeText(message)
	if title == "" {
		title = "Coder"
	}
	if message == "" {
		message = "Coder has an update."
	}

	switch runtime.GOOS {
	case "darwin":
		script := "display notification " + appleScriptString(message) + " with title " + appleScriptString(title)
		return run(ctx, "osascript", "-e", script)
	case "linux":
		return run(ctx, "notify-send", "--app-name=Coder", "--expire-time=6000", title, message)
	case "windows":
		return sendWindows(ctx, title, message)
	default:
		return fmt.Errorf("desktop notifications are not supported on %s", runtime.GOOS)
	}
}

func run(ctx context.Context, name string, args ...string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("desktop notification command %q is unavailable: %w", name, err)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if detail := strings.TrimSpace(string(output)); detail != "" {
			return fmt.Errorf("desktop notification command failed: %w: %s", err, detail)
		}
		return fmt.Errorf("desktop notification command failed: %w", err)
	}
	return nil
}

func sanitizeText(value string) string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	value = strings.Join(fields, " ")
	runes := []rune(value)
	if len(runes) > maxNotificationRunes {
		value = string(runes[:maxNotificationRunes]) + "…"
	}
	return value
}

func appleScriptString(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`
}

func sendWindows(ctx context.Context, title, message string) error {
	text := func(value string) string { return xmlEscape(value) }
	toastXML := `<toast><visual><binding template="ToastGeneric"><text>` + text(title) + `</text><text>` + text(message) + `</text></binding></visual></toast>`
	psLiteral := strings.ReplaceAll(toastXML, "'", "''")
	script := "$ErrorActionPreference='Stop'; " +
		"[Windows.UI.Notifications.ToastNotificationManager,Windows.UI.Notifications,ContentType=WindowsRuntime] > $null; " +
		"[Windows.Data.Xml.Dom.XmlDocument,Windows.Data.Xml.Dom,ContentType=WindowsRuntime] > $null; " +
		"$doc=New-Object Windows.Data.Xml.Dom.XmlDocument; $doc.LoadXml('" + psLiteral + "'); " +
		"$toast=[Windows.UI.Notifications.ToastNotification]::new($doc); " +
		"[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Coder').Show($toast)"

	name := "powershell.exe"
	if path, err := exec.LookPath(name); err == nil {
		return run(ctx, path, "-NoProfile", "-NonInteractive", "-Command", script)
	}
	return fmt.Errorf("PowerShell is unavailable; cannot display desktop notification")
}

func xmlEscape(value string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}
