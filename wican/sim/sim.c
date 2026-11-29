/*
 * wican-flash-sim: runs a WiCAN script engine flash script on a computer.
 *
 * The Berry VM and the script engine's own flash binding files
 * (script_engine_flash_bind*.c, script_engine_tp_core.c,
 * script_engine_flash_core.c) are compiled in unchanged. This file stands in
 * for what lies under them on the device:
 *
 *   - the ISO-TP sessions and raw frames of script_engine_tp.c, followed
 *     line for line, with each subscription a 128-frame queue that drops its
 *     oldest frame when full, as can_core's do;
 *   - the run's state of script_engine_flash.c (phase, progress, ECU state,
 *     log, commit, prompts, params);
 *   - the SD card, a folder on this computer (-sd);
 *   - the clock, which is virtual: a wait for a frame that has not come ends
 *     at once at its deadline, and sleeps and frame spacing only move time.
 *
 * The bus is on stdin/stdout, one line each way per step:
 *
 *   T <t_us> <id> <ext> <hex>       a frame sent       -> "K"
 *   R <t_us> <deadline_us>          the next frame by the deadline
 *                                   -> "F <t_arrival> <id> <ext> <hex>" (t_us <= t_arrival
 *                                      <= deadline: the clock moves to it) or "N" (none:
 *                                      the clock moves to the deadline)
 *   E <t_us> <kind> <text>          phase, progress, state, log, commit
 *                                                      -> "K", or "K abort" (Stop)
 *   A <t_us> <text>\t<choices>      a prompt           -> "A <answer>"
 *   Z <ok|fail> <text>              the end of the run (no answer)
 *
 * The run's end follows script_engine_flash.c: Stop before flash_commit()
 * kills the run (also when it comes while the commit is recorded); after it,
 * Stop is a request, and a run that returns after one ends failed with
 * "aborted after flash_commit()". -max_runtime_ms kills a run that is not yet
 * committed, on the virtual clock. WICAN_SIM_HEAP=<bytes> caps Berry's heap
 * the way the WiCAN's PSRAM does (4-byte header, 4-byte rounding, 16-byte
 * minimum, as ESP-IDF's TLSF allocator).
 *
 * Usage: wican-flash-sim -script <file.be> -params <params.json> -sd <dir>
 *                        [-max_runtime_ms <ms>] [-locked 1]
 */

#include <ctype.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "berry.h"
#include "cJSON.h"
#include "esp_err.h"
#include "esp_timer.h"
#include "psa/crypto.h"

#include "script_engine_flash.h"
#include "script_engine_obd.h"
#include "script_engine_private.h"

/* ---- the clock, the bus pipe ---------------------------------------------------- */

static int64_t s_now = 1000000;
static const char *s_sd_root = ".";
static cJSON *s_params;
static bool s_committed;
static bool s_abort;
static bool s_bus_held;
static int64_t s_run_start;
static int64_t s_max_runtime_ms;
static bool s_locked; /* -locked: the run starts under a held flash lock */
static char s_line[16384];

int64_t esp_timer_get_time(void)
{
    return s_now;
}

static void advance_to(int64_t t)
{
    if (t > s_now)
    {
        s_now = t;
    }
}

static void die(const char *msg)
{
    fprintf(stderr, "wican-flash-sim: %s\n", msg);
    exit(3);
}

static const char *host_reply(void)
{
    fflush(stdout);
    if (fgets(s_line, sizeof(s_line), stdin) == NULL)
    {
        die("the host closed the bus");
    }
    s_line[strcspn(s_line, "\r\n")] = '\0';
    return s_line;
}

static void hex_out(const uint8_t *d, size_t n)
{
    for (size_t i = 0; i < n; i++)
    {
        printf("%02X", d[i]);
    }
}

static int hexval(int c)
{
    if (c >= '0' && c <= '9') return c - '0';
    c = tolower(c);
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    return -1;
}

/* an event; the host may answer "K abort" to press Stop */
static void event(const char *kind, const char *fmt, ...)
{
    char text[512];
    va_list ap;

    va_start(ap, fmt);
    vsnprintf(text, sizeof(text), fmt, ap);
    va_end(ap);

    for (char *p = text; *p; p++)
    {
        if (*p == '\n' || *p == '\r')
        {
            *p = ' ';
        }
    }

    printf("E %lld %s %s\n", (long long)s_now, kind, text);

    const char *r = host_reply();

    if (strcmp(r, "K abort") == 0)
    {
        s_abort = true;
    }
    else if (strcmp(r, "K") != 0)
    {
        die("bad answer to an event");
    }
}

/* ---- subscriptions ------------------------------------------------------------- */

#define QLEN 128

typedef struct
{
    bool             used;
    uint32_t         id, mask;
    bool             ext, all;
    can_core_frame_t q[QLEN];
    int              head, count;
} sub_t;

static sub_t s_subs[8];

static int subscribe(uint32_t id, uint32_t mask, bool ext, bool all)
{
    for (int i = 0; i < 8; i++)
    {
        if (!s_subs[i].used)
        {
            memset(&s_subs[i], 0, sizeof(s_subs[i]));
            s_subs[i].used = true;
            s_subs[i].id = id;
            s_subs[i].mask = mask;
            s_subs[i].ext = ext;
            s_subs[i].all = all;
            return i;
        }
    }
    return -1;
}

static void q_reset(int i)
{
    s_subs[i].head = 0;
    s_subs[i].count = 0;
}

static void q_push(sub_t *s, const can_core_frame_t *f)
{
    if (s->count == QLEN)
    {
        s->head = (s->head + 1) % QLEN; /* drop the oldest, as can_core does */
        s->count--;
    }
    s->q[(s->head + s->count) % QLEN] = *f;
    s->count++;
}

/* The next frame from the host by @p deadline, to every matching
   subscription; false: none came by then (the clock is at the deadline). */
static bool pump(int64_t deadline)
{
    if (deadline < s_now)
    {
        deadline = s_now;
    }
    printf("R %lld %lld\n", (long long)s_now, (long long)deadline);

    const char *r = host_reply();

    if (strcmp(r, "N") == 0)
    {
        advance_to(deadline);
        return false;
    }

    long long at = 0;
    unsigned id = 0;
    int ext = 0;
    char hex[64] = "";

    if (sscanf(r, "F %lld %x %d %63s", &at, &id, &ext, hex) < 3 || at > deadline)
    {
        die("bad frame from the host");
    }
    advance_to(at);

    can_core_frame_t f = { .id = id, .ext = ext != 0, .ts_us = (uint32_t)s_now };
    size_t n = strlen(hex) / 2;

    if (n > 8 || strlen(hex) % 2)
    {
        die("bad frame data from the host");
    }

    for (size_t i = 0; i < n; i++)
    {
        f.data[i] = (uint8_t)(hexval(hex[2 * i]) << 4 | hexval(hex[2 * i + 1]));
    }
    f.dlc = (uint8_t)n;

    for (int i = 0; i < 8; i++)
    {
        sub_t *s = &s_subs[i];

        if (s->used && (s->all || (s->ext == f.ext && (f.id & s->mask) == (s->id & s->mask))))
        {
            q_push(s, &f);
        }
    }
    return true;
}

/* xQueueReceive with a deadline: the queue, else frames from the host, else
   the clock moves to the deadline (a deadline that passed looks once). */
static bool q_receive(int i, can_core_frame_t *out, int64_t deadline)
{
    while (true)
    {
        if (s_subs[i].count > 0)
        {
            *out = s_subs[i].q[s_subs[i].head];
            s_subs[i].head = (s_subs[i].head + 1) % QLEN;
            s_subs[i].count--;
            return true;
        }

        if (!pump(deadline))
        {
            return false;
        }
    }
}

static esp_err_t put(uint32_t id, bool ext, const uint8_t *d, uint8_t dlc)
{
    printf("T %lld %X %d ", (long long)s_now, (unsigned)id, ext ? 1 : 0);
    hex_out(d, dlc);
    printf("\n");

    const char *r = host_reply();

    return strcmp(r, "K") == 0 ? ESP_OK : ESP_FAIL;
}

/* ---- script_engine_tp.c, on the simulator's queues ------------------------------ */

#define SE_FC_WAITS 10

typedef struct
{
    bool         used;
    uint32_t     tx_id, rx_id;
    bool         ext;
    uint32_t     gap_us;
    se_tp_opts_t o;
    int          sub;
    se_tp_rx_t   rx;
    uint8_t      buf[SE_TP_MAX];
} sess_t;

static sess_t s_tp[SE_TP_SESSIONS];
static int s_raw_sub = -1;

int se_tp_open(uint32_t tx_id, uint32_t rx_id, bool ext, const se_tp_opts_t *o,
               uint32_t gap_us)
{
    for (int h = 0; h < SE_TP_SESSIONS; h++)
    {
        sess_t *s = &s_tp[h];

        if (s->used)
        {
            continue;
        }

        int sub = subscribe(rx_id, ext ? 0x1FFFFFFFU : 0x7FFU, ext, false);

        if (sub < 0)
        {
            return -1;
        }

        s->used = true;
        s->tx_id = tx_id;
        s->rx_id = rx_id;
        s->ext = ext;
        s->gap_us = gap_us;
        s->o = *o;
        s->sub = sub;
        se_tp_rx_init(&s->rx, s->buf, SE_TP_MAX);
        return h;
    }
    return -1;
}

void se_tp_close(int h)
{
    if (h < 0 || h >= SE_TP_SESSIONS || !s_tp[h].used)
    {
        return;
    }
    s_subs[s_tp[h].sub].used = false;
    s_tp[h].used = false;
}

static sess_t *session(int h)
{
    return (h >= 0 && h < SE_TP_SESSIONS && s_tp[h].used) ? &s_tp[h] : NULL;
}

void se_tp_flush(int h)
{
    sess_t *s = session(h);

    if (s != NULL)
    {
        q_reset(s->sub);
        se_tp_rx_init(&s->rx, s->rx.buf, s->rx.cap);
    }
}

static esp_err_t await_fc(sess_t *s, int64_t deadline, uint8_t *bs, uint32_t *stmin_us)
{
    int waits = 0;
    can_core_frame_t f;

    while (true)
    {
        if (!q_receive(s->sub, &f, deadline))
        {
            return ESP_ERR_TIMEOUT;
        }

        switch (se_tp_parse_fc(&s->o, f.data, f.dlc, bs, stmin_us))
        {
            case SE_TP_FC_CTS:
                return ESP_OK;
            case SE_TP_FC_WAIT:
                if (++waits > SE_FC_WAITS)
                {
                    return ESP_ERR_TIMEOUT;
                }
                deadline = s_now + 1000000;
                break;
            case SE_TP_FC_OVERFLOW:
                return ESP_ERR_INVALID_SIZE;
            default:
                break;
        }
    }
}

esp_err_t se_tp_send(int h, const uint8_t *msg, size_t len, uint32_t timeout_ms)
{
    sess_t *s = session(h);
    uint8_t fr[8];
    size_t off = 0;

    if (s == NULL || msg == NULL || len == 0 || len > SE_TP_MAX)
    {
        return ESP_ERR_INVALID_ARG;
    }

    uint8_t dlc = se_tp_first(&s->o, msg, len, fr, &off);
    esp_err_t err = put(s->tx_id, s->ext, fr, dlc);

    if (err != ESP_OK || off >= len)
    {
        return err;
    }

    int64_t deadline = s_now + (int64_t)timeout_ms * 1000;
    uint8_t sn = 1;

    while (off < len)
    {
        uint8_t bs = 0;
        uint32_t stmin_us = 0;

        err = await_fc(s, deadline, &bs, &stmin_us);
        if (err != ESP_OK)
        {
            return err;
        }

        uint32_t gap = (stmin_us > s->gap_us) ? stmin_us : s->gap_us;
        int64_t due = s_now;
        unsigned sent = 0;

        while (off < len && (bs == 0 || sent < bs))
        {
            advance_to(due); /* wait_until(due) */
            dlc = se_tp_consecutive(&s->o, msg, len, &off, sn, fr);
            err = put(s->tx_id, s->ext, fr, dlc);
            if (err != ESP_OK)
            {
                return err;
            }
            due = s_now + gap;
            sn = (uint8_t)((sn + 1) & 0x0F);
            sent++;
        }

        deadline = s_now + (int64_t)timeout_ms * 1000;
    }
    return ESP_OK;
}

esp_err_t se_tp_recv(int h, const uint8_t **out, size_t *len, uint32_t timeout_ms)
{
    sess_t *s = session(h);
    can_core_frame_t f;

    if (s == NULL)
    {
        return ESP_ERR_INVALID_ARG;
    }

    int64_t deadline = s_now + (int64_t)timeout_ms * 1000;

    while (true)
    {
        if (!q_receive(s->sub, &f, deadline))
        {
            return ESP_ERR_TIMEOUT;
        }

        se_tp_rx_status_t st = se_tp_rx_feed(&s->rx, &s->o, f.data, f.dlc);

        if (st == SE_TP_RX_NEED_FC)
        {
            uint8_t fc[8];
            uint8_t dlc = se_tp_flow_control(&s->o, fc);
            esp_err_t err = put(s->tx_id, s->ext, fc, dlc);

            if (err != ESP_OK)
            {
                return err;
            }
            deadline = s_now + (int64_t)timeout_ms * 1000;
        }
        else if (st == SE_TP_RX_MORE)
        {
            deadline = s_now + (int64_t)timeout_ms * 1000;
        }
        else if (st == SE_TP_RX_DONE)
        {
            *out = s->rx.buf;
            *len = s->rx.len;
            return ESP_OK;
        }
        else if (st == SE_TP_RX_ERROR)
        {
            return ESP_ERR_INVALID_RESPONSE;
        }
    }
}

static esp_err_t raw_open(void)
{
    if (s_raw_sub >= 0)
    {
        return ESP_OK;
    }
    s_raw_sub = subscribe(0, 0, false, true);
    return s_raw_sub >= 0 ? ESP_OK : ESP_FAIL;
}

esp_err_t se_raw_send(uint32_t id, bool ext, const uint8_t *d, uint8_t dlc)
{
    if (dlc > 8)
    {
        return ESP_ERR_INVALID_ARG;
    }
    if (raw_open() != ESP_OK)
    {
        return ESP_FAIL;
    }
    q_reset(s_raw_sub);
    return put(id, ext, d, dlc);
}

static bool id_match(const uint32_t *ids, size_t n, uint32_t id)
{
    if (n == 0)
    {
        return true;
    }
    for (size_t i = 0; i < n; i++)
    {
        if (ids[i] == id)
        {
            return true;
        }
    }
    return false;
}

esp_err_t se_raw_recv(const uint32_t *ids, size_t n_ids, uint32_t timeout_ms,
                      can_core_frame_t *out)
{
    if (raw_open() != ESP_OK)
    {
        return ESP_FAIL;
    }

    int64_t deadline = s_now + (int64_t)timeout_ms * 1000;

    while (true)
    {
        if (!q_receive(s_raw_sub, out, deadline))
        {
            return ESP_ERR_TIMEOUT;
        }
        if (id_match(ids, n_ids, out->id))
        {
            return ESP_OK;
        }
    }
}

bool se_raw_quiet(const uint32_t *ids, size_t n_ids, uint32_t window_ms,
                  uint32_t timeout_ms)
{
    if (raw_open() != ESP_OK)
    {
        return false;
    }

    int64_t deadline = s_now + (int64_t)timeout_ms * 1000;
    int64_t quiet_until = s_now + (int64_t)window_ms * 1000;
    can_core_frame_t f;

    while (true)
    {
        if (s_now >= quiet_until)
        {
            return true;
        }
        if (s_now >= deadline)
        {
            return false;
        }

        int64_t until = (quiet_until < deadline) ? quiet_until : deadline;

        if (q_receive(s_raw_sub, &f, until) && id_match(ids, n_ids, f.id))
        {
            quiet_until = s_now + (int64_t)window_ms * 1000;
        }
    }
}

void se_tp_epilogue(void)
{
    for (int h = 0; h < SE_TP_SESSIONS; h++)
    {
        se_tp_close(h);
    }
    if (s_raw_sub >= 0)
    {
        s_subs[s_raw_sub].used = false;
        s_raw_sub = -1;
    }
}

void se_tp_bus_down(void)
{
    se_tp_epilogue();
}

/* ---- the run (script_engine_flash.c's side the bindings call) ------------------- */

void se_check_budget(bvm *vm)
{
    /* past the commit nothing kills a run; before it, Stop and the budget do */
    if (s_committed)
    {
        return;
    }
    if (s_abort)
    {
        be_raise(vm, "killed", "script stopped by request");
    }
    if (s_max_runtime_ms > 0 && (s_now - s_run_start) / 1000 > s_max_runtime_ms)
    {
        be_raise(vm, "timeout", "script exceeded max_runtime_ms");
    }
}

bool se_settings_allow_reflash(void) { return true; }
void se_bus_hold(void) { s_bus_held = true; }
bool se_obd_claimed(void) { return false; }
bool se_run_killed(void) { return s_abort && !s_committed; }
bool se_flash_run_is_async(void) { return true; }
bool se_flash_abort_requested(void) { return s_abort && s_committed; }
const cJSON *se_flash_params(void) { return s_params; }

esp_err_t se_flash_commit(const char *label)
{
    /* the event stands for the NVS write: a Stop answered there came while
       the record was written, and the device then refuses the commit */
    event("commit", "%s", (label && label[0]) ? label : "flash");
    if (s_abort)
    {
        return ESP_ERR_NOT_ALLOWED;
    }
    s_committed = true;
    return ESP_OK;
}

void se_flash_set_phase(const char *phase) { event("phase", "%s", phase); }
void se_flash_set_progress(uint32_t done, uint32_t total) { event("progress", "%u %u", done, total); }
void se_flash_set_ecu_state(const char *state) { event("state", "%s", state); }

void se_flash_log(const char *msg)
{
    char line[120]; /* SE_LOG_LEN: what the status keeps of a line */

    snprintf(line, sizeof(line), "%s", msg);
    event("log", "%s", line);
}

esp_err_t se_flash_ask(const char *text, const char *choices, bool (*alive)(void *),
                       void *ctx, char *answer, size_t cap)
{
    (void)alive;
    (void)ctx;
    printf("A %lld %s\t%s\n", (long long)s_now, text, choices);

    const char *r = host_reply();

    if (strncmp(r, "A ", 2) != 0)
    {
        return ESP_FAIL;
    }
    snprintf(answer, cap, "%s", r + 2);
    return ESP_OK;
}

/* ---- the SD card --------------------------------------------------------------- */

bool se_file_path_ok(const char *path)
{
    return path != NULL && strncmp(path, "/sd/", 4) == 0 && strstr(path, "..") == NULL &&
           strlen(path) < 128;
}

static void host_path(const char *path, char *out, size_t cap)
{
    snprintf(out, cap, "%s/%s", s_sd_root, path + 4);
}

esp_err_t se_file_size(const char *path, size_t *size)
{
    char p[512];
    host_path(path, p, sizeof(p));
    FILE *f = fopen(p, "rb");
    if (f == NULL)
    {
        return ESP_ERR_NOT_FOUND;
    }
    fseek(f, 0, SEEK_END);
    *size = (size_t)ftell(f);
    fclose(f);
    return ESP_OK;
}

esp_err_t se_file_read(const char *path, size_t off, uint8_t *buf, size_t len, size_t *got)
{
    char p[512];
    host_path(path, p, sizeof(p));
    FILE *f = fopen(p, "rb");
    if (f == NULL)
    {
        return ESP_ERR_NOT_FOUND;
    }
    fseek(f, (long)off, SEEK_SET);
    *got = fread(buf, 1, len, f);
    fclose(f);
    return ESP_OK;
}

esp_err_t se_file_write(const char *path, const uint8_t *d, size_t len, bool append)
{
    char p[512];
    host_path(path, p, sizeof(p));
    FILE *f = fopen(p, append ? "ab" : "wb");
    if (f == NULL)
    {
        return ESP_FAIL;
    }
    size_t n = fwrite(d, 1, len, f);
    fclose(f);
    return n == len ? ESP_OK : ESP_FAIL;
}

/* ---- SHA-256 (flash_sha256, flash_file_sha256) --------------------------------- */

typedef struct
{
    uint32_t h[8];
    uint64_t n;
    uint8_t  b[64];
    size_t   k;
} sha_t;

static const uint32_t K[64] = {
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
};

#define ROR(x, n) (((x) >> (n)) | ((x) << (32 - (n))))

static void sha_block(sha_t *s, const uint8_t *p)
{
    uint32_t w[64], a, b, c, d, e, f, g, h;

    for (int i = 0; i < 16; i++)
    {
        w[i] = (uint32_t)p[4 * i] << 24 | (uint32_t)p[4 * i + 1] << 16 | (uint32_t)p[4 * i + 2] << 8 | p[4 * i + 3];
    }
    for (int i = 16; i < 64; i++)
    {
        uint32_t s0 = ROR(w[i - 15], 7) ^ ROR(w[i - 15], 18) ^ (w[i - 15] >> 3);
        uint32_t s1 = ROR(w[i - 2], 17) ^ ROR(w[i - 2], 19) ^ (w[i - 2] >> 10);
        w[i] = w[i - 16] + s0 + w[i - 7] + s1;
    }
    a = s->h[0]; b = s->h[1]; c = s->h[2]; d = s->h[3];
    e = s->h[4]; f = s->h[5]; g = s->h[6]; h = s->h[7];
    for (int i = 0; i < 64; i++)
    {
        uint32_t t1 = h + (ROR(e, 6) ^ ROR(e, 11) ^ ROR(e, 25)) + ((e & f) ^ (~e & g)) + K[i] + w[i];
        uint32_t t2 = (ROR(a, 2) ^ ROR(a, 13) ^ ROR(a, 22)) + ((a & b) ^ (a & c) ^ (b & c));
        h = g; g = f; f = e; e = d + t1; d = c; c = b; b = a; a = t1 + t2;
    }
    s->h[0] += a; s->h[1] += b; s->h[2] += c; s->h[3] += d;
    s->h[4] += e; s->h[5] += f; s->h[6] += g; s->h[7] += h;
}

static void sha_init(sha_t *s)
{
    static const uint32_t iv[8] = { 0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
                                    0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19 };
    memcpy(s->h, iv, sizeof(iv));
    s->n = 0;
    s->k = 0;
}

static void sha_update(sha_t *s, const uint8_t *d, size_t n)
{
    for (size_t i = 0; i < n; i++)
    {
        s->b[s->k++] = d[i];
        if (s->k == 64)
        {
            sha_block(s, s->b);
            s->k = 0;
        }
    }
    s->n += n;
}

static void sha_final(sha_t *s, uint8_t out[32])
{
    uint64_t bits = s->n * 8;
    uint8_t one = 0x80, zero = 0;

    sha_update(s, &one, 1);
    while (s->k != 56)
    {
        sha_update(s, &zero, 1);
    }
    for (int i = 7; i >= 0; i--)
    {
        uint8_t v = (uint8_t)(bits >> (8 * i));
        sha_update(s, &v, 1);
    }
    for (int i = 0; i < 8; i++)
    {
        out[4 * i] = (uint8_t)(s->h[i] >> 24);
        out[4 * i + 1] = (uint8_t)(s->h[i] >> 16);
        out[4 * i + 2] = (uint8_t)(s->h[i] >> 8);
        out[4 * i + 3] = (uint8_t)s->h[i];
    }
}

psa_status_t psa_crypto_init(void) { return PSA_SUCCESS; }

psa_status_t psa_hash_compute(psa_algorithm_t alg, const uint8_t *in, size_t n,
                              uint8_t *hash, size_t size, size_t *length)
{
    sha_t s;

    if (alg != PSA_ALG_SHA_256 || size < 32)
    {
        return -1;
    }
    sha_init(&s);
    sha_update(&s, in, n);
    sha_final(&s, hash);
    *length = 32;
    return PSA_SUCCESS;
}

esp_err_t se_file_sha256(const char *path, char hex[65])
{
    char p[512];
    host_path(path, p, sizeof(p));
    FILE *f = fopen(p, "rb");
    if (f == NULL)
    {
        return ESP_ERR_NOT_FOUND;
    }

    sha_t s;
    uint8_t buf[4096], out[32];
    size_t n;

    sha_init(&s);
    while ((n = fread(buf, 1, sizeof(buf), f)) > 0)
    {
        sha_update(&s, buf, n);
    }
    fclose(f);
    sha_final(&s, out);
    for (int i = 0; i < 32; i++)
    {
        sprintf(hex + 2 * i, "%02x", out[i]);
    }
    return ESP_OK;
}

/* ---- the rest of what the binding files link against -------------------------- */

const char *esp_err_to_name(esp_err_t code)
{
    switch (code)
    {
        case ESP_OK: return "ESP_OK";
        case ESP_FAIL: return "ESP_FAIL";
        case ESP_ERR_NO_MEM: return "ESP_ERR_NO_MEM";
        case ESP_ERR_INVALID_ARG: return "ESP_ERR_INVALID_ARG";
        case ESP_ERR_INVALID_STATE: return "ESP_ERR_INVALID_STATE";
        case ESP_ERR_INVALID_SIZE: return "ESP_ERR_INVALID_SIZE";
        case ESP_ERR_NOT_FOUND: return "ESP_ERR_NOT_FOUND";
        case ESP_ERR_NOT_SUPPORTED: return "ESP_ERR_NOT_SUPPORTED";
        case ESP_ERR_TIMEOUT: return "ESP_ERR_TIMEOUT";
        case ESP_ERR_INVALID_RESPONSE: return "ESP_ERR_INVALID_RESPONSE";
        case ESP_ERR_NOT_ALLOWED: return "ESP_ERR_NOT_ALLOWED";
        default: return "ESP_ERR_UNKNOWN";
    }
}

/* Berry's heap, capped like the WiCAN's PSRAM when WICAN_SIM_HEAP is set */
static size_t s_heap_cap, s_heap_used, s_heap_peak;

static size_t heap_cost(size_t n)
{
    size_t c = (n + 3) & ~(size_t)3;
    return (c < 16 ? 16 : c) + 4;
}

void *berry_port_malloc(size_t n)
{
    if (s_heap_cap && s_heap_used + heap_cost(n) > s_heap_cap)
    {
        return NULL;
    }
    size_t *p = malloc(n + sizeof(size_t));
    if (p == NULL)
    {
        return NULL;
    }
    *p = n;
    s_heap_used += heap_cost(n);
    if (s_heap_used > s_heap_peak)
    {
        s_heap_peak = s_heap_used;
    }
    return p + 1;
}

void berry_port_free(void *ptr)
{
    if (ptr != NULL)
    {
        size_t *p = (size_t *)ptr - 1;
        s_heap_used -= heap_cost(*p);
        free(p);
    }
}

void *berry_port_realloc(void *ptr, size_t n)
{
    if (ptr == NULL)
    {
        return berry_port_malloc(n);
    }
    if (n == 0)
    {
        berry_port_free(ptr);
        return NULL;
    }
    size_t *p = (size_t *)ptr - 1;
    size_t old = *p;
    if (s_heap_cap && s_heap_used - heap_cost(old) + heap_cost(n) > s_heap_cap)
    {
        return NULL;
    }
    size_t *q = realloc(p, n + sizeof(size_t));
    if (q == NULL)
    {
        return NULL;
    }
    s_heap_used = s_heap_used - heap_cost(old) + heap_cost(n);
    if (s_heap_used > s_heap_peak)
    {
        s_heap_peak = s_heap_used;
    }
    *q = n;
    return q + 1;
}

void berry_port_write(const char *buffer, size_t length)
{
    fwrite(buffer, 1, length, stderr); /* print() */
}

/* sleep_ms(ms) and millis(), the engine's own bindings the script uses */
static int b_sleep_ms(bvm *vm)
{
    se_check_budget(vm);
    if (be_top(vm) < 1 || !be_isint(vm, 1) || be_toint(vm, 1) < 0)
    {
        be_raise(vm, "value_error", "sleep_ms(ms)");
    }
    event("sleep", "%lld", (long long)be_toint(vm, 1));
    advance_to(s_now + (int64_t)be_toint(vm, 1) * 1000);
    be_return_nil(vm);
}

/* can_start(): the bus is always up here; under a held lock it refuses, as
   se_refuse_when_locked() does on the device */
static int b_can_start(bvm *vm)
{
    se_check_budget(vm);
    if (s_locked || s_committed)
    {
        be_raise(vm, "obd_error", "an ECU flash holds the lock: only the flash_* bindings reach the bus");
    }
    be_pushbool(vm, true);
    be_return(vm);
}

static int b_millis(bvm *vm)
{
    be_pushint(vm, (bint)(s_now / 1000));
    be_return(vm);
}

static void reg(bvm *vm, const char *name, bntvfunc f)
{
    be_pushntvfunction(vm, f);
    be_setglobal(vm, name);
    be_pop(vm, 1);
}

static char *slurp(const char *path, size_t *len)
{
    FILE *f = fopen(path, "rb");
    if (f == NULL)
    {
        return NULL;
    }
    fseek(f, 0, SEEK_END);
    long n = ftell(f);
    fseek(f, 0, SEEK_SET);
    char *buf = malloc((size_t)n + 1);
    if (buf == NULL || fread(buf, 1, (size_t)n, f) != (size_t)n)
    {
        fclose(f);
        free(buf);
        return NULL;
    }
    fclose(f);
    buf[n] = '\0';
    if (len)
    {
        *len = (size_t)n;
    }
    return buf;
}

int main(int argc, char **argv)
{
    const char *script = NULL, *params = NULL;

    for (int i = 1; i + 1 < argc; i += 2)
    {
        if (strcmp(argv[i], "-script") == 0) script = argv[i + 1];
        else if (strcmp(argv[i], "-params") == 0) params = argv[i + 1];
        else if (strcmp(argv[i], "-sd") == 0) s_sd_root = argv[i + 1];
        else if (strcmp(argv[i], "-max_runtime_ms") == 0) s_max_runtime_ms = atoll(argv[i + 1]);
        else if (strcmp(argv[i], "-locked") == 0) s_locked = strcmp(argv[i + 1], "1") == 0;
        else die("usage: wican-flash-sim -script x.be -params p.json -sd dir");
    }
    if (script == NULL)
    {
        die("usage: wican-flash-sim -script x.be -params p.json -sd dir");
    }

    char *src = slurp(script, NULL);
    if (src == NULL)
    {
        die("cannot read the script");
    }
    if (params != NULL)
    {
        char *p = slurp(params, NULL);
        if (p == NULL || (s_params = cJSON_Parse(p)) == NULL)
        {
            die("cannot read the params");
        }
        free(p);
    }
    else
    {
        s_params = cJSON_CreateObject();
    }

    if (getenv("WICAN_SIM_HEAP") != NULL)
    {
        s_heap_cap = (size_t)atoll(getenv("WICAN_SIM_HEAP"));
    }
    s_run_start = s_now;

    bvm *vm = be_vm_new();

    se_flash_bindings_register(vm);
    reg(vm, "sleep_ms", b_sleep_ms);
    reg(vm, "millis", b_millis);
    reg(vm, "can_start", b_can_start);

    int r = be_loadstring(vm, src);

    if (r == BE_OK)
    {
        r = be_pcall(vm, 0);
    }

    se_tp_epilogue();
    fprintf(stderr, "wican-flash-sim: Berry heap peak %zu bytes\n", s_heap_peak);
    if (r != BE_OK)
    {
        const char *kind = (be_top(vm) >= 2) ? be_tostring(vm, -2) : "error";
        const char *msg = (be_top(vm) >= 1) ? be_tostring(vm, -1) : "?";

        printf("Z fail %s: %s\n", kind ? kind : "?", msg ? msg : "?");
    }
    else if (s_committed && s_abort)
    {
        printf("Z fail aborted after flash_commit()\n"); /* se_flash_run_end */
    }
    else
    {
        printf("Z ok %s\n", (be_top(vm) >= 1 && be_isstring(vm, -1)) ? be_tostring(vm, -1) : "");
    }
    fflush(stdout);
    be_vm_delete(vm);
    free(src);
    return 0;
}
