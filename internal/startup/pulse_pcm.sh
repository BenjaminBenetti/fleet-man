# Run in a separate, time-limited shell. A failure leaves the distro's ALSA
# plugin in use. Build only the PulseAudio PCM, never replace package files.
set -eu
root=$1
lib=$2
command -v cc >/dev/null
command -v curl >/dev/null
umask 022
dir=${lib%/*}
mkdir -p "$dir"
work=$(mktemp -d "$dir/.build.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
cd "$work"

# https://github.com/alsa-project/alsa-plugins/commit/811c2ce69d1265ace42a05ef045ca1b4ed72e01c
# pulse_delay must wait on -PA_ERR_NODATA, just as it does on stream startup.
commit=811c2ce69d1265ace42a05ef045ca1b4ed72e01c
curl -q -fsSL --proto '=https' --fail-early --max-filesize 131072 --remote-name-all \
  "https://raw.githubusercontent.com/alsa-project/alsa-plugins/$commit/pulse/{pcm_pulse.c,pulse.c,pulse.h}"
sha256sum -c - <<'SHA256'
c8507c4964f550a18ab1fb5b0d860ca0fc1eaf8ecd1e894a5d74fd8cbc1327eb  pcm_pulse.c
2072bf67c3ced88c78ab813f70126493b475b9b02ee9d5789ad476e57c0b9d5e  pulse.c
e9bd86d180183eaf34d36b90e727615fa80951c8fb1954599a323cfddc4dc35f  pulse.h
SHA256

# Use the image's compiler and installed runtime libraries. If needed, unpack
# just the headers into the scratch directory without installing dev packages.
if [ ! -f "$root/usr/include/alsa/asoundlib.h" ] || [ ! -f "$root/usr/include/pulse/pulseaudio.h" ]; then
  # Keep apt's download sandbox, with write access only to its subdirectory.
  mkdir debs
  if [ -z "$root" ] && id _apt >/dev/null 2>&1; then
    chmod 711 "$work"
    chown _apt debs
  fi
  (cd debs && apt-get -o Acquire::Retries=0 download libasound2-dev libpulse-dev)
  for deb in debs/*.deb; do dpkg-deb -x "$deb" headers; done
fi
cc -DPIC -fPIC -D_GNU_SOURCE -O2 -shared -Iheaders/usr/include pcm_pulse.c pulse.c \
  -Wl,-z,defs,-z,relro,-z,now -l:libasound.so.2 -l:libpulse.so.0 -pthread -o pulse.so
# Publish atomically, including when two concurrent attaches do the setup.
test -s pulse.so
mv pulse.so "$lib"
