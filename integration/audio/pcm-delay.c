// Reproduce the timing gap after an underrun without depending on CPU load.
// The Debian fixture ships the runtime libraries without development headers.
#include <stdint.h>
#include <stdio.h>

typedef struct _snd_pcm snd_pcm_t;
extern int snd_pcm_open(snd_pcm_t **, const char *, int, int);
extern int snd_pcm_set_params(snd_pcm_t *, int, int, unsigned, unsigned, int, unsigned);
extern int snd_pcm_delay(snd_pcm_t *, long *);
extern int snd_pcm_close(snd_pcm_t *);

// Exported from this test executable so the dynamically loaded ALSA plugin
// sees one transient error followed by a valid 20 ms delay.
static int calls;
int pa_stream_get_latency(void *stream, uint64_t *usec, int *negative) {
    if (++calls == 1)
        return -16; // -PA_ERR_NODATA
    *usec = 20000;
    return 0;
}

int main(void) {
    snd_pcm_t *pcm;
    long frames = 0;
    // Playback, signed 16-bit little-endian, interleaved stereo.
    if (snd_pcm_open(&pcm, "default", 0, 0) < 0 ||
        snd_pcm_set_params(pcm, 2, 3, 2, 48000, 1, 200000) < 0)
        return 2;
    calls = 0;
    int rc = snd_pcm_delay(pcm, &frames);
    printf("snd_pcm_delay returned %d, %ld frames after %d queries\n", rc, frames, calls);
    snd_pcm_close(pcm);
    return rc != 0 || calls != 2 || frames != 960;
}
