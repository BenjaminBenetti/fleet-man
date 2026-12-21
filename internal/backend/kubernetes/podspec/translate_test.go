package podspec

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/BenjaminBenetti/fleet-man/internal/backend"
	"github.com/BenjaminBenetti/fleet-man/internal/execas"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/kubeshim"
	"github.com/BenjaminBenetti/fleet-man/internal/redact"
)

// hostRequirements raise the requests (clamped to the largest node that can
// run the image) and the disk.
func TestHostRequirements(t *testing.T) {
	in := baseInput(nil, nil, nil)
	in.Merged = json.RawMessage(`{"remoteUser":"vscode","hostRequirements":{"cpus":16,"memory":"68719476736","storage":"107374182400","gpu":true}}`)
	in.Facts.Nodes = []Node{
		{Arch: "amd64", AllocatableCPU: "7910m", AllocatableMemory: "29Gi"},
		{Arch: "arm64", AllocatableCPU: "64", AllocatableMemory: "256Gi"}, // cannot run the amd64 image
		{Arch: "amd64", AllocatableCPU: "bogus", AllocatableMemory: "30Gi"},
	}
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Pod.Resources.Requests; got["cpu"] != "7910m" || got["memory"] != "30Gi" {
		t.Errorf("requests %v, want the largest amd64 node's 7910m and 30Gi", got)
	}
	if res.Pod.DiskSize != "100Gi" {
		t.Errorf("disk %s, want hostRequirements.storage 100Gi", res.Pod.DiskSize)
	}
	joined := strings.Join(res.Pod.Warnings, "\n")
	for _, want := range []string{"hostRequirements.cpus 16", "hostRequirements.memory 64Gi", "hostRequirements.gpu"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no warning about %s in %q", want, joined)
		}
	}

	// Smaller than the connection's defaults: the defaults stay, and so
	// does the disk setting as written.
	in = baseInput(nil, nil, nil)
	in.Merged = json.RawMessage(`{"hostRequirements":{"cpus":0.25,"memory":"1gb","storage":"10gb","gpu":"optional"}}`)
	in.Cluster.DiskSize = "51200Mi"
	res, err = Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Pod.Resources.Requests; got["cpu"] != "500m" || got["memory"] != "2Gi" || res.Pod.DiskSize != "51200Mi" || len(res.Pod.Warnings) > 0 {
		t.Errorf("requests %v disk %s warnings %v", got, res.Pod.DiskSize, res.Pod.Warnings)
	}

	// An image with no metadata layers (busybox): the CLI's merge of no
	// values is -Infinity, which asks for nothing.
	in = baseInput(nil, nil, nil)
	in.Merged = json.RawMessage(`{"hostRequirements":{"cpus":null,"memory":"-Infinity","storage":"-Infinity"}}`)
	in.Cluster.DiskSize = "51200Mi"
	res, err = Translate(in)
	if err != nil {
		t.Fatalf("an image without metadata: %v", err)
	}
	if got := res.Pod.Resources.Requests; got["cpu"] != "500m" || got["memory"] != "2Gi" || res.Pod.DiskSize != "51200Mi" {
		t.Errorf("requests %v disk %s", got, res.Pod.DiskSize)
	}
}

// The dev container's limits: memory_limit (8Gi unset, "0" none) unless -m
// or the fleet's memory limit sets one (-m first), clamped to a LimitRange
// maximum the request fits under and never below the request; a CPU limit only from --cpus, --cpu-quota or
// resources.cpu_limit, never below the request; on GKE Autopilot limits
// equal requests, whatever the settings.
func TestInstanceLimits(t *testing.T) {
	cluster := func(memory, cpu string) func(*Input) {
		return func(in *Input) { in.Cluster.MemoryLimit, in.Cluster.Resources.CPULimit = memory, cpu }
	}
	limitRange := func(memory, cpu, def, ceiling string) func(*Input) {
		return func(in *Input) {
			cluster(memory, cpu)(in)
			in.Facts.LimitRangeMemoryLimit, in.Facts.LimitRangeMemoryMax = def, ceiling
		}
	}
	autopilot := func(memory, cpu string) func(*Input) {
		return func(in *Input) {
			cluster(memory, cpu)(in)
			in.Facts.Autopilot = true
		}
	}
	fleetLimit := func(gb float64, then func(*Input)) func(*Input) {
		return func(in *Input) {
			in.InstanceMemoryLimit = fleet.InstanceMemoryBytes(gb)
			if then != nil {
				then(in)
			}
		}
	}
	for _, tc := range []struct {
		name     string
		args     []string
		set      func(*Input)
		mem, cpu string // the limits, "" for none
		req      string // the memory request when it is not 2Gi
		warn     string // a warning the translation gives
	}{
		{name: "default", mem: "8Gi"},
		{name: "memory_limit", set: cluster("12Gi", ""), mem: "12Gi"},
		{name: "memory_limit off", set: cluster("0", "")},
		{name: "memory_limit below the request", set: cluster("1Gi", ""), mem: "2Gi"},
		{name: "-m", args: []string{"-m", "16g"}, mem: "16Gi"},
		{name: "-m with memory_limit off", args: []string{"-m", "4g"}, set: cluster("0", ""), mem: "4Gi"},
		{name: "cpu_limit", set: cluster("", "2"), mem: "8Gi", cpu: "2"},
		{name: "cpu_limit off", set: cluster("", "0"), mem: "8Gi"},
		{name: "cpu_limit below the request", set: cluster("", "250m"), mem: "8Gi", cpu: "500m"},
		{name: "--cpus", args: []string{"--cpus", "1.5"}, set: cluster("", "4"), mem: "8Gi", cpu: "1500m"},
		{name: "--cpu-quota", args: []string{"--cpu-quota", "300000"}, set: cluster("", "1"), mem: "8Gi", cpu: "3"},
		{name: "LimitRange default below", set: limitRange("", "", "1Gi", ""), mem: "8Gi"},
		{name: "LimitRange default, memory_limit off", set: limitRange("0", "", "4Gi", "")},
		{name: "LimitRange default below the request, memory_limit off", set: limitRange("0", "", "1Gi", ""), mem: "2Gi",
			warn: "LimitRange: default memory limit 1Gi is below the 2Gi request → fleet sets 2Gi (memory_limit is off on prod-eu)"},
		{name: "LimitRange maximum below", set: limitRange("", "", "4Gi", "4Gi"), mem: "4Gi",
			warn: "LimitRange: maximum memory 4Gi → memory limit clamped from 8Gi (memory_limit on prod-eu)"},
		{name: "LimitRange maximum above", set: limitRange("", "", "", "16Gi"), mem: "8Gi"},
		// Admission refuses these: the request, or the devcontainer's own
		// -m, is above the maximum.
		{name: "LimitRange maximum below the request", set: limitRange("", "", "", "1Gi"), mem: "2Gi"},
		{name: "LimitRange maximum below -m", args: []string{"-m", "6g"}, set: limitRange("", "", "", "4Gi"), mem: "6Gi"},
		{name: "Autopilot", set: autopilot("", ""), mem: "4Gi", cpu: "500m", req: "4Gi",
			warn: "GKE Autopilot: limits equal requests (500m CPU, 4Gi memory)"},
		{name: "Autopilot ignores the limit settings", set: autopilot("12Gi", "2"), mem: "4Gi", cpu: "500m", req: "4Gi",
			warn: "GKE Autopilot: limits equal requests (500m CPU, 4Gi memory)"},
		// The fleet's memory limit stands in for -m: ahead of memory_limit,
		// behind the run's own -m.
		{name: "fleet limit", set: fleetLimit(12, nil), mem: "12Gi"},
		{name: "fleet limit over memory_limit", set: fleetLimit(12, cluster("6Gi", "")), mem: "12Gi"},
		{name: "fleet limit with memory_limit off", set: fleetLimit(3, cluster("0", "")), mem: "3Gi"},
		{name: "fleet limit, fractional", set: fleetLimit(1.5, nil), mem: "1536Mi", req: "1536Mi",
			warn: "the fleet's memory limit 1536Mi: the memory request is lowered from 2Gi to the limit"},
		{name: "-m wins over the fleet limit", args: []string{"-m", "4g"}, set: fleetLimit(12, nil), mem: "4Gi"},
		{name: "fleet limit above the LimitRange maximum", set: fleetLimit(12, limitRange("", "", "", "8Gi")), mem: "8Gi",
			warn: "LimitRange: maximum memory 8Gi → memory limit clamped from 12Gi (the fleet's memory limit)"},
		{name: "fleet limit below the LimitRange maximum", set: fleetLimit(6, limitRange("", "", "", "8Gi")), mem: "6Gi"},
		{name: "fleet limit below the request", set: fleetLimit(1, nil), mem: "1Gi", req: "1Gi",
			warn: "the fleet's memory limit 1Gi: the memory request is lowered from 2Gi to the limit"},
		{name: "Autopilot with a fleet limit", set: fleetLimit(6, autopilot("12Gi", "")), mem: "6Gi", cpu: "500m", req: "6Gi",
			warn: "GKE Autopilot: limits equal requests (500m CPU, 6Gi memory)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput(tc.args, nil, nil)
			if tc.set != nil {
				tc.set(&in)
			}
			res, err := Translate(in)
			if err != nil {
				t.Fatal(err)
			}
			got := res.Pod.Resources
			if got.Limits["memory"] != tc.mem || got.Limits["cpu"] != tc.cpu {
				t.Errorf("limits %v, want memory %q cpu %q", got.Limits, tc.mem, tc.cpu)
			}
			if req := orDefault(tc.req, "2Gi"); got.Requests["memory"] != req {
				t.Errorf("memory request %s, want %s", got.Requests["memory"], req)
			}
			warnings := strings.Join(res.Pod.Warnings, "\n")
			if (tc.warn == "") != (warnings == "") || !strings.Contains(warnings, tc.warn) {
				t.Errorf("warnings %q, want %q", warnings, tc.warn)
			}
		})
	}
}

// The memory limit is never below the request, --memory-reservation's too,
// whatever a LimitRange's default.
func TestLimitRangeLimitCoversTheRequest(t *testing.T) {
	in := baseInput([]string{"--memory-reservation", "12g"}, nil, nil)
	in.Facts.LimitRangeMemoryLimit = "4Gi"
	in.Cluster.MemoryLimit = "6Gi"
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Pod.Resources; got.Requests["memory"] != "12Gi" || got.Limits["memory"] != "12Gi" {
		t.Errorf("resources %v, want request and limit 12Gi", got)
	}
}

func TestConnectionSettingsThatDoNotRead(t *testing.T) {
	for _, set := range []func(*fleet.KubeCluster){
		func(k *fleet.KubeCluster) { k.Resources.CPURequest = "half" },
		func(k *fleet.KubeCluster) { k.Resources.MemoryRequest = "2GB" },
		func(k *fleet.KubeCluster) { k.DiskSize = "big" },
	} {
		in := baseInput(nil, nil, nil)
		set(in.Cluster)
		_, err := Translate(in)
		if rs := Refusals(err); len(rs) != 1 || rs[0].Code != CodeSettings {
			t.Errorf("got %v, want a %s refusal", err, CodeSettings)
		}
	}
	// No connection at all reads as every default.
	in := baseInput(nil, nil, nil)
	in.Cluster = nil
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pod.DiskSize != fleet.DefaultKubeDiskSize || res.Pod.Resources.Requests["memory"] != fleet.DefaultKubeMemoryRequest {
		t.Errorf("defaults: %+v", res.Pod.Resources)
	}
}

// An image VOLUME is an anonymous volume unless a mount covers its path.
func TestImageVolumes(t *testing.T) {
	in := baseInput([]string{"--mount", "type=volume,source=pg,target=/var/lib/postgresql/data"}, nil, nil)
	in.Image.Config.Volumes = map[string]struct{}{"/var/lib/postgresql/data": {}, "/var/log/app/": {}}
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	var got []Mount
	for _, m := range res.Pod.Mounts {
		if m.Kind == MountVolume || m.Kind == MountSharedVolume {
			got = append(got, m)
		}
	}
	want := []Mount{
		{Kind: MountSharedVolume, Target: "/var/lib/postgresql/data", Source: "pg", SubPath: ".vol/" + sha8("pg"), CopyUp: true},
		{Kind: MountVolume, Target: "/var/log/app", SubPath: "vol/anon-" + sha8("/var/log/app"), CopyUp: true, Anonymous: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("volumes\n got %+v\nwant %+v", got, want)
	}
}

// exec.json is what `devcontainer exec` knows: the merged remoteUser,
// remoteEnv (null entries left out, with a warning) and userEnvProbe, the
// container's user and directory, and fleet's agent socket.
func TestExecSpec(t *testing.T) {
	in := baseInput([]string{"-u", "app:staff", "-w", "/srv"}, nil, nil)
	in.Merged = json.RawMessage(`{"remoteUser":"vscode","userEnvProbe":"loginShell","remoteEnv":{"A":"1","FROM":"${containerEnv:PATH}","GONE":null}}`)
	in.SSHAuthSock = "/fleet-mounts/control/ssh-agent.sock"
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	var spec execas.Spec
	if err := json.Unmarshal(res.Secrets.Spec[ExecFile], &spec); err != nil {
		t.Fatal(err)
	}
	want := execas.Spec{
		RemoteUser: "vscode", ContainerUser: "app:staff", WorkspaceFolder: "/workspaces/app", WorkingDir: "/srv",
		UserEnvProbe: execas.ProbeLoginShell, RemoteEnv: map[string]string{"A": "1", "FROM": "${containerEnv:PATH}"},
		SSHAuthSock: "/fleet-mounts/control/ssh-agent.sock",
	}
	if !reflect.DeepEqual(spec, want) {
		t.Errorf("exec.json\n got %+v\nwant %+v", spec, want)
	}
	if !strings.Contains(strings.Join(res.Pod.Warnings, "\n"), "remoteEnv GONE") {
		t.Errorf("no warning about the null remoteEnv: %v", res.Pod.Warnings)
	}

	in.Merged = json.RawMessage(`{"userEnvProbe":"bogus"}`)
	if _, err := Translate(in); len(Refusals(err)) != 1 || Refusals(err)[0].Code != CodeSettings {
		t.Errorf("an unknown userEnvProbe: %v", err)
	}
}

// TestExecSpecKeepsCodexSQLitePodLocal: on a fleet share mounted from
// several nodes, with Codex's home on it, every command gets
// CODEX_SQLITE_HOME below its home (the instance's own disk); one node's
// share, or no Codex mount, sets nothing.
func TestExecSpecKeepsCodexSQLitePodLocal(t *testing.T) {
	codex := []backend.Mount{{LocalPath: "/h/.fleet/workspaces/f/.codex", ContainerPath: "/home/vscode/.codex", Scope: backend.MountScopeFleetShared, SubPath: ".codex"}}
	claude := []backend.Mount{{LocalPath: "/h/.fleet/workspaces/f/.claude", ContainerPath: "/home/vscode/.claude", Scope: backend.MountScopeFleetShared, SubPath: ".claude"}}
	for _, tc := range []struct {
		name   string
		multi  bool
		mounts []backend.Mount
		want   map[string]string
	}{
		{"multi-node with Codex", true, codex, map[string]string{CodexSQLiteHomeEnv: CodexSQLiteHome}},
		{"single-node", false, codex, nil},
		{"no Codex mount", true, claude, nil},
	} {
		in := baseInput(nil, nil, nil)
		in.MultiNodeShare, in.FleetMounts = tc.multi, tc.mounts
		res, err := Translate(in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var spec execas.Spec
		if err := json.Unmarshal(res.Secrets.Spec[ExecFile], &spec); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(spec.HomeEnv, tc.want) {
			t.Errorf("%s: home_env %v, want %v", tc.name, spec.HomeEnv, tc.want)
		}
	}
}

// The spec Secret holds the five files; capture.json is redacted and
// inspect.json is the container docker would have created.
func TestSpecSecretFiles(t *testing.T) {
	in := baseInput([]string{"-e", "TOKEN=hunter22"}, []kubeshim.EnvVar{{Name: "TOKEN", Value: "hunter22", Source: "flag"}},
		map[string]string{"devcontainer.metadata": `[{"containerEnv":{"TOKEN":"hunter22"}}]`})
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sortedKeys(res.Secrets.Spec), " "); got != "capture.json exec.json inspect.json merged.json pid1.json" {
		t.Errorf("spec files %s", got)
	}
	capture := string(res.Secrets.Spec[CaptureFile])
	if strings.Contains(capture, "hunter22") || !strings.Contains(capture, redact.Placeholder) {
		t.Errorf("capture.json is not redacted: %s", capture)
	}
	var c kubeshim.Container
	if err := json.Unmarshal(res.Secrets.Spec[InspectFile], &c); err != nil {
		t.Fatal(err)
	}
	if c.Labels["devcontainer.metadata"] == "" || !containsString(c.Env, "TOKEN=hunter22") || c.User != "root" {
		t.Errorf("inspect.json %+v", c)
	}
	if string(res.Secrets.Env["TOKEN"]) != "hunter22" || len(res.Secrets.Env) != 1 {
		t.Errorf("env Secret %q", res.Secrets.Env)
	}
	if string(res.Secrets.Spec[MergedFile]) != string(in.Merged) {
		t.Errorf("merged.json %s", res.Secrets.Spec[MergedFile])
	}

	// A spec that does not fit in a Secret is refused.
	in.Merged = json.RawMessage(`{"name":"` + strings.Repeat("x", maxSecretData) + `"}`)
	if _, err := Translate(in); len(Refusals(err)) != 1 || Refusals(err)[0].Code != CodeSpecTooLarge {
		t.Errorf("an oversized spec: %v", err)
	}
}

func TestEnvKey(t *testing.T) {
	for name, want := range map[string]string{
		"PATH": "PATH", "my.var-1": "my.var-1", "_X": "_X",
	} {
		if got := envKey(name); got != want {
			t.Errorf("envKey(%q) = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"with space", "x-already-hashed-looking", "ünïcode", strings.Repeat("A", 254), "a/b", ".", "..", "..x"} {
		got := envKey(name)
		if !strings.HasPrefix(got, "x-") || len(got) != 18 || !secretKeyRE.MatchString(got) {
			t.Errorf("envKey(%q) = %q, want x-<16 hex>", name, got)
		}
	}
	if envKey("a b") == envKey("a  b") {
		t.Error("two names share a key")
	}
}

// A host-network pod is in the node's UTS namespace: pod-init must never
// set a hostname there, however privileged the pod is.
func TestHostNetworkNeverRenamesTheNode(t *testing.T) {
	for _, grant := range [][]string{{"--privileged"}, {"--cap-add", "SYS_ADMIN"}} {
		args := append([]string{"--network", "host", "-h", "devbox", "--domainname", "corp.example"}, grant...)
		in := baseInput(args, nil, nil)
		in.Facts.Local = true
		res, err := Translate(in)
		if err != nil {
			t.Fatalf("%v: %v", grant, err)
		}
		if !res.Pod.HostNetwork || res.Pod.PID1.Hostname != "" || res.Pod.PID1.Domainname != "" {
			t.Errorf("%v: hostNetwork %v, pid1 hostname %q domainname %q; want no name set on a host-network pod",
				grant, res.Pod.HostNetwork, res.Pod.PID1.Hostname, res.Pod.PID1.Domainname)
		}
	}
}

// A log driver's options carry its credentials: messages name them by key.
func TestLogOptValuesStayOutOfWarnings(t *testing.T) {
	res, err := Translate(baseInput([]string{"--log-driver", "splunk", "--log-opt", "splunk-token=hunter22"}, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Pod.Warnings, "\n")
	if strings.Contains(joined, "hunter22") || !strings.Contains(joined, "splunk-token") {
		t.Errorf("warnings %q, want the key without its value", joined)
	}
}

func TestNoCommand(t *testing.T) {
	in := baseInput(nil, nil, nil)
	in.Capture.Args = []string{"--entrypoint=", baseImage}
	if _, err := Translate(in); len(Refusals(err)) != 1 || Refusals(err)[0].Code != CodeNoCommand {
		t.Errorf("a run with nothing to run: %v", err)
	}
}

func TestImageStopSignal(t *testing.T) {
	in := baseInput(nil, nil, nil)
	in.Image.Config.StopSignal = "SIGWHAT"
	res, err := Translate(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pod.PID1.StopSignal != "" || len(res.Pod.Warnings) != 1 {
		t.Errorf("an image stop signal that is not one: %q %v", res.Pod.PID1.StopSignal, res.Pod.Warnings)
	}
	// --stop-signal wins over the image's.
	in = baseInput([]string{"--stop-signal", "SIGINT"}, nil, nil)
	in.Image.Config.StopSignal = "SIGQUIT"
	if res, err := Translate(in); err != nil || res.Pod.PID1.StopSignal != "SIGINT" {
		t.Errorf("stop signal %v, %v", res, err)
	}
}

// The ${devcontainerId} Translate computes is the CLI's: the recorded
// docker-in-docker capture's /var/lib/docker volume is named after it.
func TestDevcontainerIDIsTheCLIs(t *testing.T) {
	rc := loadRecorded(t, "fixture-dind")
	id := devcontainerID(rc.Capture.Labels)
	if len(id) != 52 || !strings.Contains(strings.Join(rc.Capture.Args, " "), "dind-var-lib-docker-"+id) {
		t.Errorf("devcontainerID = %s, not the one in %v", id, rc.Capture.Args)
	}
	if devcontainerID(map[string]string{}) != "" {
		t.Error("a run without id labels has a devcontainerId")
	}
	// JSON.stringify escapes neither < > & nor U+2028.
	if got := jsJSONObject(map[string]string{"b": "<&> ", "a": "q\"\\\n\x01"}); got != `{"a":"q\"\\\n\u0001","b":"<&>`+" "+`"}` {
		t.Errorf("jsJSONObject = %s", got)
	}
}

// Property: whatever the run's environment holds, no value reaches the pod
// model (and so no kubelet-expanded field of the rendered pod) or
// capture.json; every value reaches the env Secret under its key.
func TestEnvValuesStayInTheEnvSecret(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []rune("abcXYZ019 $()={}[]\"'\\\n\t:,;/._-ü✓")
	word := func(n int) string {
		r := make([]rune, n)
		for i := range r {
			r[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(r)
	}
	for i := 0; i < 300; i++ {
		var args []string
		var env []kubeshim.EnvVar
		seen := map[string]bool{}
		for j := 0; j < 1+rng.Intn(5); j++ {
			name := "V" + strings.Map(func(r rune) rune {
				if r == '=' || r == 0 {
					return '_'
				}
				return r
			}, word(1+rng.Intn(6)))
			if seen[name] {
				continue
			}
			seen[name] = true
			value := "$(SECRET" + word(4+rng.Intn(20)) + ")"
			args = append(args, "-e", name+"="+value)
			env = append(env, kubeshim.EnvVar{Name: name, Value: value, Source: "flag"})
		}
		in := baseInput(args, env, map[string]string{"devcontainer.metadata": `[{"containerEnv":` + jsonString(envMap(env)) + `}]`})
		res, err := Translate(in)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		checkNoEnvValues(t, "property", res, in)
		for _, e := range res.Pod.Env {
			if strings.Contains(e.Key, "$(") || !secretKeyRE.MatchString(e.Key) {
				t.Fatalf("case %d: key %q", i, e.Key)
			}
		}
	}
}

func envMap(env []kubeshim.EnvVar) map[string]string {
	m := map[string]string{}
	for _, e := range env {
		m[e.Name] = e.Value
	}
	return m
}

// FuzzTranslate runs arbitrary docker run options through the table: it
// never panics, and a translation keeps every environment value out of the
// pod model.
func FuzzTranslate(f *testing.F) {
	for _, c := range optionCases {
		f.Add(strings.Join(c.args, "\x00"))
	}
	f.Fuzz(func(t *testing.T, joined string) {
		var extra []string
		if joined != "" {
			extra = strings.Split(joined, "\x00")
		}
		if _, err := kubeshim.ParseRun(append(append([]string{}, extra...), "img")); err != nil {
			return
		}
		res, err := Translate(baseInput(extra, nil, nil))
		if err == nil && len(res.Pod.Options) == 0 {
			t.Fatal("no option outcomes")
		}
	})
}
