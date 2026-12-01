package server

import (
	"context"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

func TestMCPProtoSpec(t *testing.T) {
	isolateFleetDir(t)
	cs := mcpConnect(t, newService())
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "fleet_proto_spec", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return toolText(res), res.IsError
	}

	full, _ := call(nil)
	for name, body := range fleetgrpc.ProtoFiles() {
		if !strings.Contains(full, string(body)) {
			t.Errorf("the full spec lacks %s", name)
		}
	}

	one, _ := call(map[string]any{"name": "GetState"})
	for _, want := range []string{"rpc GetState(", "message GetStateReply {", "message Instance {", "enum InstanceStatus {", "// GetState is the one-stop snapshot"} {
		if !strings.Contains(one, want) {
			t.Errorf("GetState lacks %q", want)
		}
	}
	if strings.Contains(one, "rpc Shutdown(") || strings.Contains(one, "message ShutdownRequest") || len(one) > len(full)/2 {
		t.Errorf("GetState is not narrowed: %d of %d bytes", len(one), len(full))
	}

	two, _ := call(map[string]any{"name": "fleetgrpc.ExecResize, InstanceStatus"})
	if !strings.Contains(two, "message ExecResize {\n  uint32 rows = 1;\n  uint32 cols = 2;\n}") || !strings.Contains(two, "enum InstanceStatus {") || strings.Contains(two, "message Instance {") {
		t.Errorf("two types: %s", two)
	}

	if file, _ := call(map[string]any{"file": "armada.proto"}); !strings.Contains(file, string(fleetgrpc.ProtoFiles()["armada.proto"])) {
		t.Errorf("armada.proto: %s", file)
	}

	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"name": "getstat"}, "did you mean GetState"},
		{map[string]any{"name": "Nothing Like It"}, "whole spec"},
		{map[string]any{"file": "x.proto"}, "service.proto"},
		{map[string]any{"file": "jobs.proto", "name": "GetState"}, "not both"},
	} {
		if text, isErr := call(tc.args); !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("%v: %v %q, want an error with %q", tc.args, isErr, text, tc.want)
		}
	}
}

// Every declaration of the contract is found in the text.
func TestProtoBlocksAreComplete(t *testing.T) {
	files := fleetgrpc.ProtoFiles()
	var names []string
	for n := range files {
		names = append(names, n)
	}
	blocks, _ := protoBlocks(files, names)
	protoregistry.GlobalFiles.RangeFilesByPackage("fleetgrpc", func(f protoreflect.FileDescriptor) bool {
		if _, ok := files[f.Path()]; !ok {
			t.Errorf("%s is not embedded", f.Path())
		}
		check := func(name protoreflect.Name) {
			if _, ok := blocks[string(name)]; !ok {
				t.Errorf("%s: %s is not found", f.Path(), name)
			}
		}
		for i := range f.Messages().Len() {
			check(f.Messages().Get(i).Name())
		}
		for i := range f.Enums().Len() {
			check(f.Enums().Get(i).Name())
		}
		for i := range f.Services().Len() {
			for j := range f.Services().Get(i).Methods().Len() {
				check(f.Services().Get(i).Methods().Get(j).Name())
			}
		}
		return true
	})
}
