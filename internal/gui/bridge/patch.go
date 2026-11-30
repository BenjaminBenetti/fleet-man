package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// aborted reports whether err refused a write over a concurrent change.
func aborted(err error) bool { return status.Code(err) == codes.Aborted }

// mergePatch applies a JSON merge patch (RFC 7396, lowerCamel field names) to
// m in place: null clears a field, an object patches a message, and anything
// else replaces the field. Fields the patch does not name keep their value,
// including ones this build does not know.
func mergePatch(m protoreflect.Message, patch json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(patch, &fields); err != nil {
		return fmt.Errorf("bad patch: %w", err)
	}
	for name, raw := range fields {
		fd := m.Descriptor().Fields().ByJSONName(name)
		if fd == nil {
			return fmt.Errorf("%s has no field %q", m.Descriptor().Name(), name)
		}
		raw = bytes.TrimSpace(raw)
		if bytes.Equal(raw, []byte("null")) {
			m.Clear(fd)
			continue
		}
		isMessage := fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap()
		if isMessage && len(raw) > 0 && raw[0] == '{' {
			if err := mergePatch(m.Mutable(fd).Message(), raw); err != nil {
				return err
			}
			continue
		}
		tmp := m.New()
		body, err := json.Marshal(map[string]json.RawMessage{name: raw})
		if err != nil {
			return err
		}
		if err := unmarshaler.Unmarshal(body, tmp.Interface()); err != nil {
			return fmt.Errorf("bad value for %q: %w", name, err)
		}
		if !tmp.Has(fd) {
			m.Clear(fd)
			continue
		}
		m.Set(fd, proto.Clone(tmp.Interface()).ProtoReflect().Get(fd))
	}
	return nil
}
