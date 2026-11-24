package model

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/packages/ssestream"
)

type sseFilterTestEvent struct {
	Type string `json:"type"`
}

func TestOpenAIModelHTTPClientSkipsEmptySSEFrames(t *testing.T) {
	const wantType = "response.output_text.delta"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = w.Write([]byte(strings.Join([]string{
			": keep-alive comment",
			"",
			"event: keep-alive",
			"",
			"data:",
			"",
			"data: ",
			"",
			`data: {"type":"` + wantType + `"}`,
			"",
			"data: [DONE]",
			"",
			"",
		}, "\n")))
	}))
	defer server.Close()

	client := newOpenAIModelHTTPClient()
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("GET SSE endpoint: %v", err)
	}

	stream := ssestream.NewStream[sseFilterTestEvent](ssestream.NewDecoder(resp), nil)
	if !stream.Next() {
		t.Fatalf("expected the valid event after empty SSE frames; stream error: %v", stream.Err())
	}
	if got := stream.Current().Type; got != wantType {
		t.Fatalf("event type = %q, want %q", got, wantType)
	}
	if stream.Next() {
		t.Fatalf("unexpected extra event: %#v", stream.Current())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("stream ended with error after [DONE]: %v", err)
	}
}

func TestOpenAIModelHTTPClientDoesNotHideMalformedNonEmptySSEData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\n\n"))
	}))
	defer server.Close()

	client := newOpenAIModelHTTPClient()
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("GET SSE endpoint: %v", err)
	}

	stream := ssestream.NewStream[sseFilterTestEvent](ssestream.NewDecoder(resp), nil)
	if stream.Next() {
		t.Fatal("malformed non-empty event unexpectedly decoded")
	}
	if err := stream.Err(); err == nil || !strings.Contains(err.Error(), "unexpected end of JSON input") {
		t.Fatalf("stream error = %v, want JSON decoding error for malformed non-empty event", err)
	}
}

func TestIsEventStreamContentType(t *testing.T) {
	for _, test := range []struct {
		contentType string
		want        bool
	}{
		{contentType: "text/event-stream", want: true},
		{contentType: "Text/Event-Stream; charset=utf-8", want: true},
		{contentType: "application/json", want: false},
		{contentType: "text/event-stream-invalid", want: false},
		{contentType: "", want: false},
	} {
		if got := isEventStreamContentType(test.contentType); got != test.want {
			t.Errorf("isEventStreamContentType(%q) = %v, want %v", test.contentType, got, test.want)
		}
	}
}

func TestSSEDataFilterReportsInterruptedDataEvent(t *testing.T) {
	body := newSSEDataFilterReadCloser(io.NopCloser(strings.NewReader(`data: {"type":"response.output_text.delta"}`)))
	var got strings.Builder
	buf := make([]byte, 8)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			got.Write(buf[:n])
		}
		if err != nil {
			if err != io.ErrUnexpectedEOF {
				t.Fatalf("Read() error = %v, want io.ErrUnexpectedEOF", err)
			}
			break
		}
	}
	if got.String() != `data: {"type":"response.output_text.delta"}` {
		t.Fatalf("preserved event = %q", got.String())
	}
}
