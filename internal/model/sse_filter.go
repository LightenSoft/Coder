package model

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"net/http"
	"strings"
)

// sseEmptyEventFilteringTransport removes SSE event blocks that carry no data.
// The OpenAI Go SDK v1.12.0 attempts to JSON-decode every blank-line-delimited
// block, including comment-only and empty-data blocks. Those are valid SSE
// keep-alives, but decoding them as JSON fails with
// "unexpected end of JSON input".
type sseEmptyEventFilteringTransport struct {
	next http.RoundTripper
}

func (t *sseEmptyEventFilteringTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}

	resp, err := next.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil || !isEventStreamContentType(resp.Header.Get("Content-Type")) {
		return resp, err
	}

	resp.Body = newSSEDataFilterReadCloser(resp.Body)
	return resp, nil
}

func isEventStreamContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && strings.EqualFold(mediaType, "text/event-stream")
}

// sseDataFilterReadCloser preserves complete SSE blocks containing at least
// one non-empty data field and drops blocks that contain only comments,
// metadata, or empty data fields. It does not parse or modify JSON payloads.
type sseDataFilterReadCloser struct {
	body    io.ReadCloser
	reader  *bufio.Reader
	pending []byte
	err     error
}

func newSSEDataFilterReadCloser(body io.ReadCloser) *sseDataFilterReadCloser {
	return &sseDataFilterReadCloser{
		body:   body,
		reader: bufio.NewReader(body),
	}
}

func (r *sseDataFilterReadCloser) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for len(r.pending) == 0 && r.err == nil {
		r.readNextBlock()
	}

	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}

	return 0, r.err
}

func (r *sseDataFilterReadCloser) readNextBlock() {
	var block bytes.Buffer
	hasData := false

	for {
		line, err := r.reader.ReadString('\n')
		if line != "" {
			_, _ = block.WriteString(line)

			if isSSEEventBoundary(line) {
				if hasData {
					r.pending = append(r.pending[:0], block.Bytes()...)
					return
				}

				// This is a valid SSE block, but it has nothing for the SDK's
				// JSON event decoder. Drop it and continue to the next block.
				block.Reset()
				hasData = false
			} else if sseDataLineHasContent(line) {
				hasData = true
			}
		}

		if err != nil {
			r.err = err
			if err == io.EOF && hasData {
				// EOF before the blank-line delimiter means the final SSE event
				// was interrupted. Surface that explicitly instead of allowing
				// the SDK to silently treat the incomplete event as clean EOF.
				r.err = io.ErrUnexpectedEOF
			}
			if block.Len() > 0 {
				// Preserve the trailing bytes so the SDK scanner can consume them
				// before it observes the underlying EOF/transport error.
				r.pending = append(r.pending[:0], block.Bytes()...)
			}
			return
		}
	}
}

func isSSEEventBoundary(line string) bool {
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	return line == ""
}

func sseDataLineHasContent(line string) bool {
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	if !strings.HasPrefix(line, "data:") {
		return false
	}

	value := strings.TrimPrefix(line, "data:")
	if strings.HasPrefix(value, " ") {
		value = value[1:]
	}
	return value != ""
}

func (r *sseDataFilterReadCloser) Close() error {
	return r.body.Close()
}
