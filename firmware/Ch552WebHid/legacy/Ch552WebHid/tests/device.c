// Native device harness. No USB access. Replace ROM operations with a byte array,
// and call the same C leaf functions that are separately compiled for the 8051.
#include <assert.h>
#include <stdio.h>
#include <string.h>
#define HOST_TEST
#include "../Firmware.c"

#define APP_VERSION 1
#define heartbeat demo1
#include "../apps/heartbeat.c"
#undef heartbeat
#undef PERIOD
#undef APP_VERSION
#define APP_VERSION 2
#define heartbeat demo2
#include "../apps/heartbeat.c"

static uint8_t flash[2 * SLOT_SIZE], chip = 0x52;
static unsigned writes, fail_at, partial;
static uint16_t now;

uint8_t chip_id(void) { return chip; }
uint8_t read_byte(uint16_t address) {
    assert(address >= SLOT_A && address < SLOT_B + SLOT_SIZE);
    return flash[address - SLOT_A];
}
uint8_t write_word(uint16_t address, uint16_t word) {
    unsigned i = address - SLOT_A;
    assert(!(address & 1) && i + 1 < sizeof(flash));
    assert(!active_base || address < active_base || address >= active_base + SLOT_SIZE);
    ++writes;
    if (writes != fail_at || partial) flash[i] = (uint8_t)word;
    if (writes == fail_at) return partial == 2; // lost write, tear, or false success
    flash[i + 1] = (uint8_t)(word >> 8);
    return 1;
}
uint16_t call_app(uint16_t elapsed) {
    const uint8_t *app = flash + active_base - SLOT_A;
    if (!memcmp(app, image1, sizeof(image1))) return demo1(elapsed);
    assert(!memcmp(app, image2, sizeof(image2)));
    return demo2(elapsed);
}

static void fresh(void) {
    memset(flash, 0xff, sizeof(flash));
    writes = fail_at = partial = now = 0;
    firmware_start(now);
}

static void request(uint8_t op, uint8_t id) {
    memset(packet, 0, sizeof(packet));
    packet[0] = 'U'; packet[1] = 'R'; packet[2] = 1;
    packet[3] = op; packet[6] = id;
    put16(10, 777);
    if (op == BEGIN) {
        packet[7] = 5;
        put16(8, image_length(id));
        put16(28, image_crc(id));
    }
}

static uint8_t exchange(void) {
    put16(30, report_crc());
    firmware_command(now);
    assert(get16(30) == report_crc());
    return packet[6];
}

static void stage(uint8_t id) {
    request(BEGIN, id);
    assert(exchange() == OK);
    while (received < image_length(id)) {
        uint8_t n = image_length(id) - received;
        if (n > 16) n = 16;
        request(DATA, id);
        packet[7] = n; put16(8, received);
        for (uint8_t i = 0; i < n; ++i) packet[12+i] = image_byte(id, received+i);
        assert(exchange() == OK && get16(10) == received);
    }
    request(COMMIT, id);
}

static void test_reject(void) {
    fresh();
    chip = 0x51;
    request(BEGIN, 1); assert(exchange() == CHIP);
    chip = 0x52;
    request(BEGIN, 0); assert(exchange() == TARGET);
    request(BEGIN, 1); packet[7] = 0; assert(exchange() == POWER);
    request(BEGIN, 1); packet[28] ^= 1; assert(exchange() == CONTENT);
    request(BEGIN, 2); put16(8, 0xffff); assert(exchange() == CONTENT);
    request(BEGIN, 2); put16(30, report_crc() ^ 1); firmware_command(now);
    assert(packet[6] == FRAME && !target);
    request(BEGIN, 1); assert(exchange() == OK);
    request(BEGIN, 2); assert(exchange() == BUSY);
    request(COMMIT, 1); put16(10, 778); assert(exchange() == ORDER);
    request(DATA, 1); packet[7] = 17; assert(exchange() == ORDER);
    request(DATA, 1); packet[7] = 1; put16(8, 3); assert(exchange() == ORDER);
    request(COMMIT, 1); assert(exchange() == ORDER && !target);
    request(BEGIN, 1); assert(exchange() == OK);
    request(DATA, 1); packet[7] = 1; packet[12] = image1[0];
    assert(exchange() == OK);
    request(DATA, 1); packet[7] = 1; packet[12] = image1[0];
    assert(exchange() == ORDER && received == 1);
    request(DATA, 1); packet[7] = 1; put16(8, 1); packet[12] = image1[1] ^ 1;
    assert(exchange() == CONTENT && !target);
    stage(1); pending[0] ^= 1; assert(exchange() == CONTENT);
    stage(1); request(CANCEL, 1); assert(exchange() == OK && !target);
    stage(1); firmware_discard(); assert(exchange() == ORDER);
    now = 0xfffe; stage(1);
    now += SESSION_MS; firmware_tick(now);
    assert(exchange() == ORDER && !target);
    assert(!program(0x2000, 0, 0) && !program(SLOT_A, SLOT_SIZE, 0) && !program(SLOT_B, 1, 0));
    assert(!writes);
}

static void test_interrupt(uint8_t old) {
    uint8_t backup[sizeof(flash)];
    uint8_t next = old == 1 ? 2 : 1;
    unsigned count;
    memcpy(backup, flash, sizeof(backup));
    writes = 0; stage(next);
    assert(exchange() == OK && version == next);
    count = writes;
    for (partial = 0; partial < 3; ++partial) {
        for (fail_at = 1; fail_at <= count; ++fail_at) {
            memcpy(flash, backup, sizeof(backup));
            writes = 0;
            firmware_start(now);
            assert(version == old);
            stage(next);
            uint8_t result = exchange();
            firmware_start(now);
            // A torn word can still be correct if the untouched high byte matched.
            assert(version == old || version == next);
            if (result == OK) assert(version == next);
            else assert(result == FLASH_ERROR);
            if (!partial) assert(version == old && result == FLASH_ERROR);
            if (version == next) assert(fail_at == count || partial == 2);
        }
    }
    printf("Interrupted install v%u -> v%u: %u fault cases passed\n", old, next, count * 3);
    memcpy(flash, backup, sizeof(backup));
    fail_at = partial = writes = 0;
    firmware_start(now);
    stage(next);
    assert(exchange() == OK && version == next && writes == count);
    if (generation < 3) assert(packet[22] > 0);
    else assert(packet[22] == 0);
    firmware_start(now);
    assert(version == next && !beats);
}

static void test_install(void) {
    fresh();
    test_interrupt(0);
    assert(active_base == SLOT_A && generation == 1);
    request(BEGIN, 1); assert(exchange() == SAME);
    assert(!program(SLOT_A, 0, 0));
    firmware_tick(999); assert(!beats);
    firmware_tick(1000); assert(beats == 1);
    test_interrupt(1);
    assert(active_base == SLOT_B && generation == 2);
    firmware_tick(250); assert(beats == 1);
    test_interrupt(2);
    assert(active_base == SLOT_A && generation == 3);
    flash[0] ^= 1;
    firmware_start(now); assert(version == 2);
    flash[SLOT_SIZE + TRAILER] ^= 1;
    firmware_start(now); assert(!active_base && !version);
}

// Browser integration uses a child process with a fixed 32-byte report pipe.
static void serve(void) {
    unsigned t, value;
    fresh();
    while (scanf("%u", &t) == 1) {
        now = (uint16_t)t;
        for (uint8_t i = 0; i < 32; ++i) {
            if (scanf("%2x", &value) != 1) return;
            packet[i] = (uint8_t)value;
        }
        firmware_tick(now);
        firmware_command(now);
        for (uint8_t i = 0; i < 32; ++i) printf("%02x", packet[i]);
        putchar('\n'); fflush(stdout);
    }
}

int main(int argc, char **argv) {
    if (argc == 2 && strcmp(argv[1], "--pipe") == 0) serve();
    else {
        test_reject();
        test_install();
        puts("Firmware protocol, slot recovery and heartbeat checks passed");
    }
    return 0;
}
