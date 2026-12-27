// Resident CH552 updater. The HID interface cannot select a flash address.
// Only the two immutable, independently linked heartbeat programs are eligible.
#include "Firmware.h"
#include "Catalog.h"

#define SLOT_A 0x3000u
#define SLOT_B 0x3400u
#define SLOT_SIZE 0x0400u
#define TRAILER (SLOT_SIZE - 8u)
#define COMMITTED 0x51a5u
#define SESSION_MS 10000u
#define VERSION_QUERY 0xffffu
#define PERIOD_QUERY 0xfffeu

enum { INFO = 1, BEGIN, DATA, COMMIT, CANCEL };
enum { OK, FRAME, TARGET, BUSY, ORDER, CONTENT, FLASH_ERROR, POWER, CHIP, SAME };

RAM uint8_t packet[32];
static RAM uint8_t pending[128];
_Static_assert(sizeof(image1) <= sizeof(pending) && !(sizeof(image1) % 2), "bad v1 length");
_Static_assert(sizeof(image2) <= sizeof(pending) && !(sizeof(image2) % 2), "bad v2 length");
static uint8_t version, target, received;
static uint16_t active_base, generation, period_ms, last_beat, token, last_data;
static uint32_t beats;

#ifdef HOST_TEST
// Native tests replace only hardware access and the MCS-51 function call.
extern uint8_t chip_id(void);
extern uint8_t read_byte(uint16_t address);
extern uint8_t write_word(uint16_t address, uint16_t word);
extern uint16_t call_app(uint16_t elapsed);
#else
#include "include/ch5xx.h"
#define chip_id() CHIP_ID
#define read_byte(address) (*(volatile const __code uint8_t *)(address))

// CH552 manual 6.5: one even-addressed word at 5 V, CPU stalls during programming.
// No page erase and no data/configuration flash operations. Lock before restoring EA.
static uint8_t write_word(uint16_t address, uint16_t word) __critical {
    uint8_t status;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG |= bCODE_WE;
    SAFE_MOD = 0;
    ROM_ADDR = address;
    ROM_DATA = word;
    status = ROM_STATUS;
    if (status & bROM_ADDR_OK) {
        ROM_CTRL = ROM_CMD_WRITE;
        status = ROM_STATUS;
    }
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG &= ~(bCODE_WE | bDATA_WE);
    SAFE_MOD = 0;
    return (status & (bROM_ADDR_OK | bROM_CMD_ERR)) == bROM_ADDR_OK;
}

typedef uint16_t (*Heartbeat)(uint16_t);
static uint16_t call_app(uint16_t elapsed) {
    if (active_base == SLOT_A) return ((Heartbeat)SLOT_A)(elapsed);
    return ((Heartbeat)SLOT_B)(elapsed);
}
#endif

static uint16_t read_word(uint16_t address) {
    uint8_t low = read_byte(address);
    return low | ((uint16_t)read_byte(address + 1u) << 8);
}

static uint8_t image_length(uint8_t id) {
    return id == 1 ? sizeof(image1) : sizeof(image2);
}
static uint16_t image_crc(uint8_t id) {
    return id == 1 ? CRC1 : CRC2;
}
static uint8_t image_byte(uint8_t id, uint8_t i) {
    return id == 1 ? image1[i] : image2[i];
}

static uint8_t valid_slot(uint16_t base) {
    uint8_t id, i;
    if (read_word(base + TRAILER + 6u) != COMMITTED ||
        (read_word(base + TRAILER) ^ read_word(base + TRAILER + 2u)) != 0xffffu)
        return 0;
    id = read_byte(base + TRAILER + 4u);
    if ((id != 1 && id != 2) || (id ^ read_byte(base + TRAILER + 5u)) != 0xff)
        return 0;
    for (i = 0; i < image_length(id); ++i)
        if (read_byte(base + i) != image_byte(id, i)) return 0;
    return id;
}

static uint8_t program(uint16_t base, uint16_t offset, uint16_t value) {
    uint16_t address;
    if ((base != SLOT_A && base != SLOT_B) || base == active_base ||
        offset >= SLOT_SIZE || (offset & 1u) || chip_id() != 0x52) return 0;
    address = base + offset;
    if (read_word(address) == value) return 1;
    if (!write_word(address, value)) return 0;
    return read_word(address) == value;
}

static void activate(uint16_t base, uint16_t now) {
    active_base = base;
    generation = read_word(base + TRAILER);
    version = (uint8_t)call_app(VERSION_QUERY);
    period_ms = call_app(PERIOD_QUERY);
    last_beat = now;
    beats = 0;
}

void firmware_discard(void) {
    target = 0;
    received = 0;
    token = 0;
}

void firmware_start(uint16_t now) {
    uint8_t a, b;
    firmware_discard();
    active_base = generation = period_ms = version = 0;
    last_beat = now;
    beats = 0;
    if (chip_id() != 0x52) return;
    a = valid_slot(SLOT_A);
    b = valid_slot(SLOT_B);
    // Alternating slots differ by one generation, including 0xffff -> 0.
    if (b && (!a || (uint16_t)(read_word(SLOT_B + TRAILER) -
                                read_word(SLOT_A + TRAILER)) == 1u))
        activate(SLOT_B, now);
    else if (a) activate(SLOT_A, now);
}

void firmware_tick(uint16_t now) {
    uint16_t elapsed = now - last_beat;
    if (target && (uint16_t)(now - last_data) >= SESSION_MS) firmware_discard();
    if (active_base && call_app(elapsed)) {
        ++beats;
        last_beat += period_ms;
    }
}

static uint8_t written_words;
static uint8_t install(uint16_t now) {
    uint16_t base = active_base == SLOT_A ? SLOT_B : SLOT_A;
    uint16_t next = generation + 1u;
    uint16_t word;
    uint8_t i;
    if (received != image_length(target)) return ORDER;
    // Validate the entire staged program against the resident catalog before any write.
    for (i = 0; i < received; ++i)
        if (pending[i] != image_byte(target, i)) return CONTENT;
    if (!program(base, TRAILER + 6u, 0)) return FLASH_ERROR;
    for (i = 0; i < received; i += 2) {
        word = pending[i] | ((uint16_t)pending[i + 1] << 8);
        if (read_word(base + i) != word) {
            if (!program(base, i, word)) return FLASH_ERROR;
            ++written_words;
        }
    }
    if (!program(base, TRAILER, next) ||
        !program(base, TRAILER + 2u, (uint16_t)~next) ||
        !program(base, TRAILER + 4u, target | ((uint16_t)(target ^ 0xff) << 8)))
        return FLASH_ERROR;
    for (i = 0; i < received; ++i)
        if (read_byte(base + i) != image_byte(target, i)) return FLASH_ERROR;
    // This is the only commit point. A power loss leaves the old slot untouched.
    if (!program(base, TRAILER + 6u, COMMITTED) || valid_slot(base) != target)
        return FLASH_ERROR;
    activate(base, now);
    return OK;
}

static uint16_t get16(uint8_t pos) {
    return packet[pos] | ((uint16_t)packet[pos + 1] << 8);
}
static void put16(uint8_t pos, uint16_t value) {
    packet[pos] = (uint8_t)value;
    packet[pos + 1] = (uint8_t)(value >> 8);
}

static uint16_t report_crc(void) {
    uint8_t i, n;
    uint16_t crc = 0xffff;
    for (i = 0; i < 30; ++i) {
        crc ^= (uint16_t)packet[i] << 8;
        for (n = 0; n < 8; ++n)
            crc = (crc << 1) ^ ((crc & 0x8000u) ? 0x1021u : 0u);
    }
    return crc;
}

// 32-byte reports, no HID report number. Request: "UR", protocol, opcode,
// LE sequence, version, count/5V acknowledgement, offset/size, token,
// up to 16 bytes, image CRC (BEGIN), then CRC16-CCITT-FALSE of bytes 0..29.
static uint8_t handle(uint16_t now) {
    uint8_t id = packet[6], count = packet[7], i, result;
    uint16_t nonce = get16(10), offset = get16(8);
    if (packet[0] != 'U' || packet[1] != 'R' || packet[2] != 1 ||
        get16(30) != report_crc()) return FRAME;
    if (chip_id() != 0x52) return CHIP;
    if (packet[3] == INFO) return OK;
    if (id != 1 && id != 2) return TARGET;
    if (!nonce) return ORDER;
    if (packet[3] == BEGIN) {
        if (count != 5) return POWER;
        if (target) return BUSY;
        if (id == version) return SAME;
        if (offset != image_length(id) || get16(28) != image_crc(id)) return CONTENT;
        token = nonce;
        target = id;
        received = 0;
        last_data = now;
        return OK;
    }
    if (target != id || nonce != token) return ORDER;
    if (packet[3] == CANCEL) {
        firmware_discard();
        return OK;
    }
    if (packet[3] == COMMIT) {
        result = install(now);
        firmware_discard();
        return result;
    }
    if (packet[3] != DATA || !count || count > 16 || offset != received ||
        count > image_length(id) - received) return ORDER;
    for (i = 0; i < count; ++i) {
        if (packet[12 + i] != image_byte(id, received + i)) {
            firmware_discard();
            return CONTENT;
        }
        pending[received + i] = packet[12 + i];
    }
    received += count;
    last_data = now;
    return OK;
}

void firmware_command(uint16_t now) {
    uint8_t result;
    written_words = 0;
    result = handle(now);
    packet[0] = 'U';
    packet[1] = 'R';
    packet[2] = 1;
    packet[3] |= 0x80;
    // Echo sequence at 4..5, report live status even after a rejected command.
    packet[6] = result;
    packet[7] = version;
    packet[8] = !active_base ? 0 : (active_base == SLOT_A ? 1 : 2);
    packet[9] = target;
    put16(10, received);
    put16(12, generation);
    put16(14, (uint16_t)beats);
    put16(16, (uint16_t)(beats >> 16));
    put16(18, period_ms);
    put16(20, version ? image_crc(version) : 0);
    packet[22] = written_words;
    packet[23] = chip_id();
    put16(24, version ? image_length(version) : 0);
    put16(26, CRC1);
    put16(28, CRC2);
    put16(30, report_crc());
}
