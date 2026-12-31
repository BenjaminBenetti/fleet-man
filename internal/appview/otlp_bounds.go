package appview

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const maxRecords = 1 << 16

// The byte limit alone permits eight million empty protobuf events in
// one span. Bound submessages before allocating them. At least two bytes
// per field means no additional walk for ordinary records.
func decodeRecord(b []byte, dst proto.Message) error {
	const depth = 32
	left := maxRecords
	if len(b) >= 2*left && !boundedMessage(b, dst.ProtoReflect().Descriptor(), depth, &left) {
		return errInvalidExport
	}
	return (proto.UnmarshalOptions{DiscardUnknown: true, RecursionLimit: depth}).Unmarshal(b, dst)
}

func boundedMessage(b []byte, desc protoreflect.MessageDescriptor, depth int, left *int) bool {
	if depth == 0 {
		return false
	}
	for len(b) > 0 {
		n, typ, l := protowire.ConsumeField(b)
		if l < 0 {
			return false
		}
		if typ == protowire.BytesType {
			if field := desc.Fields().ByNumber(n); field != nil && field.Message() != nil {
				*left--
				_, _, k := protowire.ConsumeTag(b)
				body, m := protowire.ConsumeBytes(b[k:l])
				if *left < 0 || m < 0 || !boundedMessage(body, field.Message(), depth-1, left) {
					return false
				}
			}
		}
		b = b[l:]
	}
	return true
}

// json.Unmarshal materializes the resource, scope and record slices
// before we can inspect their lengths. Limit collection sizes up front,
// including nested AnyValues. Leave syntax validation to encoding/json.
func boundedJSON(b []byte) bool {
	if len(b) < 2*maxRecords {
		return true
	}
	var commas [64]int
	depth, total := 0, 0
	quoted := false
	for i := 0; i < len(b); i++ {
		if quoted {
			switch b[i] {
			case '\\':
				i++
			case '"':
				quoted = false
			}
			continue
		}
		switch b[i] {
		case '"':
			quoted = true
		case '[', '{':
			depth++
			if depth == len(commas) {
				return false
			}
			commas[depth] = 0
		case ']', '}':
			depth--
			if depth < 0 {
				return false
			}
		case ',':
			commas[depth]++
			total++
			if commas[depth] >= maxRecords || total > 1<<20 {
				return false
			}
		}
	}
	return true
}
