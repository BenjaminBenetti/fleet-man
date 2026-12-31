package desktop

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// A clipboard stream is bound to one desktop. The helper greets the viewer
// before it sends any text so an old helper can safely fall back to one-shot
// clipboard commands. Replies use the same status codes as those commands.
const (
	ClipboardHello      = '1'
	ClipboardGet        = 'G'
	ClipboardSet        = 'S'
	ClipboardBeforeCopy = 'B' // read and watch for a new selection, even with the same bytes
	ClipboardChanged    = 'C' // successful get after a new selection was offered
)

func ClipboardStreamArgs(id string) []string { return helperArgs("clipboard-stream", id) }

// ClipboardFrame uses a byte count so Unicode, embedded newlines and empty
// selections survive unchanged and no backend needs to deliver stdin EOF.
type ClipboardFrame struct {
	Code int
	Text string
}

func (m ClipboardFrame) Encode() []byte {
	buf := make([]byte, 5+len(m.Text))
	buf[0] = byte(m.Code)
	binary.BigEndian.PutUint32(buf[1:], uint32(len(m.Text)))
	copy(buf[5:], m.Text)
	return buf
}

func ReadClipboardFrame(r io.Reader) (ClipboardFrame, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ClipboardFrame{}, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	if size > MaxClipboardBytes {
		return ClipboardFrame{}, errors.New("clipboard text exceeds 256 KiB")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return ClipboardFrame{}, err
	}
	text := string(data)
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return ClipboardFrame{}, errors.New("clipboard must contain UTF-8 text")
	}
	return ClipboardFrame{Code: int(header[0]), Text: text}, nil
}
