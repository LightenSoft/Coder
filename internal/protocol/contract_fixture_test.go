package protocol

import (
	"bufio"
	"os"
	"testing"
)

func TestSharedContractFixtures(t *testing.T) {
	file, err := os.Open("testdata/contract.ndjson")
	if err != nil {
		t.Fatalf("open shared protocol fixtures: %v", err)
	}
	defer file.Close()

	counts := map[MessageType]int{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), MaxFrameBytes+1)
	for line := 1; scanner.Scan(); line++ {
		message, err := DecodeMessage(scanner.Bytes())
		if err != nil {
			t.Fatalf("decode shared fixture line %d: %v", line, err)
		}
		counts[message.messageType()]++
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read shared protocol fixtures: %v", err)
	}

	want := map[MessageType]int{
		MessageRequest:  3,
		MessageResponse: 3,
		MessageError:    1,
		MessageEvent:    1,
	}
	for messageType, count := range want {
		if counts[messageType] != count {
			t.Errorf("fixture count for %q = %d, want %d", messageType, counts[messageType], count)
		}
	}
	if len(counts) != len(want) {
		t.Fatalf("fixture message types = %#v, want exactly %#v", counts, want)
	}
}
