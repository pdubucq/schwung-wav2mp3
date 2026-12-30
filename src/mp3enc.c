/*
 * mp3enc - convert a 16-bit PCM WAV file to MP3 using shine.
 *
 * Usage: mp3enc <in.wav> <out.mp3> <kbps>
 *
 * Accepts uncompressed 16-bit PCM, mono or stereo, at 32 / 44.1 / 48 kHz.
 * Output is written to <out.mp3>.tmp and renamed into place on success.
 * Progress is reported on stderr as "PROGRESS <percent>" lines; a failure is
 * one "mp3enc: ..." line on stderr with exit status 1.
 */

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "shine.h"

#define KBPS_MIN 32
#define KBPS_MAX 320

typedef struct {
  uint16_t channels;
  uint32_t samplerate;
  uint32_t data_offset;
  uint32_t data_bytes;
} wav_t;

static FILE *g_out = NULL;
static char *g_tmp_path = NULL;

static void die(const char *msg) {
  if (g_out) {
    fclose(g_out);
    g_out = NULL;
  }
  if (g_tmp_path) {
    remove(g_tmp_path);
    free(g_tmp_path);
    g_tmp_path = NULL;
  }
  fprintf(stderr, "mp3enc: %s\n", msg);
  exit(1);
}

static uint16_t rd16(const unsigned char *p) {
  return (uint16_t)((uint16_t)p[0] | ((uint16_t)p[1] << 8));
}

static uint32_t rd32(const unsigned char *p) {
  return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) |
         ((uint32_t)p[3] << 24);
}

static void parse_wav(FILE *f, wav_t *w) {
  unsigned char hdr[12];
  if (fread(hdr, 1, sizeof(hdr), f) != sizeof(hdr))
    die("cannot read WAV header");
  if (memcmp(hdr, "RIFF", 4) != 0 || memcmp(hdr + 8, "WAVE", 4) != 0)
    die("not a RIFF/WAVE file");

  int have_fmt = 0;
  uint16_t format = 0, channels = 0, bits = 0;
  uint32_t samplerate = 0;
  long data_offset = -1;
  uint32_t data_size = 0;

  for (;;) {
    unsigned char ch[8];
    if (fread(ch, 1, sizeof(ch), f) != sizeof(ch)) break;
    uint32_t size = rd32(ch + 4);

    if (memcmp(ch, "fmt ", 4) == 0) {
      unsigned char fmt[16];
      if (size < 16 || fread(fmt, 1, sizeof(fmt), f) != sizeof(fmt))
        die("truncated fmt chunk");
      format = rd16(fmt);
      channels = rd16(fmt + 2);
      samplerate = rd32(fmt + 4);
      bits = rd16(fmt + 14);
      uint32_t extra = size - 16;
      extra += extra & 1u;
      if (extra && fseek(f, (long)extra, SEEK_CUR) != 0)
        die("truncated fmt chunk");
      have_fmt = 1;
    } else if (memcmp(ch, "data", 4) == 0) {
      if (!have_fmt) die("data chunk before fmt chunk");
      data_offset = ftell(f);
      data_size = size;
      break;
    } else {
      uint32_t skip = size + (size & 1u);
      if (fseek(f, (long)skip, SEEK_CUR) != 0) die("truncated WAV chunk");
    }
  }

  if (!have_fmt) die("fmt chunk not found");
  if (data_offset < 0) die("data chunk not found");
  if (format != 1) die("only uncompressed PCM WAV is supported");
  if (bits != 16) die("only 16-bit PCM WAV is supported");
  if (channels != 1 && channels != 2)
    die("only mono or stereo WAV is supported");
  if (samplerate != 32000 && samplerate != 44100 && samplerate != 48000)
    die("only 32, 44.1 or 48 kHz WAV is supported");

  if (fseek(f, 0, SEEK_END) != 0) die("cannot determine input size");
  long end = ftell(f);
  if (end < data_offset) die("truncated data chunk");
  uint32_t avail = (uint32_t)(end - data_offset);

  uint32_t bytes;
  if (data_size == 0xFFFFFFFFu) /* length unknown: read to EOF */
    bytes = avail;
  else if (data_size > avail)
    die("truncated data chunk");
  else
    bytes = data_size;

  uint32_t block = (uint32_t)channels * 2u;
  if (bytes == 0) die("no audio data");
  if (bytes % block != 0)
    die("data chunk is not a whole number of frames");

  w->channels = channels;
  w->samplerate = samplerate;
  w->data_offset = (uint32_t)data_offset;
  w->data_bytes = bytes;
}

int main(int argc, char **argv) {
  if (argc != 4) {
    fprintf(stderr, "usage: mp3enc <in.wav> <out.mp3> <kbps>\n");
    return 2;
  }

  const char *in_path = argv[1];
  const char *out_path = argv[2];

  char *endp = NULL;
  long kbps = strtol(argv[3], &endp, 10);
  if (endp == argv[3] || *endp != '\0' || kbps < KBPS_MIN || kbps > KBPS_MAX)
    die("invalid bitrate");

  FILE *in = fopen(in_path, "rb");
  if (!in) die("cannot open input file");

  wav_t wav;
  parse_wav(in, &wav);

  if (shine_check_config((int)wav.samplerate, (int)kbps) < 0)
    die("unsupported bitrate for this sample rate");

  size_t out_len = strlen(out_path);
  g_tmp_path = (char *)malloc(out_len + 5);
  if (!g_tmp_path) die("out of memory");
  memcpy(g_tmp_path, out_path, out_len);
  memcpy(g_tmp_path + out_len, ".tmp", 5);

  g_out = fopen(g_tmp_path, "wb+");
  if (!g_out) die("cannot create output file");

  shine_config_t config;
  memset(&config, 0, sizeof(config));
  shine_set_config_mpeg_defaults(&config.mpeg);
  config.wave.channels = (int)wav.channels;
  config.wave.samplerate = (int)wav.samplerate;
  config.mpeg.bitrate = (int)kbps;
  config.mpeg.mode = (wav.channels == 1) ? SHINE_MONO : SHINE_JOINT_STEREO;

  shine_t s = shine_initialise(&config);
  if (!s) die("could not initialise the MP3 encoder");

  int spp = shine_samples_per_pass(s);
  int written = 0;
  unsigned char *data;

  /* Gapless Info frame first; rewritten with the real length at the end. */
  long info_offset = ftell(g_out);
  if (info_offset < 0) die("cannot write output file");
  data = shine_info_frame(s, NULL, 0, &written);
  if (written < 0 || fwrite(data, 1, (size_t)written, g_out) != (size_t)written)
    die("cannot write output file");

  uint32_t block = (uint32_t)wav.channels * 2u;
  uint32_t total_frames = wav.data_bytes / block;
  uint32_t frames_done = 0;

  int16_t *pcm =
      (int16_t *)malloc((size_t)spp * (size_t)wav.channels * sizeof(int16_t));
  if (!pcm) die("out of memory");

  if (fseek(in, (long)wav.data_offset, SEEK_SET) != 0)
    die("cannot seek input file");

  int last_pct = -1;
  while (frames_done < total_frames) {
    uint32_t n = total_frames - frames_done;
    if (n > (uint32_t)spp) n = (uint32_t)spp;

    size_t want = (size_t)n * wav.channels;
    if (fread(pcm, sizeof(int16_t), want, in) != want) die("read error");
    if (n < (uint32_t)spp) {
      memset(pcm + want, 0,
             ((size_t)spp * wav.channels - want) * sizeof(int16_t));
    }

    data = shine_encode_buffer_interleaved(s, pcm, &written);
    if (written < 0) die("MP3 encoder ran out of memory");
    if (written > 0 &&
        fwrite(data, 1, (size_t)written, g_out) != (size_t)written)
      die("cannot write output file");

    frames_done += n;
    int pct = (int)(((uint64_t)frames_done * 100u) / total_frames);
    if (pct != last_pct) {
      fprintf(stderr, "PROGRESS %d\n", pct);
      fflush(stderr);
      last_pct = pct;
    }
  }

  data = shine_flush(s, &written);
  if (written < 0) die("MP3 encoder ran out of memory");
  if (written > 0 &&
      fwrite(data, 1, (size_t)written, g_out) != (size_t)written)
    die("cannot write output file");

  data = shine_info_frame(s, NULL, (long)total_frames, &written);
  if (written < 0 || fseek(g_out, info_offset, SEEK_SET) != 0 ||
      fwrite(data, 1, (size_t)written, g_out) != (size_t)written)
    die("cannot rewrite the Info frame");

  shine_close(s);
  free(pcm);
  fclose(in);

  if (fflush(g_out) != 0) {
    fclose(g_out);
    g_out = NULL;
    die("cannot write output file");
  }
  if (fclose(g_out) != 0) {
    g_out = NULL;
    die("cannot write output file");
  }
  g_out = NULL;

  if (rename(g_tmp_path, out_path) != 0) die("cannot finalise output file");
  free(g_tmp_path);
  g_tmp_path = NULL;
  return 0;
}
