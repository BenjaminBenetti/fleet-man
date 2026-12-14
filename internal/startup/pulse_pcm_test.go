package startup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the real setup shell, including its checksum gate, scratch space
// and cache, without reaching the network or invoking a system package manager.
func pulseBuildEnv(t *testing.T, version string) *micScriptEnv {
	t.Helper()
	env := newMicScriptEnv(t)
	env.installAudio(t)
	env.stageFleet(t)
	for _, name := range []string{"mktemp", "mv", "rm"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skip(err)
		}
		if err := os.Symlink(path, filepath.Join(env.stubBin, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeStub(t, env.stubBin, "dpkg-query", "#!/bin/sh\necho "+version+"\n")
	writeStub(t, env.stubBin, "timeout", "#!/bin/sh\nshift 3\nexec \"$@\"\n")
	stub := func(name, body string) {
		writeStub(t, env.stubBin, name, "#!/bin/sh\necho "+name+" \"$@\" >> \""+env.log+"\"\n"+body+"\n")
	}
	stub("curl", "touch pcm_pulse.c pulse.c pulse.h")
	stub("sha256sum", "cat >/dev/null && touch verified")
	stub("apt-get", `case " $* " in *" download "*) touch alsa.deb pulse.deb;; *) exit 1;; esac`)
	stub("dpkg-deb", `mkdir -p "$3/usr/include"`)
	stub("cc", `test -f verified && test -d headers/usr/include && echo built >pulse.so`)
	return env
}

func TestPulsePCMSetup(t *testing.T) {
	for _, version := range []string{"1.2.7.1-1", "1.2.12-2", "1.2.6-1", "1.2.7.1-1ubuntu5", "1.2.12-2build1"} {
		t.Run(version, func(t *testing.T) {
			env := pulseBuildEnv(t, version)
			script := AudioScript(false, true)
			lib := "usr/local/lib/fleet/alsa-811c2ce/libasound_module_pcm_pulse.so"
			override := `pcm_type.pulse.lib "` + filepath.Join(env.root, lib) + `"`
			env.writeRoot(t, "etc/asound.conf", "# keep me\n")
			for _, body := range []string{script.Body, script.Privileged, script.Unprivileged} {
				if out, err := env.runStep(t, body, t.TempDir()); err != nil {
					t.Fatalf("setup: %v\n%s", err, out)
				}
				conf := env.read(t, "etc/asound.conf")
				if !strings.HasPrefix(conf, "# keep me\n") || strings.Count(conf, override) != 1 ||
					!strings.Contains(conf, "pcm.!default { type pulse }") || env.read(t, lib) != "built\n" {
					t.Fatalf("missing plugin or invalid config: %s", conf)
				}
			}
			calls := env.calls(t)
			if strings.Count(calls, "curl ") != 1 || strings.Count(calls, "apt-get ") != 1 || strings.Count(calls, "cc ") != 1 {
				t.Fatalf("expected a single build:\n%s", calls)
			}
			// A distro update must retire even an already cached workaround.
			writeStub(t, env.stubBin, "dpkg-query", "#!/bin/sh\necho 1.2.12-2+deb13u1\n")
			if out, err := env.run(t); err != nil || strings.Contains(env.read(t, "etc/asound.conf"), override) {
				t.Fatalf("package upgrade: %v\n%s", err, out)
			}
		})
	}
}

func TestPulsePCMFailureKeepsPackagedPlugin(t *testing.T) {
	for _, fail := range []string{"curl", "sha256sum", "apt-get", "cc"} {
		t.Run(fail, func(t *testing.T) {
			env := pulseBuildEnv(t, "1.2.12-2")
			writeStub(t, env.stubBin, fail, "#!/bin/sh\necho partial >pulse.so\nexit 1\n")
			out, err := env.run(t)
			if err != nil || !strings.Contains(out, "using the packaged plugin") {
				t.Fatalf("setup: %v\n%s", err, out)
			}
			if conf := env.read(t, "etc/asound.conf"); strings.Contains(conf, "pcm_type") || !strings.Contains(conf, "pcm.!default { type pulse }") {
				t.Fatalf("bad fallback: %s", conf)
			}
			if fail == "sha256sum" && strings.Contains(env.calls(t), "cc ") {
				t.Fatal("compiled unverified source")
			}
			files, err := os.ReadDir(filepath.Join(env.root, "usr/local/lib/fleet/alsa-811c2ce"))
			if err != nil || len(files) != 0 {
				t.Fatalf("failed build left files behind: %v, %v", files, err)
			}
		})
	}
}

func TestPulsePCMRespectsImageAndUser(t *testing.T) {
	for name, existing := range map[string]string{
		"image default": "pcm.!default { type pulse }\n",
		"image plugin":  "pcm_type.pulse.lib \"/opt/image.so\"\n",
		"no root":       "",
	} {
		t.Run(name, func(t *testing.T) {
			env := pulseBuildEnv(t, "1.2.7.1-1")
			env.writeRoot(t, "etc/asound.conf", existing)
			body := AudioScript(false, true).Body
			if existing == "" {
				body = MicScript().Unprivileged
			}
			out, err := env.runStep(t, body, t.TempDir())
			if err != nil || !strings.HasPrefix(env.read(t, "etc/asound.conf"), existing) || strings.Contains(env.calls(t), "curl ") {
				t.Fatalf("setup: %v\n%s\n%s", err, out, env.calls(t))
			}
		})
	}
}
