package appview

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// AttachKey is shared only with the pinned exec, over stdin. Each side
// proves receipt of its half before the helper processes commands.
type AttachKey [32]byte

// RunAttached keeps this exec in the foreground, under the container
// runtime's supervision. Only the stream changes. Both the helper and
// its lease are the same as with an ordinary stdin/stdout connection.
func RunAttached(ctx context.Context, dir, name string, input io.Reader) error {
	id, err := hex.DecodeString(strings.TrimPrefix(name, "app-"))
	if err != nil || len(id) != 8 || !strings.HasPrefix(name, "app-") {
		return errors.New("invalid application socket")
	}
	var key AttachKey
	if _, err := io.ReadFull(input, key[:]); err != nil {
		return err
	}
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "unix", dir+"/"+name)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(key[:16]); err != nil {
		return err
	}
	var proof [16]byte
	if _, err := io.ReadFull(c, proof[:]); err != nil || subtle.ConstantTimeCompare(proof[:], key[16:]) != 1 {
		return errors.New("unexpected application socket")
	}
	if _, err := c.Write([]byte{1}); err != nil {
		return err
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		return err
	}
	return RunHelper(ctx, c, c)
}
