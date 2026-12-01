package fleetgrpc

import "embed"

//go:embed *.proto
var protoFiles embed.FS

// ProtoFiles is the source of the contract, by file name: what agents read to
// learn the API, comments included.
func ProtoFiles() map[string][]byte {
	out := map[string][]byte{}
	entries, _ := protoFiles.ReadDir(".")
	for _, e := range entries {
		if body, err := protoFiles.ReadFile(e.Name()); err == nil {
			out[e.Name()] = body
		}
	}
	return out
}
