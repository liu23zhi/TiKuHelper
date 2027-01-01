// No device access. The actual Boot0 and Boot1 state machines share only
// synthetic chip storage. Every completed frame is delivered before detaching.
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "v2_role.h"
#include "../v2/Digest.h"

_Alignas(uint16_t) uint8_t flash[0x4000];
uint8_t nv[128], chip = BOARD;
static const uint8_t serial[4] = {1, 2, 3, 4};
static const Role *active;
static unsigned writes, interrupt_at;

static void put(uint8_t *p, uint16_t n) {
    p[0] = (uint8_t)n;
    p[1] = (uint8_t)(n >> 8);
}
static uint16_t get(const uint8_t *p) {
    return p[0] | ((uint16_t)p[1] << 8);
}

// Interrupting a write can leave just one byte or a bad value behind.
uint8_t fixture_word(uint16_t addr, uint16_t value) {
    assert(!(addr & 1));
    assert(active == &boot ? addr >= SYSTEM_BASE && addr < SETTINGS
                           : addr >= SETTINGS && addr < FACTORY_ISP);
    if (++writes == interrupt_at) {
        flash[addr] = (uint8_t)value;
        return 0;
    }
    put(flash + addr, value);
    return 1;
}
uint8_t fixture_byte(uint8_t pos, uint8_t value) {
    assert(pos < sizeof(nv) && (active == &app || pos >= RECORD0));
    if (++writes == interrupt_at) {
        nv[pos] = 0xfe;
        return 0;
    }
    nv[pos] = value;
    return 1;
}

static void power_on(void) {
    active = &boot;
    active->start(0);
}
static void blank(void) {
    memset(flash, 0xff, sizeof(flash));
    memcpy(flash + 0x3ffc, serial, sizeof(serial));
    memset(nv, 0xff, sizeof(nv));
    writes = interrupt_at = 0;
    power_on();
}
static void advance(unsigned ticks);
static void step(uint8_t *frame) {
    switch (active->step(frame)) {
        case START_APP: active = &app; app.start(0); break;
        case MAINTENANCE: active = &boot; boot.start(1); break;
        case REENUMERATE: power_on(); advance(WINDOW); break;
        case STAY: break;
    }
}
static void advance(unsigned ticks) {
    while (ticks--) step(NULL);
}

// One 32-byte report per line. No background clock, no network or hardware.
static int run_pipe(void) {
    char line[96];
    uint8_t bytes[32];
    while (fgets(line, sizeof(line), stdin)) {
        line[strcspn(line, "\r\n")] = 0;
        unsigned ticks;
        char extra;
        if (!strcmp(line, "reset")) {
            power_on();
            puts("ok");
        } else if (sscanf(line, "tick %u%c", &ticks, &extra) == 1 && ticks <= 1000000) {
            advance(ticks);
            puts("ok");
        } else {
            if (strlen(line) != 64 || strspn(line, "0123456789abcdefABCDEF") != 64) return 2;
            for (unsigned i = 0; i < sizeof(bytes); ++i)
                if (sscanf(line + 2*i, "%2hhx", bytes+i) != 1) return 2;
            step(bytes);
            for (unsigned i = 0; i < sizeof(bytes); ++i) printf("%02x", bytes[i]);
            putchar('\n');
        }
        fflush(stdout);
    }
    return ferror(stdin) ? 1 : 0;
}

static uint8_t image[BODY_BYTES], frame[32];
static uint16_t seq;

// Build reports independently of the embedded decoder. Bytes 12..15 identify
// the device except when carrying the payload of an active DATA transfer.
static uint16_t crc16(const uint8_t *src, unsigned size) {
    uint16_t crc = 0xffff;
    for (unsigned i = 0; i < size; ++i) {
        crc ^= (uint16_t)src[i] << 8;
        for (unsigned j = 0; j < 8; ++j)
            crc = (crc << 1) ^ ((crc & 0x8000) ? 0x1021 : 0);
    }
    return crc;
}
static void request(uint8_t op, uint8_t kind, uint16_t tx, uint16_t pos, uint8_t n) {
    memset(frame, 0, sizeof(frame));
    frame[0] = 'T';
    frame[1] = 'K';
    frame[2] = PROTOCOL;
    frame[3] = op;
    put(frame+4, ++seq);
    frame[6] = kind;
    frame[7] = n;
    put(frame+8, pos);
    put(frame+10, tx);
    memcpy(frame+12, serial, 4);
    if (kind == SYSTEM) memcpy(frame+16, boot.pin, 12);
}
static uint8_t exchange(void) {
    uint8_t op = frame[3];
    put(frame+30, crc16(frame, 30));
    step(frame);
    assert(frame[3] == (op | 0x80) && get(frame+4) == seq);
    assert(get(frame+30) == crc16(frame, 30));
    return frame[6];
}
static uint8_t control(uint8_t op, uint16_t tx) {
    request(op, SYSTEM, tx, BODY_BYTES, 5);
    return exchange();
}
static void info(uint8_t role, uint8_t state, uint8_t release) {
    assert(control(INFO, 0) == OK);
    assert((frame[7] & 3) == role && frame[20] == state && frame[21] == release);
    assert(!memcmp(frame+12, serial, 4) && frame[23] == BOARD);
    assert(get(frame+16) == SYSTEM_BASE && get(frame+18) == BODY_BYTES);
    assert((frame[22] >> 4) == release && ((frame[22] >> 2) & 3) == release);
    if (role == RECOVERY) assert(!memcmp(frame+26, boot.pin, 4));
}
static uint8_t chunk(uint8_t kind, uint16_t tx, uint16_t pos, const uint8_t *data, uint8_t n) {
    request(DATA, kind, tx, pos, n);
    assert(n <= 16);
    memcpy(frame+12, data, n);
    return exchange();
}
static void send_all(uint8_t kind, uint16_t tx, const uint8_t *data, unsigned count) {
    for (unsigned i = 0; i < count; i += 16) {
        uint8_t n = count - i > 16 ? 16 : count - i;
        assert(chunk(kind, tx, i, data + i, n) == OK);
        assert(get(frame+8) == i+n);
    }
}
static uint16_t setting_token = 1000;
static uint8_t settings(uint8_t kind, const uint8_t *data, uint16_t size) {
    uint16_t tx = ++setting_token;
    request(BEGIN, kind, tx, size, 5);
    put(frame+28, crc16(data, size));
    assert(exchange() == OK);
    send_all(kind, tx, data, size);
    request(COMMIT, kind, tx, 0, 0);
    return exchange();
}
static void read_back(uint8_t kind, const uint8_t *data, unsigned size) {
    for (unsigned i = 0; i < size; i += 16) {
        uint8_t n = size - i > 16 ? 16 : size - i;
        request(READ, kind, 1, i, n);
        assert(exchange() == OK && !memcmp(frame+12, data+i, n));
    }
    request(READ, kind, 1, size, 1);
    assert(exchange() == TARGET);
}

static void boundaries(void) {
    blank();
    advance(WINDOW + 1);
    info(RECOVERY, 0, 0);
    assert(!get(frame+24) && control(START, 1) == INVALID);
    for (unsigned i = 0; i <= 0xffff; ++i) {
        if ((i & 1) || i < SYSTEM_BASE || i >= SETTINGS) assert(!boot.write_word(i, 0));
        if ((i & 1) || i < SETTINGS || i >= FACTORY_ISP) assert(!app.write_word(i, 0));
    }
    chip ^= 1;
    assert(control(INFO, 0) == TARGET);
    assert(!boot.write_word(SYSTEM_BASE, 0) && !app.write_word(SETTINGS, 0));
    chip = BOARD;
    request(BEGIN, SYSTEM, 1, BODY_BYTES, 5);
    frame[12] ^= 1;
    assert(exchange() == TARGET);
    request(BEGIN, SYSTEM, 1, BODY_BYTES, 5);
    frame[27] ^= 1;
    assert(exchange() == CONTENT);
    request(BEGIN, SYSTEM, 1, BODY_BYTES, 5);
    put(frame+30, crc16(frame, 30) ^ 1);
    step(frame);
    assert(frame[6] == FRAME);
    request(BEGIN, SYSTEM, 1, BODY_BYTES, 0);
    assert(exchange() == POWER);
    request(BEGIN, SYSTEM, 1, BODY_BYTES + 2, 5);
    assert(exchange() == TARGET);
    assert(control(BEGIN, 0) == ORDER && !writes);
}

static void installation(void) {
    assert(control(BEGIN, 1) == OK);
    assert(chunk(SYSTEM, 2, 0, image, 16) == ORDER);
    assert(chunk(SYSTEM, 1, 16, image, 16) == ORDER);
    assert(chunk(SYSTEM, 1, 0, image, 15) == ORDER);
    assert(chunk(SYSTEM, 1, 0, image, 16) == OK);
    assert(chunk(SYSTEM, 1, 0, image, 16) == ORDER);
    assert(control(COMMIT, 1) == ORDER);
    advance(1000);
    assert(chunk(SYSTEM, 1, 16, image+16, 16) == ORDER);
    power_on();
    advance(WINDOW);
    info(RECOVERY, 0, 0);
    assert(control(BEGIN, 1) == ORDER);
    assert(control(BEGIN, 2) == OK);
    image[BODY_BYTES-1] ^= 1;
    send_all(SYSTEM, 2, image, BODY_BYTES);
    image[BODY_BYTES-1] ^= 1;
    assert(control(COMMIT, 2) == CONTENT);
    power_on();
    assert(control(TRY_IMAGE, 3) == INVALID);
    info(RECOVERY, 0, 0);
    assert(control(BEGIN, 3) == OK);
    send_all(SYSTEM, 3, image, BODY_BYTES);
    assert(control(COMMIT, 3) == OK);
    info(TRIAL, TRIED, 2);
    assert(get(frame+10) == 3 && get(frame+28) == 0);
    assert(control(CONFIRM, 4) == ORDER);
    request(CONFIRM, CONFIG, 3, 0, 5);
    assert(exchange() == ORDER);
    info(TRIAL, TRIED, 2);
    request(BEGIN, NAME, 3, 0, 5);
    assert(exchange() == INVALID);

    // Trial cannot survive a loss of power or confirm itself on timeout.
    power_on();
    advance(WINDOW);
    info(RECOVERY, TRIED, 2);
    assert(control(TRY_IMAGE, 3) == ORDER);
    assert(control(TRY_IMAGE, 4) == OK);
    advance(TRIAL_LIMIT - 1);
    info(TRIAL, TRIED, 2);
    advance(1);
    info(RECOVERY, TRIED, 2);
    assert(control(TRY_IMAGE, 5) == OK && control(CONFIRM, 5) == OK);
    advance(200);
    info(NORMAL, CONFIRMED, 2);
    assert(get(frame+24) == 0xffff && !get(frame+28));

    unsigned before = writes;
    power_on();
    advance(WINDOW-1);
    info(RECOVERY, CONFIRMED, 2);
    assert(get(frame+24) == 1);
    assert(control(HOLD, 6) == OK);
    advance(WINDOW+1);
    info(RECOVERY, CONFIRMED, 2);
    assert(!get(frame+24) && control(BEGIN, 6) == SAME && control(START, 6) == OK);
    assert(control(ENTER, 7) == OK);
    advance(WINDOW+1);
    info(RECOVERY, CONFIRMED, 2);
    assert(!get(frame+24));
    power_on();
    advance(WINDOW);
    info(NORMAL, CONFIRMED, 2);
    assert(writes == before);
}

static void data_objects(void) {
    uint8_t config[CONFIG_MAX], name[NAME_MAX];
    for (unsigned i = 0; i < sizeof(config); ++i) config[i] = 'A' + i % 26;
    for (unsigned i = 0; i < sizeof(name); i += 2) put(name+i, 0x4e2d);
    put(name+60, 0xd83d);
    put(name+62, 0xde00);

    unsigned before = writes;
    request(BEGIN, CONFIG, 901, CONFIG_MAX+1, 5);
    assert(exchange() == TARGET);
    request(BEGIN, NAME, 901, NAME_MAX+2, 5);
    assert(exchange() == TARGET);
    request(BEGIN, NAME, 901, 3, 5);
    assert(exchange() == TARGET);
    request(BEGIN, CONFIG, 901, 1, 0);
    assert(exchange() == POWER);
    assert(control(BEGIN, 901) == TARGET);
    assert(settings(NAME, (uint8_t[]){0, 0xd8}, 2) == CONTENT);
    assert(settings(NAME, (uint8_t[]){0, 0xdc}, 2) == CONTENT);
    assert(settings(NAME, (uint8_t[]){' ', 0}, 2) == CONTENT);
    assert(settings(NAME, (uint8_t[]){'A', 0, 10, 0}, 4) == CONTENT);
    assert(settings(NAME, (uint8_t[]){0x28, 0x20}, 2) == CONTENT);
    assert(writes == before);

    assert(settings(CONFIG, config, sizeof(config)) == OK);
    before = writes;
    request(BEGIN, CONFIG, setting_token, sizeof(config), 5);
    put(frame+28, crc16(config, sizeof(config)));
    assert(exchange() == ORDER && writes == before && get(flash+SETTINGS+14) == MARK);
    read_back(CONFIG, config, sizeof(config));
    assert(!memcmp(flash+SETTINGS, "TKHW", 4) && get(flash+SETTINGS+4) == 2);
    assert(settings(NAME, name, sizeof(name)) == OK);
    advance(100);
    info(NORMAL, CONFIRMED, 2);
    assert(get(frame+24) == CONFIG_MAX && get(frame+26) == crc16(config, CONFIG_MAX));
    assert(get(frame+28) == 4 && (frame[7] & 0xfc) == (NAME_MAX << 1));
    assert(app.product[0] == 66 && !memcmp(app.product+2, name, sizeof(name)));
    read_back(NAME, name, sizeof(name));
    read_back(CONFIG, config, sizeof(config));

    // Repairing an invalid image must not touch settings or the name.
    flash[SYSTEM_BASE] ^= 1;
    power_on();
    advance(WINDOW);
    info(RECOVERY, 0, 0);
    assert(control(TRY_IMAGE, 801) == INVALID);
    assert(control(BEGIN, 801) == OK);
    send_all(SYSTEM, 801, image, BODY_BYTES);
    assert(control(COMMIT, 801) == OK);
    info(TRIAL, TRIED, 2);
    read_back(NAME, name, sizeof(name));
    read_back(CONFIG, config, sizeof(config));
    assert(control(CONFIRM, 801) == OK);

    // Invalid name falls back to the default. A bad config suppresses beats.
    nv[8] ^= 1;
    flash[SETTINGS + 16] ^= 1;
    power_on();
    advance(WINDOW + 100);
    info(NORMAL, CONFIRMED, 2);
    assert(frame[7] == NORMAL && get(frame+24) == 0xffff && !get(frame+28));
    assert(app.product[0] == 2 * sizeof("ChaoXing-Plus-Tools"));
    assert(settings(CONFIG, config, 17) == OK);
    read_back(CONFIG, config, 17);
    assert(flash[SETTINGS+16+17] == 0xff);
    assert(settings(NAME, name, 2) == OK && settings(NAME, name, 0) == OK);
    info(NORMAL, CONFIRMED, 2);
    assert(frame[7] == NORMAL && get(frame+24) == 17);

    request(BEGIN, CONFIG, 911, 18, 5);
    assert(exchange() == OK && chunk(CONFIG, 911, 0, config, 16) == OK);
    power_on();
    advance(WINDOW + 100);
    info(NORMAL, CONFIRMED, 2);
    assert(get(frame+24) == 0xffff && !get(frame+28));
    assert(chunk(CONFIG, 911, 16, config+16, 2) == ORDER);
    request(BEGIN, CONFIG, 912, 2, 5);
    put(frame+28, crc16(config, 2) ^ 1);
    assert(exchange() == OK && chunk(CONFIG, 912, 0, config, 2) == OK);
    request(COMMIT, CONFIG, 912, 0, 0);
    assert(exchange() == CONTENT && get(flash+SETTINGS+14) != MARK);
    assert(settings(CONFIG, config, 0) == OK);
    read_back(CONFIG, config, 0);

    request(BEGIN, NAME, 913, NAME_MAX, 5);
    assert(exchange() == OK);
    request(CANCEL, NAME, 913, 0, 0);
    assert(exchange() == OK && chunk(NAME, 913, 0, name, 16) == ORDER);
    assert(settings(NAME, name, 2) == OK);
    interrupt_at = writes + 2;
    assert(settings(NAME, name, sizeof(name)) == FAILURE);
    interrupt_at = 0;
    power_on();
    advance(WINDOW + 25);
    info(NORMAL, CONFIRMED, 2);
    assert(frame[7] == NORMAL && !get(frame+24) && get(frame+28) == 1);
}

static void confirm_record(uint8_t pos, uint16_t generation) {
    uint8_t *r = nv + pos;
    r[0] = 0xa5;
    r[1] = SYSTEM_BASE >> 6;
    r[2] = CONFIRMED;
    r[3] = 2;
    put(r+4, generation);
    put(r+6, 7);
    put(r+8, crc16(r+1, 7));
}
static void record_recovery(void) {
    unsigned before = writes;
    confirm_record(RECORD0, 0xffff);
    confirm_record(RECORD1, 0);
    power_on();
    info(RECOVERY, CONFIRMED, 2);
    assert(!get(frame+8) && get(frame+24) == WINDOW);
    nv[RECORD1] ^= 1;
    power_on();
    info(RECOVERY, CONFIRMED, 2);
    assert(get(frame+8) == 0xffff);
    confirm_record(RECORD1, 0xffff);
    power_on();
    advance(WINDOW);
    info(RECOVERY, 0, 2);
    assert(control(START, 8) == INVALID);
    nv[RECORD0] = nv[RECORD1] = 0;
    power_on();
    advance(WINDOW);
    info(RECOVERY, 0, 2);
    assert(control(START, 8) == INVALID && writes == before);
    assert(control(TRY_IMAGE, 8) == OK);
    info(TRIAL, TRIED, 2);
    assert(control(CONFIRM, 8) == OK);
    power_on();
    advance(WINDOW);
    info(NORMAL, CONFIRMED, 2);
}


// Cut each individual persistent write, including the candidate marker and
// all three journal commits. Never acknowledge an incomplete transition.
static uint8_t install_and_confirm(void) {
    uint8_t result = control(BEGIN, 950);
    for (unsigned i = 0; !result && i < sizeof(image); i += 16)
        result = chunk(SYSTEM, 950, i, image + i, 16);
    if (!result) result = control(COMMIT, 950);
    if (!result) result = control(CONFIRM, 950);
    return result;
}
static void interrupted_writes(void) {
    blank();
    assert(install_and_confirm() == OK);
    unsigned count = writes;
    for (unsigned cut = 1; cut <= count; ++cut) {
        blank();
        interrupt_at = cut;
        assert(install_and_confirm() == FAILURE && writes == cut);
        power_on();
        advance(WINDOW + 1);
        assert(active == &boot && control(START, 951) == INVALID);
        assert(writes == cut);
    }
    printf("Power loss at %u individual system/journal writes verified\n", count);
}

static void read_file(const char *path, uint8_t *dst, size_t size) {
    FILE *f = fopen(path, "rb");
    assert(f && fread(dst, 1, size, f) == size && fgetc(f) == EOF);
    fclose(f);
}

// An optional factory-v1 pair exercises the actual upgrade. Never run our
// release-2 host build in place of v1. Hold the independent Boot0 window.
static void upgrade(const char *factory, const char *record) {
    blank();
    read_file(factory, flash, FACTORY_ISP);
    read_file(record, nv+RECORD0, 10);
    power_on();
    info(RECOVERY, CONFIRMED, 1);
    assert(get(frame+24) == WINDOW && !writes);
    assert(control(BEGIN, 950) == ORDER);
    assert(control(HOLD, 950) == OK);
    advance(WINDOW + 1);
    info(RECOVERY, CONFIRMED, 1);
    assert(!get(frame+24) && !writes);
    uint8_t saved[FACTORY_ISP-SETTINGS];
    memcpy(saved, flash+SETTINGS, sizeof(saved));
    assert(install_and_confirm() == OK);
    power_on();
    advance(WINDOW);
    info(NORMAL, CONFIRMED, 2);
    assert(!memcmp(saved, flash+SETTINGS, sizeof(saved)));
    puts("Boot0 factory-v1 to approved-v2 upgrade verified");
}

// Factory programming and DataFlash provisioning are separate operations.
static void first_boot(void) {
    static uint8_t initial[FACTORY_ISP];
    blank();
    read_file("Ch552WebHid.bin", initial, sizeof(initial));
    memcpy(flash, initial, sizeof(initial));
    power_on();
    advance(WINDOW + 20);
    info(RECOVERY, 0, 2);
    assert(!writes && control(START, 23) == INVALID);
    assert(control(BEGIN, 23) == SAME && !writes);
    assert(control(TRY_IMAGE, 23) == OK);
    info(TRIAL, TRIED, 2);
    assert(control(CONFIRM, 23) == OK);
    power_on();
    advance(WINDOW + 100);
    info(NORMAL, CONFIRMED, 2);
    assert(get(frame+24) == 0 && get(frame+28) == 4);
    assert(!memcmp(initial, flash, sizeof(initial)));
    puts("Factory v2 with blank DataFlash initialized without replacing the system");
}

int main(int argc, char **argv) {
    blank();
    if (argc == 2 && !strcmp(argv[1], "--pipe")) return run_pipe();
    if (argc != 1 && argc != 2 && argc != 4) {
        fputs("usage: v2_device --pipe | [system.bin [factory-v1.bin factory-v1-record0.bin]]\n", stderr);
        return 2;
    }
    read_file(argc > 1 ? argv[1] : "system.bin", image, sizeof(image));
    image_digest(image, sizeof(image));
    assert(!memcmp(digest, boot.pin, 32));
    boundaries();
    installation();
    data_objects();
    record_recovery();
    interrupted_writes();
    first_boot();
    if (argc == 4) upgrade(argv[2], argv[3]);
    puts("CH552 v2 update, confirmation and data checks passed");
    return 0;
}
