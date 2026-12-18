/*
 * pryon_stream: runs the unit's own wake-word engine (libpryon.so + a model set
 * from the owner's firmware) on a live 16 kHz mono s16le stdin stream and writes
 * one line per result to stdout.
 *
 * Copyright (c) 2026 technolexa contributors (MIT License; see LICENSE).
 * Adapted for TECHO5: PryonDecoder_SetNttConfiguration is optional (only
 * required when -M is given), the aligner (-a/-s) is omitted per plan, and
 * option parsing and EINTR handling are tightened. Nothing of Amazon's is in
 * this file.
 *
 *   pryon_stream [-A bytes] [-m manifest]... [-M ntt-mode] [-L level] [-p name=value]... [-c fd] [-k KEYWORD] [-v]
 *
 *   KW <keyword> <type> <begin> <end> [<set>]
 *                                       a result: type 2 accept, 0 a candidate
 *                                       the classifier rejected (near miss);
 *                                       begin/end in samples from stream start;
 *                                       <set> (0-based, the -m it came from) is
 *                                       written only when more than one -m is given
 *   RESTART <n> <ok|failed>             the engine ended a decoder and it was
 *                                       recreated (at most once per second per
 *                                       decoder while recreation fails)
 *   READY / END <samples>               the decoders are ready; stdin ended
 *
 * -A sets RLIMIT_AS (soft and hard, in bytes) before dlopen.
 * -m sets a manifest path inside the chroot (default en-US ALEXA). Given more than
 *    once (up to MAXSETS), the one engine loads each model set and runs one decoder
 *    per set on the same audio, so two words cost one engine, not two.
 * -M sets the NTT configuration mode (requires PryonDecoder_SetNttConfiguration).
 * -L sets the maximum Pryon log level written to stderr (default 2; higher
 *    values pass more verbose library messages; -v still forwards all levels).
 * -p sets a client property on every decoder created (repeatable, up to 8).
 * -c reads live "name=value" property lines from fd (non-blocking, between blocks).
 * -k is accepted for CLI compatibility with technolexa's tool.
 * -v writes all of the library's log output to stderr.
 * VENDORWAKE_TRACE=1 writes startup trace lines ("pryon_stream: main",
 * "pryon_stream: dlopen ok" / dlerror text) to stderr.
 *
 * Sandbox contract: runs inside a read-only chroot with only /system,
 * /dev/null, /dev/urandom, and inherited pipes; /proc is intentionally absent,
 * so this helper must never open or depend on /proc.
 *
 * Build (NDK r28c, armv7a-linux-androideabi21):
 *   tools/vendorwake/build.sh
 */
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <time.h>
#include <unistd.h>

#define MAXCH 32
#define MAXSETS 4

typedef struct {
    int32_t encoding, sampleRate, bitsPerSample, numChannels, channelTypes[MAXCH];
} Fmt;

typedef struct {
    uint8_t _u00[0x08];
    uint64_t begin;
    uint8_t _u10[0x0c];
    const char *keyword;
    uint8_t _u20[4];
    int32_t type;
    uint32_t msize;
    const void *meta;
    uint8_t _u30[0x10];
    uint64_t end;
} EnumRes;

static int (*SetLog)(void (*)(int, const char *, const char *));
static int (*SetEnum)(void (*)(const char *, EnumRes *));
static int (*MsNew)(const char *, const char *, const char *);
static void (*FmtDefault)(Fmt *);
static int (*DecNew)(const char *, const char *, const char *, Fmt, const char *);
static int (*SetNtt)(const char *, int);
static int (*Push)(const char *, uint64_t, const int16_t *, uint32_t);
static int (*DecDel)(const char *);

typedef struct {
    const char *name;
    uint32_t pad;
    int64_t value;
} Prop;

typedef struct {
    uint32_t one;
    const Prop *property;
} PropEvent;

static int (*PushProps)(const char *, const PropEvent *, uint32_t);

static Prop props[8];
static unsigned nprops;
static char propnames[8][32];

static void push_props(const char *dec) {
    PropEvent ev[8];
    for (unsigned i = 0; i < nprops; i++) {
        ev[i].one = 1;
        ev[i].property = &props[i];
    }
    if (nprops && PushProps(dec, ev, nprops)) {
        fprintf(stderr, "client properties refused\n");
    }
}

/* Parse "name=value" and store it for the current and any future decoder.
 * Returns 1 if the property was added or its value changed. */
static int set_prop(const char *kv) {
    const char *eq = strchr(kv, '=');
    size_t n = eq ? (size_t)(eq - kv) : 0;
    if (!eq || !n || n >= sizeof propnames[0] || eq[1] == '\0') {
        return 0;
    }
    char *end = NULL;
    errno = 0;
    long long v = strtoll(eq + 1, &end, 10);
    if (errno != 0 || end == eq + 1 || (*end != '\0' && *end != '\r')) {
        return 0;
    }
    unsigned i;
    for (i = 0; i < nprops && (strlen(propnames[i]) != n || strncmp(propnames[i], kv, n)); i++) {
    }
    if (i == nprops) {
        if (nprops == 8) {
            return 0;
        }
        memcpy(propnames[i], kv, n);
        propnames[i][n] = '\0';
        props[i].name = propnames[i];
        nprops++;
    } else if (props[i].value == v) {
        return 0;
    }
    props[i].value = v;
    return 1;
}

/* One decoder per model set, all fed the same audio. */
typedef struct {
    const char *manifest;
    char ms[16];         /* model set name */
    char dec[32];        /* current decoder name: "s<set>-dec-<serial>" */
    uint64_t base;       /* stream sample offset where the current decoder started */
    uint64_t at;         /* samples pushed to the current decoder */
    long long next;      /* earliest time (ms) to try recreating a refused decoder */
    int dead;            /* the decoder is gone and not yet recreated */
} Set;

static Set sets[MAXSETS];
static int nsets;

static int ctl = -1;
static char cbuf[256];
static size_t clen;

/* Drain any complete "name=value" lines from the non-blocking control fd and
 * push changes to every live decoder. */
static void read_ctl(void) {
    ssize_t r;
    int changed = 0;
    while (ctl >= 0 && clen < sizeof cbuf - 1) {
        r = read(ctl, cbuf + clen, sizeof cbuf - 1 - clen);
        if (r <= 0) {
            if (r < 0 && errno == EINTR) {
                continue;
            }
            break;
        }
        clen += (size_t)r;
        cbuf[clen] = '\0';
        char *nl;
        while ((nl = memchr(cbuf, '\n', clen))) {
            *nl = '\0';
            changed |= set_prop(cbuf);
            clen -= (size_t)(nl + 1 - cbuf);
            memmove(cbuf, nl + 1, clen);
        }
    }
    if (clen == sizeof cbuf - 1) {
        clen = 0; /* Drop a line too long for any property. */
    }
    for (int i = 0; changed && i < nsets; i++) {
        if (!sets[i].dead) {
            push_props(sets[i].dec);
        }
    }
}

static int verbose;       /* -v: forward all library log lines to stderr. */
static int log_level = 2; /* -L: max Pryon log level forwarded to stderr (default 2). */

/* Serialize stdout writes across the main thread and Pryon's callback threads. */
static pthread_mutex_t out_mu = PTHREAD_MUTEX_INITIALIZER;

static void say(const char *fmt, ...) {
    va_list a;
    va_start(a, fmt);
    pthread_mutex_lock(&out_mu);
    vprintf(fmt, a);
    fflush(stdout);
    pthread_mutex_unlock(&out_mu);
    va_end(a);
}

static long long now_ms(void) {
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (long long)t.tv_sec * 1000 + t.tv_nsec / 1000000;
}

/* Forward Pryon library log lines up to log_level (default 2), or all levels with -v. */
static void on_log(int level, const char *tag, const char *msg) {
    if (level <= log_level || verbose) {
        fprintf(stderr, "pryon %s: %s\n", tag ? tag : "", msg ? msg : "");
    }
}

/* The set a decoder name ("s<set>-dec-<serial>") belongs to, or -1. */
static int set_of(const char *dec) {
    if (!dec || dec[0] != 's' || dec[1] < '0' || dec[1] >= '0' + MAXSETS || dec[2] != '-') {
        return -1;
    }
    return dec[1] - '0';
}

static void on_enum(const char *dec, EnumRes *r) {
    if (r->keyword && !strcmp(r->keyword, "_WAKEWORDFREE_")) {
        return; /* Turn-taking's internal pseudo-word. */
    }
    int i = set_of(dec);
    if (i < 0 || i >= nsets) {
        return;
    }
    uint64_t b = __atomic_load_n(&sets[i].base, __ATOMIC_ACQUIRE);
    if (nsets > 1) {
        say("KW %s %d %llu %llu %d\n",
            r->keyword ? r->keyword : "?",
            r->type,
            (unsigned long long)(b + r->begin),
            (unsigned long long)(b + r->end),
            i);
        return;
    }
    say("KW %s %d %llu %llu\n",
        r->keyword ? r->keyword : "?",
        r->type,
        (unsigned long long)(b + r->begin),
        (unsigned long long)(b + r->end));
}

static void *sym(void *h, const char *n) {
    void *s = dlsym(h, n);
    if (!s) {
        fprintf(stderr, "libpryon.so lacks %s\n", n);
        exit(2);
    }
    return s;
}

static int parse_int(const char *s, int *out) {
    if (!s || *s == '\0') {
        return -1;
    }
    char *end = NULL;
    errno = 0;
    long v = strtol(s, &end, 10);
    if (errno != 0 || end == s || *end != '\0' || v < INT_MIN || v > INT_MAX) {
        return -1;
    }
    *out = (int)v;
    return 0;
}

/* Parse a positive decimal byte count for -A (RLIMIT_AS). Rejects empty
 * strings, signs, leading whitespace, trailing garbage, zero, overflow,
 * values >= RLIM_INFINITY, and values that would truncate in rlim_t. */
static int parse_rlimit_bytes(const char *s, rlim_t *out) {
    if (!s || s[0] < '0' || s[0] > '9') {
        return -1;
    }
    char *end = NULL;
    errno = 0;
    unsigned long long v = strtoull(s, &end, 10);
    if (errno != 0 || end == s || *end != '\0' || v == 0) {
        return -1;
    }
    if (v >= (unsigned long long)RLIM_INFINITY) {
        return -1;
    }
    rlim_t r = (rlim_t)v;
    if ((unsigned long long)r != v) {
        return -1;
    }
    *out = r;
    return 0;
}

int main(int argc, char **argv) {
    const char *trace_env = getenv("VENDORWAKE_TRACE");
    int trace = (trace_env != NULL && strcmp(trace_env, "1") == 0);
    if (trace) {
        fprintf(stderr, "pryon_stream: main\n");
        fflush(stderr);
    }

    const char *keyword = NULL;
    rlim_t as_limit = 0;
    int as_limit_set = 0;
    int mode = 0, mode_set = 0, opt, serial = 0, restarts = 0;

    setvbuf(stdout, NULL, _IOLBF, 0);

    while ((opt = getopt(argc, argv, "A:m:M:L:p:c:k:v")) != -1) {
        if (opt == 'A') {
            if (parse_rlimit_bytes(optarg, &as_limit) != 0) {
                fprintf(stderr, "invalid -A value: %s\n", optarg);
                return 1;
            }
            as_limit_set = 1;
        } else if (opt == 'm') {
            if (nsets == MAXSETS) {
                fprintf(stderr, "too many -m model sets (max %d)\n", MAXSETS);
                return 1;
            }
            sets[nsets++].manifest = optarg;
        } else if (opt == 'M') {
            if (parse_int(optarg, &mode) != 0) {
                fprintf(stderr, "invalid -M value: %s\n", optarg);
                return 1;
            }
            mode_set = 1;
        } else if (opt == 'L') {
            if (parse_int(optarg, &log_level) != 0 || log_level < 0) {
                fprintf(stderr, "invalid -L value: %s\n", optarg);
                return 1;
            }
        } else if (opt == 'v') {
            verbose = 1;
        } else if (opt == 'p') {
            if (!strchr(optarg, '=')) {
                fprintf(stderr, "invalid -p property (want name=value): %s\n", optarg);
                return 1;
            }
            set_prop(optarg);
        } else if (opt == 'c') {
            if (parse_int(optarg, &ctl) != 0 || ctl < 0) {
                fprintf(stderr, "invalid -c fd: %s\n", optarg);
                return 1;
            }
        } else if (opt == 'k') {
            keyword = optarg;
        } else {
            fprintf(stderr,
                    "usage: %s [-A bytes] [-m manifest]... [-M ntt-mode] [-L level] [-p name=value]... [-c fd] [-k KEYWORD] [-v] < s16le-16k-mono\n",
                    argv[0]);
            return 1;
        }
    }
    (void)keyword;
    if (nsets == 0) {
        sets[nsets++].manifest = "/system/local/models/keyword/en-US/ALEXA/pryon.manifest";
    }

    if (as_limit_set) {
        struct rlimit rl;
        rl.rlim_cur = as_limit;
        rl.rlim_max = as_limit;
        if (setrlimit(RLIMIT_AS, &rl) != 0) {
            fprintf(stderr, "setrlimit(RLIMIT_AS=%llu): %s\n",
                    (unsigned long long)as_limit, strerror(errno));
            return 1;
        }
        if (trace) {
            fprintf(stderr, "pryon_stream: rlimit_as %llu ok\n",
                    (unsigned long long)as_limit);
            fflush(stderr);
        }
    }

    if (ctl >= 0) {
        int flags = fcntl(ctl, F_GETFL);
        if (flags >= 0) {
            (void)fcntl(ctl, F_SETFL, flags | O_NONBLOCK);
        }
    }

    void *h = dlopen("/system/lib/libpryon.so", RTLD_NOW);
    if (!h) {
        const char *err = dlerror();
        if (trace) {
            fprintf(stderr, "pryon_stream: dlopen failed: %s\n", err ? err : "(unknown)");
            fflush(stderr);
        } else {
            fprintf(stderr, "dlopen: %s\n", err ? err : "(unknown)");
        }
        return 2;
    }
    if (trace) {
        fprintf(stderr, "pryon_stream: dlopen ok\n");
        fflush(stderr);
    }

    SetLog = sym(h, "PryonApi_SetLoggingCallback");
    SetEnum = sym(h, "PryonApi_SetEnumeratedResultCallback");
    MsNew = sym(h, "PryonModelSet_New");
    FmtDefault = sym(h, "PryonDecoder_NewPryonMultichannelAudioFormat_Default");
    DecNew = sym(h, "PryonDecoder_NewSpotterAudioDecoder");
    Push = sym(h, "PryonDecoder_PushAudioEventSamples");
    DecDel = sym(h, "PryonDecoder_Delete");
    PushProps = sym(h, "PryonDecoder_PushClientEvents");

    /* Older Dot builds omit PryonDecoder_SetNttConfiguration; only fail if -M was requested. */
    SetNtt = dlsym(h, "PryonDecoder_SetNttConfiguration");
    if (mode_set && !SetNtt) {
        fprintf(stderr, "libpryon.so lacks PryonDecoder_SetNttConfiguration (required by -M)\n");
        return 2;
    }

    SetLog(on_log);
    SetEnum(on_enum);
    Fmt fmt;
    FmtDefault(&fmt);
    for (int i = 0; i < nsets; i++) {
        Set *st = &sets[i];
        snprintf(st->ms, sizeof st->ms, "stream-ms-%d", i);
        if (MsNew(st->ms, st->manifest, "")) {
            fprintf(stderr, "model set refused: %s\n", st->manifest);
            return 3;
        }
        snprintf(st->dec, sizeof st->dec, "s%d-dec-%d", i, ++serial);
        if (DecNew(st->dec, st->ms, "pryon", fmt, "{}")) {
            fprintf(stderr, "decoder refused: %s\n", st->manifest);
            return 3;
        }
        if (mode && SetNtt) {
            SetNtt(st->dec, mode);
        }
        push_props(st->dec);
    }
    say("READY\n");

    int16_t buf[160];
    uint64_t total = 0;
    for (;;) {
        size_t got = 0;
        while (got < sizeof buf) {
            ssize_t r = read(0, (char *)buf + got, sizeof buf - got);
            if (r < 0) {
                if (errno == EINTR) {
                    continue;
                }
                break;
            }
            if (r == 0) {
                break;
            }
            got += (size_t)r;
        }
        uint32_t n = (uint32_t)(got / sizeof(int16_t));
        if (!n) {
            break;
        }
        total += n;
        read_ctl();
        for (int i = 0; i < nsets; i++) {
            Set *st = &sets[i];
            if (!st->dead && !Push(st->dec, st->at, buf, n)) {
                st->at += n;
                continue;
            }

            /* This decoder refused the block (burst guard) or was dead: recreate it at most once per
             * second. The others carry on untouched. */
            long long t = now_ms();
            if (t < st->next) {
                continue;
            }
            st->next = t + 1000;
            if (!st->dead) {
                DecDel(st->dec);
            }
            snprintf(st->dec, sizeof st->dec, "s%d-dec-%d", i, ++serial);
            __atomic_store_n(&st->base, total, __ATOMIC_RELEASE);
            st->at = 0;
            st->dead = DecNew(st->dec, st->ms, "pryon", fmt, "{}") != 0;
            if (!st->dead && mode && SetNtt) {
                SetNtt(st->dec, mode);
            }
            if (!st->dead) {
                push_props(st->dec);
            }
            say("RESTART %d %s\n", ++restarts, st->dead ? "failed" : "ok");
        }
    }

    say("END %llu\n", (unsigned long long)total);
    sleep(1); /* Allow final asynchronous callbacks to flush before exit. */
    for (int i = 0; i < nsets; i++) {
        if (!sets[i].dead) {
            DecDel(sets[i].dec);
        }
    }
    /* _exit: the library's static destructors would otherwise abort ("destruction with joinable worker
     * thread") after the stream has ended cleanly. */
    fflush(NULL);
    _exit(0);
}
