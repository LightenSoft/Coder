package protocol

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

func FuzzDecodeMessage(f *testing.F) {
	if fixtures, err := os.ReadFile("testdata/contract.ndjson"); err == nil {
		for _, line := range bytes.Split(bytes.TrimSpace(fixtures), []byte("\n")) {
			f.Add(append([]byte(nil), line...))
		}
	}
	for _, seed := range [][]byte{
		[]byte(""),
		[]byte("{"),
		[]byte("{\"type\":\"unknown\"}"),
		[]byte{0xff, 0xfe},
		[]byte(`{"protocol":"coder.engine","version":{"major":1,"minor":0},"type":"request","id":"1","method":"health.get","params":{}}`),
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, frame []byte) {
		if len(frame) > MaxFrameBytes {
			return
		}
		_, _ = DecodeMessage(frame)
	})
}

func FuzzReadMessageFrames(f *testing.F) {
	valid, err := MarshalMessage(requestMessage())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(append(append([]byte(nil), valid...), '\n'))
	f.Add([]byte("{bad}\n"))
	f.Add(append(bytes.Repeat([]byte("x"), 2048), '\n'))
	f.Add([]byte("unterminated"))

	f.Fuzz(func(t *testing.T, stream []byte) {
		const frameLimit = 1024
		// Cap generated input and the number of reads so fuzzing cannot allocate
		// unbounded data or spend time draining an attacker-sized stream.
		if len(stream) > 2*MaxFrameBytes+2 {
			return
		}
		decoder, err := NewDecoderWithMaxFrameSize(bytes.NewReader(stream), frameLimit)
		if err != nil {
			t.Fatalf("NewDecoderWithMaxFrameSize() error = %v", err)
		}
		for range 3 {
			_, err := decoder.Read()
			if errors.Is(err, io.EOF) {
				return
			}
		}
	})
}
