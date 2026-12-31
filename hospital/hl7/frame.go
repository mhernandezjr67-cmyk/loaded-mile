package hl7

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// Over a plain connection each message stands between two marks: 0x0B before it, and
// 0x1C 0x0D after it. This is called MLLP.
const (
	begin = 0x0b
	end   = 0x1c
	cr    = 0x0d
)

// ErrTooLong is a message longer than MaxMessage. The connection has to be closed,
// because nobody knows where the next one begins.
var ErrTooLong = errors.New("the message is too long")

// ReadFrame reads the next message from a connection. Anything between messages, such as
// the line feeds some systems send to keep a line open, is passed over.
func ReadFrame(r *bufio.Reader) ([]byte, error) {
	for {
		c, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if c == begin {
			break
		}
	}
	var out []byte
	for {
		part, err := r.ReadSlice(end)
		if len(out)+len(part) > MaxMessage {
			return nil, ErrTooLong
		}
		out = append(out, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF // half a message: the sender will send it again
			}
			return nil, err
		}
		next, err := r.Peek(1)
		if err != nil || next[0] == cr {
			if err == nil {
				r.Discard(1) //nolint:errcheck // it was just looked at
			}
			// A new message that begins inside this one means the first was cut off.
			out = out[:len(out)-1]
			if i := bytes.LastIndexByte(out, begin); i >= 0 {
				out = out[i+1:]
			}
			return out, nil
		}
	}
}

// WriteFrame puts the marks around a message.
func WriteFrame(w io.Writer, b []byte) error {
	_, err := w.Write(append(append([]byte{begin}, b...), end, cr))
	return err
}

// Split parts a file with many messages, with or without marks and batch lines.
func Split(b []byte) [][]byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\r"))
	b = bytes.ReplaceAll(b, []byte("\n"), []byte("\r"))
	var out [][]byte
	var now []byte
	for l := range bytes.SplitSeq(b, []byte{'\r'}) {
		l = bytes.Trim(l, "\x0b\x1c\ufeff ")
		if len(l) < 3 {
			continue
		}
		switch string(l[:3]) {
		case "FHS", "BHS", "BTS", "FTS":
			continue
		case "MSH":
			if now != nil {
				out = append(out, now)
			}
			now = []byte{}
		}
		if now != nil {
			now = append(append(now, l...), '\r')
		}
	}
	if now != nil {
		out = append(out, now)
	}
	return out
}
