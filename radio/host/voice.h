/* SPDX-License-Identifier: MIT
 * voice.c: the car's microphone and the spoken answer */
#pragma once

enum { VOICE_RATE = 16000, VOICE_MOST_S = 15, VOICE_WAIT_MS = 7000, VOICE_END_MS = 1200 };
enum { VOICE_OK = 0, VOICE_NOTHING = 1, VOICE_NO_MIC = -1, VOICE_SILENT_MIC = -2 };

typedef struct { int peak, raised; unsigned spoke_ms; } VoiceHeard;   /* the loudest sample as it came and as raised; how long somebody spoke */

/* Records until the speaker is quiet for VOICE_END_MS, nobody speaks for VOICE_WAIT_MS, *stop is set, or `most` samples: 16 kHz mono.
 * VOICE_OK with speech in out[0..*got); VOICE_NOTHING; VOICE_NO_MIC; VOICE_SILENT_MIC: it opened, but gave nearly nothing */
int voice_record(short *out, unsigned most, unsigned *got, volatile int *stop, VoiceHeard *h);

/* Takes the car's music output for the whole of Talk, so that the radio is quiet while the microphone listens: 1 ours, 0 not possible, -1 another's */
int voice_hush(void);
/* Plays 16-bit little-endian mono PCM at `rate` through the car's music output (taken now if voice_hush did not).
 * 1 played, 0 could not, -1 the car has given its sound to another */
int voice_play(const unsigned char *pcm, unsigned bytes, int rate, volatile int *stop);
/* The car gets its music output back. Always at the end of Talk */
void voice_release(void);
