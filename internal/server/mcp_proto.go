package server

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// maxSpecChars lets a client that caps results show the whole spec
// (anthropic/maxResultSizeChars).
const maxSpecChars = 400_000

type FleetProtoSpecInput struct {
	Name string `json:"name,omitempty" jsonschema:"only this RPC, message or enum, with every type it uses (GetState, Instance); comma separated for several"`
	File string `json:"file,omitempty" jsonschema:"only this file (domain.proto)"`
}

// mcpProtoSpec answers with the .proto source of the daemon's gRPC contract.
func (s *service) mcpProtoSpec(_ context.Context, _ *mcp.CallToolRequest, in FleetProtoSpecInput) (*mcp.CallToolResult, any, error) {
	spec, err := protoSpec(in)
	if err != nil {
		return nil, nil, err
	}
	head := fmt.Sprintf("// The gRPC contract of fleet %s (package fleetgrpc, service FleetService).\n\n", version.Version)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: head + spec}}}, nil, nil
}

func protoSpec(in FleetProtoSpecInput) (string, error) {
	files := fleetgrpc.ProtoFiles()
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	// The service first: it says what there is.
	slices.SortStableFunc(names, func(a, b string) int {
		return boolRank(b == "service.proto") - boolRank(a == "service.proto")
	})
	switch {
	case in.Name != "" && in.File != "":
		return "", fmt.Errorf("pass name or file, not both")
	case in.Name != "":
		return protoNamed(files, names, strings.Split(in.Name, ","))
	case in.File != "":
		body, ok := files[in.File]
		if !ok {
			return "", fmt.Errorf("no file %q: there are %s", in.File, strings.Join(names, ", "))
		}
		return string(body), nil
	}
	var out strings.Builder
	for _, n := range names {
		fmt.Fprintf(&out, "// ==== %s ====\n\n%s\n", n, files[n])
	}
	return out.String(), nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// protoBlock is one declaration of a .proto file with the comment above it.
type protoBlock struct {
	file string
	text string
}

var (
	protoDecl = regexp.MustCompile(`^(message|enum|service) (\w+) \{`)
	protoRPC  = regexp.MustCompile(`^  rpc (\w+)\(`)
)

// protoBlocks finds the messages, enums and RPCs by name. It knows no more of
// the language than how these files are written: a declaration starts a line.
func protoBlocks(files map[string][]byte, names []string) (blocks map[string]protoBlock, order []string) {
	blocks = map[string]protoBlock{}
	for _, file := range names {
		lines := strings.Split(string(files[file]), "\n")
		for i := 0; i < len(lines); i++ {
			m := protoDecl.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			end := i
			for end < len(lines)-1 && lines[end] != "}" && !strings.HasSuffix(lines[end], "{}") {
				end++
			}
			if m[1] == "service" {
				for j := i; j <= end; j++ {
					r := protoRPC.FindStringSubmatch(lines[j])
					if r == nil {
						continue
					}
					last := j
					for last < end && !strings.HasSuffix(lines[last], ";") && !strings.HasSuffix(lines[last], "}") {
						last++
					}
					blocks[r[1]] = protoBlock{file, strings.Join(lines[commentStart(lines, j):last+1], "\n")}
					order = append(order, r[1])
				}
			} else {
				blocks[m[2]] = protoBlock{file, strings.Join(lines[commentStart(lines, i):end+1], "\n")}
				order = append(order, m[2])
			}
			i = end
		}
	}
	return blocks, order
}

// commentStart is where the comment right above line i starts.
func commentStart(lines []string, i int) int {
	for i > 0 && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "//") {
		i--
	}
	return i
}

// protoNamed is the declarations called wanted, and of every type they use.
func protoNamed(files map[string][]byte, names, wanted []string) (string, error) {
	blocks, order := protoBlocks(files, names)
	need := map[string]bool{}
	for _, name := range wanted {
		name = strings.TrimSpace(name)
		name = name[strings.LastIndexByte(name, '.')+1:]
		if _, ok := blocks[name]; !ok {
			return "", fmt.Errorf("no RPC, message or enum %q%s", name, protoSuggestion(order, name))
		}
		need[name] = true
		if d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName("fleetgrpc." + name)); err == nil {
			needTypes(d, need)
		}
		svc := fleetgrpc.File_service_proto.Services().ByName("FleetService")
		if m := svc.Methods().ByName(protoreflect.Name(name)); m != nil {
			needTypes(m.Input(), need)
			needTypes(m.Output(), need)
		}
	}
	var out strings.Builder
	file := ""
	for _, name := range order {
		if !need[name] {
			continue
		}
		b := blocks[name]
		if b.file != file {
			file = b.file
			fmt.Fprintf(&out, "// ==== %s ====\n\n", file)
		}
		out.WriteString(b.text + "\n\n")
	}
	return out.String(), nil
}

// needTypes adds a type of this package, and those of its fields.
func needTypes(d protoreflect.Descriptor, need map[string]bool) {
	// A nested type is in the text of the one around it.
	top := d
	for {
		p, ok := top.Parent().(protoreflect.MessageDescriptor)
		if !ok {
			break
		}
		top = p
	}
	if top.ParentFile().Package() != "fleetgrpc" {
		return
	}
	name := string(top.Name())
	if need["\x00"+string(d.FullName())] {
		return
	}
	need["\x00"+string(d.FullName())] = true
	need[name] = true
	m, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		return
	}
	for i := range m.Fields().Len() {
		f := m.Fields().Get(i)
		if f.Message() != nil {
			needTypes(f.Message(), need)
		}
		if f.Enum() != nil {
			needTypes(f.Enum(), need)
		}
	}
	for i := range m.Messages().Len() {
		needTypes(m.Messages().Get(i), need)
	}
}

func protoSuggestion(order []string, name string) string {
	var near []string
	for _, n := range order {
		if strings.Contains(strings.ToLower(n), strings.ToLower(name)) {
			near = append(near, n)
		}
	}
	if len(near) == 0 {
		return ": without a name the tool returns the whole spec"
	}
	return ": did you mean " + strings.Join(near[:min(len(near), 8)], ", ") + "?"
}
