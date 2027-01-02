/* SPDX-License-Identifier: MIT
 * Voice: the car's microphone, and the answer through the car's music output (kit/host/car/sound.c).
 * How the microphone is used was learnt from SensusCarPlay (klusekP), whose Siri works on IHU 3.2: coredll's waveIn at 16 kHz mono,
 * on the wave device the car names for media, without asking the car for the microphone first (asked, it silences the music output);
 * and the car's microphone is quiet, a voice reaching 700 to 1200 of 32767. None of its code is here: it is GPL, this app is MIT. */
#include <ihu/ihu.h>
#include "log.h"
#include "car.h"
#include "voice.h"

typedef struct { WORD tag, channels; DWORD rate, bytes_per_second; WORD block, bits, extra; } Format;
typedef struct Header { char *data; DWORD length, recorded, user; volatile DWORD flags; DWORD loops; struct Header *next; DWORD reserved; } Header;
enum { DONE = 1, FRAME = VOICE_RATE / 50, BUFFERS = 8 };     /* 20 ms a buffer */

static struct {
  int (*open)(HANDLE *, DWORD, const Format *, DWORD, DWORD, DWORD), (*prepare)(HANDLE, Header *, unsigned), (*unprepare)(HANDLE, Header *, unsigned);
  int (*add)(HANDLE, Header *, unsigned), (*start)(HANDLE), (*reset)(HANDLE), (*close)(HANDLE);
} mic;
static int found;

static void *name(HANDLE dll, const wchar_t *n)
{
  void *p = dll ? (void *)GetProcAddressW(dll, n) : 0;
  if (dll && !p) ihu_log(L"[mic] no %s", n);
  return p;
}
static int find(void)
{
  if (found) return found > 0;
  HANDLE core = LoadLibraryW(L"coredll.dll");
  *(void **)&mic.open = name(core, L"waveInOpen"); *(void **)&mic.close = name(core, L"waveInClose");
  *(void **)&mic.prepare = name(core, L"waveInPrepareHeader"); *(void **)&mic.unprepare = name(core, L"waveInUnprepareHeader");
  *(void **)&mic.add = name(core, L"waveInAddBuffer"); *(void **)&mic.start = name(core, L"waveInStart"); *(void **)&mic.reset = name(core, L"waveInReset");
  found = mic.open && mic.close && mic.prepare && mic.unprepare && mic.add && mic.start && mic.reset ? 1 : -1;
  return found > 0;
}
/* The wave device the car names for media (type 0), as SensusCarPlay asks for it; any device when the car does not say */
static DWORD device(void)
{
  if (!unit_car_calls()) return 0xFFFFFFFFu;               /* read only in a 3.2's firmware: kit/AGENTS.md */
  HANDLE q = LoadLibraryW(L"QtVictoriaIF.dll");
  void *(*media)(void) = 0; unsigned char (*id)(void *, int, DWORD *) = 0;
  *(void **)&media = q ? (void *)GetProcAddressW(q, L"?GetInstance@QVICIFMedia@@SAPAV1@XZ") : 0;
  *(void **)&id = q ? (void *)GetProcAddressW(q, L"?GetWaveDeviceId@QVICIFMedia@@QBA_NW4QVICIF_SOUND_WAVE_DEVICE_TYPE@1@PAK@Z") : 0;
  void *m = media ? media() : 0;
  DWORD d = 0xFFFFFFFFu;
  if (!m || !id || !(id(m, 0, &d) & 0xff)) d = 0xFFFFFFFFu;
  return d;
}

static int level(const short *p, unsigned n, int *peak)
{
  unsigned sum = 0; int top = 0;
  for (unsigned i = 0; i < n; i++) { int v = p[i] < 0 ? -p[i] : p[i]; sum += (unsigned)v; if (v > top) top = v; }
  *peak = top;
  return n ? (int)(sum / n) : 0;
}

/* Louder, at most ten times (in 16ths): `held` is the loudest of the last second or so, falling by an eighth each 20 ms frame, and the
 * gain for a frame brings it to about 12000. A loud frame lowers the gain at once; a soft one raises it by a sixteenth at most */
static int held, gain16;
static void louder(short *p, unsigned n, int peak)
{
  held = peak > held ? peak : held - (held >> 3);
  int base = held > 1200 ? held : 1200, want = 12000 * 16 / base;
  if (want > 160) want = 160;
  if (want < 16) want = 16;
  gain16 = want < gain16 ? want : gain16 + (want - gain16 + 15) / 16;
  for (unsigned i = 0; i < n; i++) {
    int v = p[i] * gain16 / 16;
    p[i] = (short)(v > 32767 ? 32767 : v < -32768 ? -32768 : v);
  }
}

/* What counts as speech: a frame well above the quiet that came before it. The quiet follows the softest frames slowly */
typedef struct { int noise, spoke, frames, quiet; } Ear;
static int speech(Ear *e, int loud)
{
  if (!e->frames++) e->noise = loud;
  if (loud < e->noise || e->frames < 10) e->noise = (e->noise * 7 + loud) / 8;
  else e->noise += (loud - e->noise) / 200;
  int limit = e->noise * 3 > 500 ? e->noise * 3 : 500;
  return loud > limit;
}

int voice_record(short *out, unsigned most, unsigned *got, volatile int *stop, VoiceHeard *h)
{
  static short samples[BUFFERS][FRAME];
  static Header header[BUFFERS];
  Ear ear = { 0, 0, 0, 0 };
  *got = 0;
  h->peak = h->raised = h->spoke_ms = 0;
  if (!find()) return VOICE_NO_MIC;
  const Format f = { 1, 1, VOICE_RATE, VOICE_RATE * 2, 2, 16, 0 };
  DWORD d = device();
  HANDLE in = 0;
  int e = mic.open(&in, d, &f, 0, 0, 0);
  if (e && d != 0xFFFFFFFFu) e = mic.open(&in, 0xFFFFFFFFu, &f, 0, 0, 0);
  ihu_log(L"[mic] opened on device %d: %d (0 is good)", (int)d, e);
  if (e) return VOICE_NO_MIC;
  for (int i = 0; i < BUFFERS; i++) {
    memset(&header[i], 0, sizeof header[i]);
    header[i].data = (char *)samples[i]; header[i].length = sizeof samples[i];
    mic.prepare(in, &header[i], sizeof header[i]); mic.add(in, &header[i], sizeof header[i]);
  }
  held = 0; gain16 = 160;
  mic.start(in);
  DWORD began = GetTickCount(), last = began;
  int result = VOICE_OK, run = 0, silent_ms = 0;
  for (int i = 0;;) {
    if (*stop) break;
    if (!(header[i].flags & DONE)) {
      if (GetTickCount() - last > 3000) { ihu_log(L"[mic] nothing comes"); result = VOICE_NO_MIC; break; }
      Sleep(4);
      continue;
    }
    last = GetTickCount();
    unsigned n = header[i].recorded / 2;
    if (n > FRAME) n = FRAME;
    int peak, loud;
    level(samples[i], n, &peak);
    if (peak > h->peak) h->peak = peak;
    louder(samples[i], n, peak);
    loud = level(samples[i], n, &peak);
    if (peak > h->raised) h->raised = peak;
    for (unsigned k = 0; k < n && *got < most; k++) out[(*got)++] = samples[i][k];
    unsigned ms = *got * 1000 / VOICE_RATE;
    if (speech(&ear, loud)) { run++; silent_ms = 0; if (run >= 3 && !ear.spoke) { ear.spoke = 1; ihu_log(L"[mic] speech begins at %u ms", ms); } }
    else { run = 0; silent_ms += 20; }
    if (ear.spoke) h->spoke_ms += run ? 20 : 0;
    header[i].flags &= ~(DWORD)DONE; header[i].recorded = 0;
    if (mic.add(in, &header[i], sizeof header[i])) { result = VOICE_NO_MIC; break; }
    i = (i + 1) % BUFFERS;
    if (h->peak < 8 && ms > 1500) { result = VOICE_SILENT_MIC; break; }         /* a dead microphone gives nearly nothing at all; a quiet car some tens */
    if (ear.spoke && silent_ms >= VOICE_END_MS) break;
    if (!ear.spoke && ms > VOICE_WAIT_MS) { result = VOICE_NOTHING; break; }
    if (*got >= most) break;
  }
  mic.reset(in);
  for (int i = 0; i < BUFFERS; i++) mic.unprepare(in, &header[i], sizeof header[i]);
  mic.close(in);
  ihu_log(L"[mic] closed after %u ms, the loudest %d, raised %d, speech %u ms, result %d", *got * 1000 / VOICE_RATE, h->peak, h->raised, h->spoke_ms, result);
  if (result == VOICE_OK && !ear.spoke) result = VOICE_NOTHING;
  return result;
}

static int held_out;                                       /* 1 while the car's music output is ours */
int voice_hush(void)
{
  int o = sound_open(48000);
  held_out = o > 0;
  ihu_log(L"[voice] the car's music output for Talk: %d (1 ours)", o);
  return o;
}
void voice_release(void)
{
  sound_close();
  sound_idle();
  held_out = 0;
}

int voice_play(const unsigned char *pcm, unsigned bytes, int rate, volatile int *stop)
{
  static short frames[SOUND_FRAMES * 2];
  if (rate < 8000 || rate > 48000 || bytes < 2) return 0;
  int o = held_out ? 1 : sound_open(48000);
  if (o <= 0) { ihu_log(L"[voice] no output: %d", o); return o < 0 ? -1 : 0; }
  held_out = 1;
  unsigned n = bytes / 2, pos = 0, step = ((unsigned)rate << 16) / 48000, k = 0, number = 0;
  unsigned frac = 0;
  int ok = 1;
  while (ok && !*stop) {
    /* from the answer's rate to 48 kHz, the same on both sides, between two samples in a straight line */
    for (k = 0; k < SOUND_FRAMES; k++) {
      short a = 0, b = 0;
      if (pos < n) { a = (short)(pcm[2 * pos] | pcm[2 * pos + 1] << 8); b = pos + 1 < n ? (short)(pcm[2 * pos + 2] | pcm[2 * pos + 3] << 8) : a; }
      short v = (short)(a + (((int)b - a) * (int)(frac >> 8) >> 8));
      frames[2 * k] = frames[2 * k + 1] = v;
      frac += step; pos += frac >> 16; frac &= 0xFFFF;
    }
    ok = sound_put(frames, (int)number++);
    if (pos >= n + 4800) break;                           /* the end, and a little quiet after it */
  }
  int playing;
  for (int i = 0; ok && !*stop && sound_waiting(&playing) && i < 400; i++) Sleep(10);
  if (!ok) held_out = 0;
  ihu_log(L"[voice] played %u ms%s", n * 1000 / (unsigned)rate, *stop ? L", stopped" : ok ? L"" : L", the output was taken");
  return ok;
}
