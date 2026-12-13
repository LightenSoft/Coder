package runtime

import (
	"strings"
	"unicode/utf8"

	activityevents "github.com/ubpat16/coder/internal/activity"
)

const (
	maxToolOutputStreamLineBytes = 8 * 1024
	maxToolOutputStreamBytes     = 64 * 1024
	maxToolOutputEventBytes      = 4 * 1024
)

const (
	omittedToolOutputLine = "[line omitted: exceeded safe output line limit]\n"
	truncatedToolOutput  = "\n[output stream truncated by Coder]\n"
)

// safeToolOutputStream never emits an incomplete line. This keeps credential
// patterns intact across arbitrary process read boundaries before redaction.
type safeToolOutputStream struct {
	pending        []byte
	discardingLine bool
	redactNextLine bool
	emittedBytes   int
	truncated      bool
}

func (s *safeToolOutputStream) Push(chunk string) []string {
	if s.truncated || chunk == "" {
		return nil
	}
	var output []string
	for index := 0; index < len(chunk); index++ {
		character := chunk[index]
		if s.discardingLine {
			if character == '\n' {
				s.discardingLine = false
				output = append(output, s.appendBounded(omittedToolOutputLine)...)
			}
			continue
		}
		s.pending = append(s.pending, character)
		if character == '\n' {
			output = append(output, s.processLine(string(s.pending))...)
			s.pending = s.pending[:0]
			continue
		}
		if len(s.pending) > maxToolOutputStreamLineBytes {
			s.pending = s.pending[:0]
			s.discardingLine = true
		}
	}
	return output
}

func (s *safeToolOutputStream) Flush() []string {
	if s.truncated {
		return nil
	}
	if s.discardingLine {
		s.discardingLine = false
		s.pending = nil
		return s.appendBounded(omittedToolOutputLine)
	}
	if len(s.pending) == 0 {
		return nil
	}
	line := string(s.pending)
	s.pending = nil
	return s.processLine(line)
}

func (s *safeToolOutputStream) processLine(line string) []string {
	trimmed := strings.TrimSpace(line)
	keyOnly := pendingSensitiveValue(trimmed)
	if s.redactNextLine {
		s.redactNextLine = keyOnly
		line = replaceLineValue(line)
	} else if keyOnly {
		s.redactNextLine = true
		line = replaceLineValue(line)
	} else {
		line = activityevents.FormatOutput(line)
	}
	return s.appendBounded(line)
}

func pendingSensitiveValue(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	lower = strings.TrimSpace(strings.TrimLeft(lower, "{[,"))
	lower = strings.TrimSpace(strings.TrimRight(lower, ","))
	for _, key := range []string{
		"api_key", "api-key", "apikey", "access_token", "refresh_token",
		"password", "secret", "authorization", "credential", "private_key",
	} {
		for _, quote := range []string{"", "\"", "'"} {
			prefix := quote + key + quote
			if strings.HasPrefix(lower, prefix) {
				remainder := strings.TrimSpace(strings.TrimPrefix(lower, prefix))
				if remainder == ":" || remainder == "=" {
					return true
				}
			}
		}
	}
	return false
}

func replaceLineValue(line string) string {
	newline := ""
	if strings.HasSuffix(line, "\n") {
		newline = "\n"
	}
	return "[REDACTED]" + newline
}

func (s *safeToolOutputStream) appendBounded(value string) []string {
	if value == "" {
		return nil
	}
	remaining := maxToolOutputStreamBytes - s.emittedBytes
	if remaining <= 0 {
		s.truncated = true
		return nil
	}
	if len(value) > remaining {
		marker := truncatedToolOutput
		if len(marker) > remaining {
			marker = marker[:remaining]
			for len(marker) > 0 && !utf8.ValidString(marker) {
				marker = marker[:len(marker)-1]
			}
		}
		contentBytes := remaining - len(marker)
		if contentBytes < 0 {
			contentBytes = 0
		}
		if contentBytes > len(value) {
			contentBytes = len(value)
		}
		value = value[:contentBytes]
		for len(value) > 0 && !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
		value += marker
		s.truncated = true
	}
	s.emittedBytes += len(value)
	return splitSafeOutputEvents(value)
}

func splitSafeOutputEvents(value string) []string {
	var result []string
	for len(value) > maxToolOutputEventBytes {
		end := maxToolOutputEventBytes
		for end > 0 && !utf8.RuneStart(value[end]) {
			end--
		}
		if end == 0 {
			break
		}
		result = append(result, value[:end])
		value = value[end:]
	}
	if value != "" {
		result = append(result, value)
	}
	return result
}
