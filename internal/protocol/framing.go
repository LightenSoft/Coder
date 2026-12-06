package protocol

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// Decoder reads bounded LF-delimited messages. An unterminated final line is
// rejected instead of being treated as a complete NDJSON frame.
type Decoder struct {
	reader *bufio.Reader
	max    int
}

func NewDecoder(reader io.Reader) *Decoder {
	decoder, _ := NewDecoderWithMaxFrameSize(reader, MaxFrameBytes)
	return decoder
}

// NewDecoderWithMaxFrameSize creates a decoder with a frame limit no larger
// than the protocol-wide maximum.
func NewDecoderWithMaxFrameSize(reader io.Reader, maxFrameBytes int) (*Decoder, error) {
	if reader == nil {
		return nil, errors.New("protocol decoder requires a reader")
	}
	if maxFrameBytes <= 0 || maxFrameBytes > MaxFrameBytes {
		return nil, fmt.Errorf("maximum frame size must be between 1 and %d bytes", MaxFrameBytes)
	}
	return &Decoder{
		reader: bufio.NewReaderSize(reader, 4096),
		max:    maxFrameBytes,
	}, nil
}

// Read returns the next decoded message. Oversized input is drained through LF
// before returning so the next call starts at a frame boundary.
func (d *Decoder) Read() (Message, error) {
	line := make([]byte, 0, min(d.max, 4096))
	for {
		fragment, err := d.reader.ReadSlice('\n')
		terminated := err == nil
		chunk := fragment
		if terminated {
			chunk = chunk[:len(chunk)-1]
		}

		if len(line)+len(chunk) > d.max {
			if !terminated {
				_ = d.discardFrame()
			}
			return nil, ErrFrameTooLarge
		}
		line = append(line, chunk...)

		switch {
		case terminated:
			return DecodeMessage(line)
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 {
				return nil, io.EOF
			}
			return nil, ErrTruncatedFrame
		case err != nil:
			return nil, err
		}
	}
}

func (d *Decoder) discardFrame() error {
	for {
		_, err := d.reader.ReadSlice('\n')
		switch {
		case err == nil:
			return nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return io.EOF
		case err != nil:
			return err
		}
	}
}

// WriteMessage writes one validated JSON envelope followed by exactly one LF.
// Callers sharing a writer must serialize concurrent calls.
func WriteMessage(writer io.Writer, message Message) error {
	if writer == nil {
		return errors.New("protocol encoder requires a writer")
	}
	data, err := MarshalMessage(message)
	if err != nil {
		return err
	}
	frame := make([]byte, len(data)+1)
	copy(frame, data)
	frame[len(data)] = '\n'
	for len(frame) > 0 {
		n, writeErr := writer.Write(frame)
		if n < 0 || n > len(frame) {
			return fmt.Errorf("protocol writer returned invalid byte count %d", n)
		}
		if n > 0 {
			frame = frame[n:]
		}
		if writeErr != nil {
			return writeErr
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
