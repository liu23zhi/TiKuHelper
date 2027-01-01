// Two independent SDCC links. Boot0 owns only the system slot, Boot1 only TKHW and the name.
// No interrupts, no execution of user parameters and no raw memory commands.
#include "Storage.h"
#ifndef HOST_TEST
#include "Usb.h"
#define LOCAL
#else
#define LOCAL static
#endif
#ifdef BOOT0
#include "Digest.h"
#include "Approved.h"
#endif

LOCAL __xdata uint8_t uid[4];
static uint8_t pkt[32];
#ifndef HOST_TEST
static __xdata uint8_t wire[32];
#endif
static uint8_t role, state, version, current, object, next;
static uint16_t generation, transaction, token, length, received, timeout;
#define GET(i) ((uint16_t)(pkt[i] | ((uint16_t)pkt[(i)+1] << 8)))
#define PUT(i,n) do { pkt[i] = (uint8_t)(n); pkt[(i)+1] = (uint8_t)((n) >> 8); } while (0)
#define APP_RUN 1
#define TO_BOOT 2
#define RELOAD 3
static uint16_t crc;
static void feed(uint8_t b) {
    uint8_t i;
    crc ^= (uint16_t)b << 8;
    for (i = 8; i; --i)
        crc = (crc << 1) ^ ((crc & 0x8000u) ? 0x1021u : 0u);
}
static uint16_t checksum(void) {
    uint8_t i;
    crc = 0xffff;
    for (i = 0; i < 30; ++i) feed(pkt[i]);
    return crc;
}

// DataFlash 72..99 and 100..127. Only write the active fields; commit byte last.
// [0] commit, [1] layout, [2] phase, [3] release, [4..5] generation,
// [6..7] transfer ID, [8..9] CRC16. No writes on ordinary startup.
static uint8_t record[10];
#define rec_word(i) ((uint16_t)(record[i] | ((uint16_t)record[(i)+1] << 8)))
static void record_crc(void) {
    uint8_t i;
    crc = 0xffff;
    for (i = 1; i < 8; ++i) feed(record[i]);
}
static uint8_t load_record(uint8_t base) {
    uint8_t i;
    for (i = 0; i < 10; ++i) record[i] = data_read(base + i);
    record_crc();
    return record[0] == 0xa5 && record[1] == SYSTEM_BASE >> 6 &&
        record[2] >= PENDING && record[2] <= CONFIRMED && rec_word(8) == crc;
}
static uint8_t recorded;
static void select_record(void) {
    uint8_t a = load_record(RECORD0);
    uint16_t delta;
    current = state = recorded = 0;
    generation = transaction = 0;
    if (a) generation = rec_word(4);
    if (load_record(RECORD1)) {
        delta = rec_word(4) - generation;
        if (a && delta != 1u && delta != 0xffffu) return;
        if (!a || delta == 1u) current = RECORD1;
    } else if (!a) return;
    if (!current) {
        current = RECORD0;
        if (!load_record(current)) return;
    }
    state = record[2];
    recorded = record[3];
    generation = rec_word(4);
    transaction = rec_word(6);
}
static uint8_t journal(uint8_t phase) {
    uint8_t i, dest = current == RECORD0 ? RECORD1 : RECORD0;
    uint16_t g = generation + 1u;
    record[1] = SYSTEM_BASE >> 6;
    record[2] = phase;
    record[3] = 2;
    record[4] = (uint8_t)g;
    record[5] = g >> 8;
    record[6] = (uint8_t)token;
    record[7] = token >> 8;
    record_crc();
    record[8] = (uint8_t)crc;
    record[9] = crc >> 8;
    if (!current && !data_write(RECORD1, 0)) return 0;
    if (!data_write(dest, 0)) return 0;
    for (i = 1; i < 10; ++i)
        if (!data_write(dest + i, record[i])) return 0;
    if (!data_write(dest, 0xa5) || !load_record(dest)) return 0;
    select_record();
    return state == phase && generation == g && transaction == token;
}

#ifdef BOOT0
static uint16_t window;
static uint8_t approved(const __code uint8_t *pin) {
    uint8_t i;
    for (i = 0; i < 32; ++i)
        if (digest[i] != pin[i]) return 0;
    return 1;
}
static uint8_t installed(void) {
    if (word(SETTINGS - 2) != MARK) return 0;
    image_digest(ROM(SYSTEM_BASE), BODY_BYTES);
    for (uint8_t i = 0; i < 30; ++i)
        if (*ROM(TRAILER + i) != digest[i]) return 0;
    if (approved(approved_hash)) return 2;
    return approved(factory_hash);
}
static uint8_t launch_trial(void) {
    if (!journal(TRIED)) return FAILURE;
    next = APP_RUN;
    return OK;
}
#else
LOCAL __xdata uint8_t product[66];
static __xdata uint8_t staged_name[NAME_MAX];
static uint8_t name_size;
static uint16_t cfg_size, cfg_crc, expected, trial_time, beats;
static uint8_t divider;
static const __code uint8_t default_name[] = "ChaoXing-Plus-Tools";

static uint8_t name_ok(void) {
    uint8_t i, high = 0;
    if (name_size > NAME_MAX || (name_size & 1u)) return 0;
    for (i = 0; i < name_size; i += 2) {
        uint16_t c = staged_name[i] | ((uint16_t)staged_name[i + 1] << 8);
        if (c < 32 || (c >= 0x7f && c <= 0x9f) || c == 0x2028 || c == 0x2029) return 0;
        if ((i == 0 || i + 2 == name_size) &&
            (c == 32 || c == 160 || c == 0x1680 || (c >= 0x2000 && c <= 0x200a) ||
             c == 0x202f || c == 0x205f || c == 0x3000 || c == 0xfeff)) return 0;
        if (high != (c >= 0xdc00 && c <= 0xdfff)) return 0;
        high = c >= 0xd800 && c <= 0xdbff;
    }
    return !high;
}
static uint16_t name_crc(void) {
    uint8_t i;
    crc = 0xffff;
    for (i = 0; i < name_size; ++i) feed(staged_name[i]);
    return crc;
}
static void load_name(void) {
    uint8_t i;
    name_size = data_read(1);
    if (data_read(0) != 0x4e || name_size > NAME_MAX) name_size = 0;
    for (i = 0; i < name_size; ++i) staged_name[i] = data_read(8+i);
    if (!name_ok() || name_crc() != (data_read(2) | ((uint16_t)data_read(3)<<8))) name_size = 0;
    product[1] = 3;
    if (name_size) {
        product[0] = name_size + 2;
        for (i = 0; i < name_size; ++i) product[2+i] = staged_name[i];
    } else {
        product[0] = sizeof(default_name)*2;
        for (i = 0; i < sizeof(default_name)-1; ++i) {
            product[2+i*2] = default_name[i];
            product[3+i*2] = 0;
        }
    }
}
static uint8_t store_name(void) {
    uint8_t i, old = name_size;
    name_size = (uint8_t)length;
    if (!name_ok() || name_crc() != expected) {
        name_size = old;
        return CONTENT;
    }
    name_size = old;
    if (!data_write(0,0)) return FAILURE;
    for (i = 0; i < length; ++i) if (!data_write(8+i,staged_name[i])) return FAILURE;
    if (!data_write(1,(uint8_t)length) || !data_write(2,(uint8_t)expected) ||
        !data_write(3,expected>>8) || !data_write(0,0x4e)) return FAILURE;
    next = RELOAD;
    return OK;
}
static uint16_t config_crc(uint16_t count) {
    uint16_t i;
    crc = 0xffff;
    for (i=0; i<count; ++i) feed(*ROM(SETTINGS+16+i));
    return crc;
}
static void load_config(void) {
    cfg_size = word(SETTINGS+6);
    cfg_crc = word(SETTINGS+8);
    if (word(SETTINGS) != 0x4b54 || word(SETTINGS+2) != 0x5748 ||
        word(SETTINGS+4) != 2 || word(SETTINGS+14) != MARK ||
        cfg_size > CONFIG_MAX || config_crc(cfg_size) != cfg_crc) cfg_size = 0xffff;
}
static uint8_t store_config(void) {
    if (config_crc(length) != expected) return CONTENT;
    if (!code_write(SETTINGS,0x4b54) || !code_write(SETTINGS+2,0x5748) ||
        !code_write(SETTINGS+4,2) || !code_write(SETTINGS+6,length) ||
        !code_write(SETTINGS+8,expected) || !code_write(SETTINGS+14,MARK)) return FAILURE;
    load_config();
    return cfg_size == length ? OK : FAILURE;
}
#endif

static void start(uint8_t force) {
    uint8_t i;
    object = next = token = received = 0;
    for (i = 0; i < 4; ++i) uid[i] = *ROM(0x3ffc+i);
    select_record();
#ifdef BOOT0
    role = RECOVERY;
    version = installed();
    if (!version || recorded != version) state = 0;
    window = !force && state == CONFIRMED ? WINDOW : 0;
#else
    version = RELEASE;
    role = state == CONFIRMED && recorded == version ? NORMAL : TRIAL;
    trial_time = TRIAL_LIMIT;
    beats = divider = 0;
    load_name();
    load_config();
    (void)force;
#endif
}
static void tick(void) {
    if (object && !--timeout) object = 0;
#ifdef BOOT0
    if (window && !--window) next = APP_RUN;
#else
    if (role == TRIAL) {
        if (!--trial_time) next = TO_BOOT;
    } else if (cfg_size != 0xffff && ++divider >= (RELEASE == 1 ? 100 : 25)) {
        ++beats;
        divider = 0;
    }
#endif
}
static void info(void) {
    uint8_t i;
    PUT(8,generation);
    PUT(10,transaction);
    for (i=0; i<4; ++i) pkt[12+i] = uid[i];
    PUT(16,SYSTEM_BASE);
    PUT(18,BODY_BYTES);
    pkt[20] = state;
    pkt[21] = version;
    pkt[22] = object;
    if (version) pkt[22] |= (*ROM(TRAILER-3) << 4) | (*ROM(TRAILER-2) << 2);
    pkt[23] = BOARD;
#ifdef BOOT0
    PUT(24,window);
    for (i=0; i<4; ++i) pkt[26+i] = approved_hash[i];
#else
    PUT(24,cfg_size);
    PUT(26,cfg_crc);
    PUT(28,beats);
    pkt[7] |= name_size << 1;
#endif
}

// Reports have no report ID. Bytes 0..5 carry the protocol, operation and sequence,
// 6..11 the object, count, offset and transaction, 12..27 the data, 28..29
// the object CRC. All 30 bytes are covered by the frame CRC.
static uint8_t handle(void) {
    uint8_t op = pkt[3], obj = pkt[6], n = pkt[7], i;
    uint16_t pos = GET(8), tx = GET(10);
    if (pkt[0] != 'T' || pkt[1] != 'K' || pkt[2] != PROTOCOL || GET(30) != checksum()) return FRAME;
    if (CHIP_ID != BOARD) return TARGET;
    if (op == INFO) return OK;
    if (!tx) return ORDER;
    if (op != DATA) {
        for (i = 0; i < 4; ++i) if (pkt[12+i] != uid[i]) return TARGET;
    }
#ifdef BOOT0
    if (op == HOLD) { window = 0; return OK; }
    if (window) return ORDER;
    if (op == START) {
        if (state != CONFIRMED) return INVALID;
        next = APP_RUN;
        return OK;
    }
    if (op == TRY_IMAGE || op == BEGIN) {
        if (n != 5) return POWER;
        if (obj != SYSTEM || pos != BODY_BYTES) return TARGET;
        for (i = 0; i < 12; ++i) if (pkt[16+i] != approved_hash[i]) return CONTENT;
        if (object || tx == transaction) return ORDER;
        token = tx;
        if (op == TRY_IMAGE) {
            if (version != 2) return INVALID;
            if (state == CONFIRMED) return SAME;
            return launch_trial();
        }
        if (version == 2) return SAME;
        if (!journal(PENDING) || !code_write(SETTINGS-2,0)) return FAILURE;
        version = 0;
        length = BODY_BYTES;
    } else
#else
    if (op == ENTER && !object) { next = TO_BOOT; return OK; }
    if (op == CONFIRM && role == TRIAL && state == TRIED) {
        if (obj != SYSTEM || tx != transaction || recorded != version || n != 5) return ORDER;
        token = tx;
        if (!journal(CONFIRMED)) return FAILURE;
        role = NORMAL;
        return OK;
    }
    if (op == READ) {
        uint16_t size = obj == CONFIG ? cfg_size : name_size;
        if ((obj != NAME && obj != CONFIG) || size == 0xffff || n > 16 || pos > size || n > size-pos) return TARGET;
        for (i = 0; i < n; ++i)
            pkt[12+i] = obj == CONFIG ? *ROM(SETTINGS+16+pos+i) : product[2+pos+i];
        return OK;
    }
    if (role != NORMAL) return INVALID;
    if (op == BEGIN) {
        if (n != 5) return POWER;
        if (object || tx == token) return ORDER;
        if ((obj != NAME && obj != CONFIG) || pos > CONFIG_MAX || (obj == NAME && (pos > NAME_MAX || (pos & 1)))) return TARGET;
        if (obj == CONFIG) {
            if (!code_write(SETTINGS+14,0)) return FAILURE;
            cfg_size = 0xffff;
        }
        token = tx;
        expected = GET(28);
        length = pos;
    } else
#endif
    {
        if (!object || obj != object || tx != token) return ORDER;
        if (op == CANCEL) { object = 0; return OK; }
        if (op == DATA) {
            if (!n || n > 16 || pos != received || n > length-received || ((n & 1) && n != length-received)) return ORDER;
            for (i = 0; i < n; i+=2) {
                uint16_t value = pkt[12+i] | ((uint16_t)(i+1<n ? pkt[13+i] : 0xff) << 8);
#ifdef BOOT0
                if (!code_write(SYSTEM_BASE + pos+i, value)) return FAILURE;
#else
                if (obj == CONFIG) {
                    if (!code_write(SETTINGS+16+pos+i, value)) return FAILURE;
                } else {
                    staged_name[pos+i] = (uint8_t)value;
                    staged_name[pos+i+1] = value >> 8;
                }
#endif
            }
            received += n;
            timeout = 1000;
            return OK;
        }
        if (op != COMMIT || received != length) return ORDER;
        object = 0;
#ifdef BOOT0
        image_digest(ROM(SYSTEM_BASE), BODY_BYTES);
        if (!approved(approved_hash)) return CONTENT;
        for (i = 0; i < 30; i += 2) {
            if (!code_write(TRAILER+i, approved_hash[i] | ((uint16_t)approved_hash[i+1]<<8))) return FAILURE;
        }
        if (!code_write(SETTINGS-2, MARK)) return FAILURE;
        version = 2;
        return launch_trial();
#else
        return obj == NAME ? store_name() : store_config();
#endif
    }
    object = obj;
    received = 0;
    timeout = 1000;
    return OK;
}
static void command(void) {
    uint8_t result = handle();
    pkt[3] |= 0x80;
    pkt[6] = result;
    pkt[7] = role;
    if (pkt[3] == (INFO|0x80)) info();
    else if (pkt[3] != (READ|0x80)) PUT(8,received);
    checksum();
    PUT(30,crc);
}

#ifndef HOST_TEST
#ifdef BOOT0
static __bit ready;
void digest_poll(void) {
    WDOG_COUNT = 0;
    if (ready) usb_poll();
}
#endif
static void transfer(void) {
    uint8_t i;
    EA = IE_USB = 0;
    USB_CTRL = UDEV_CTRL = 0;
    // Allow the host to observe a real detach before either firmware enumerates.
    for (i = 12; i; --i) {
        TF2 = 0;
        while (!TF2) {}
    }
    TR2 = 0;
    WDOG_COUNT = 0;
#ifdef BOOT0
    ((void (*)(void))SYSTEM_BASE)();
#else
    RESET_KEEP = next == TO_BOOT ? 0x51 : 0;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG |= bSW_RESET;
#endif
    for (;;) {}
}

void main(void) {
    uint8_t pending = 0, wait = 0, j;
    EA = 0;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    CLOCK_CFG = bOSC_EN_INT | 6;
    SAFE_MOD = 0;
    WDOG_COUNT = 0;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG |= bWDOG_EN;
    SAFE_MOD = 0;
    T2MOD = 0;
    T2CON = 0;
    RCAP2 = T2COUNT = 0xb1e0;
    TR2 = 1;
    start(RESET_KEEP == 0x51 || (PCON & MASK_RST_FLAG) == RST_FLAG_WDOG);
    RESET_KEEP = 0;
    usb_init();
#ifdef BOOT0
    ready = 1;
#endif
    for (;;) {
        WDOG_COUNT = 0;
        usb_poll();
        if (usb_reset()) {
            object = pending = 0;
#ifdef BOOT0
            if (next && state == TRIED) next = wait = 0;
#endif
        }
        if (TF2) {
            TF2 = 0;
            tick();
            if (next && ++wait == 15) transfer();
        }
        if (!next && !pending && usb_receive(wire)) {
            for (j=0; j<32; ++j) pkt[j] = wire[j];
            command();
            for (j=0; j<32; ++j) wire[j] = pkt[j];
            pending = 1;
        }
        if (pending && usb_send(wire)) pending = 0;
        if (next && !pending && usb_idle()) transfer();
    }
}
#endif
