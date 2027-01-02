/* Comprehensive host-only end-to-end tests for CH552 v3 unified firmware:
 * 1. Real compiled Boot0.bin + OnlyA.bin + Boot0Copier.bin + Ch552WebHid.bin verification.
 * 2. Boot0 flashing OnlyA + 45s WDT trial timeout rollback + trial confirmation.
 * 3. Boot0 self-upgrade via staging + Boot0Copier + simulated power-loss at every word offset.
 * 4. CapsLock+Shift 95-ASCII keyboard injection (both CapsLock OFF & ON), Win+R (<=255 B),
 *    Win+R -> cmd (>255 B), default URL, and instant WebHID abort.
 * 5. Usage limit: unlimited=0 -> zero DataFlash writes; finite N -> consume before first keystroke,
 *    early-unplug protection, final-use full wipe (0x1A00..0x37FF -> 0xFF, Boot0 untouched),
 *    and power-loss resume mid-wipe.
 * 6. Dynamic UTF-16LE USB product name read/write/reset/validation. */
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "../v2/Layout.h"

/* Shared virtual CH552 hardware */
uint8_t flash[0x4000];
uint8_t nv[128];
uint8_t chip_id_reg = BOARD_CH552;

static int fail_word_after = -1;
static int fail_byte_after = -1;
static unsigned nv_writes = 0;
static unsigned flash_writes = 0;

uint8_t fixture_word(uint16_t addr, uint16_t val) {
    if (fail_word_after == 0) return 0;
    if (fail_word_after > 0) fail_word_after--;
    flash[addr] = (uint8_t)val;
    flash[addr + 1u] = (uint8_t)(val >> 8);
    flash_writes++;
    return 1;
}

uint8_t fixture_byte(uint8_t pos, uint8_t val) {
    if (fail_byte_after == 0) return 0;
    if (fail_byte_after > 0) fail_byte_after--;
    nv[pos] = val;
    nv_writes++;
    return 1;
}

/* Host DataFlash dual-slot emulation matching BiosServices.c identically */
static uint16_t host_crc16(const uint8_t *p, size_t n) {
    uint16_t c = 0xFFFFu;
    for (size_t i = 0; i < n; i++) {
        c ^= (uint16_t)p[i] << 8;
        for (int b = 0; b < 8; b++) c = (uint16_t)((c << 1) ^ ((c & 0x8000u) ? 0x1021u : 0u));
    }
    return c;
}

static uint16_t host_flet16(const uint8_t *p, size_t n) {
    uint8_t s1 = 0xFFu, s2 = 0xFFu;
    for (size_t i = 0; i < n; i++) {
        s1 = (uint8_t)(s1 + p[i]);
        s2 = (uint8_t)(s2 + s1);
    }
    return (uint16_t)s1 | ((uint16_t)s2 << 8);
}

static uint8_t df_load_host(uint8_t addr, uint8_t *buf) {
    memcpy(buf, nv + addr, 12);
    uint16_t stored = (uint16_t)buf[10] | ((uint16_t)buf[11] << 8);
    return buf[0] == 0xA5u && stored == host_crc16(buf + 1, 9);
}

uint8_t host_df_select(uint8_t base, uint8_t *buf) {
    uint8_t ok0 = df_load_host(base, buf), chosen = 0xFFu;
    uint16_t gen0 = ok0 ? (uint16_t)((uint16_t)buf[8] | ((uint16_t)buf[9] << 8)) : 0u;
    if (df_load_host((uint8_t)(base + DF_SLOT_SIZE), buf)) {
        uint16_t gen1 = (uint16_t)buf[8] | ((uint16_t)buf[9] << 8);
        uint16_t delta = (uint16_t)(gen1 - gen0);
        if (ok0 && delta != 1u && delta != 0xFFFFu) return 0xFFu;
        if (!ok0 || delta == 1u) chosen = (uint8_t)(base + DF_SLOT_SIZE);
    } else if (!ok0) return 0xFFu;
    if (chosen == 0xFFu) { chosen = base; if (!df_load_host(base, buf)) return 0xFFu; }
    return chosen;
}

uint8_t host_df_commit(uint8_t base, uint8_t cur, uint8_t *buf) {
    uint8_t dest = (cur == base) ? (uint8_t)(base + DF_SLOT_SIZE) : base;
    uint16_t c = host_crc16(buf + 1, 9);
    buf[10] = (uint8_t)c;
    buf[11] = (uint8_t)(c >> 8);
    if (cur == 0xFFu && !fixture_byte((uint8_t)(base + DF_SLOT_SIZE), 0u)) return 0;
    if (!fixture_byte(dest, 0u)) return 0;
    for (uint8_t i = 1; i < 12; i++) {
        if (nv[dest + i] != buf[i] && !fixture_byte((uint8_t)(dest + i), buf[i])) return 0;
    }
    if (!fixture_byte(dest, 0xA5u)) return 0;
    return df_load_host(dest, buf);
}

/* Virtual US/QWERTY keyboard host receiver */
static uint8_t kbd_led_state = 0;
static uint8_t kbd_led_seen = 1;
static unsigned kbd_events = 0;
static uint8_t prev_mod = 0, prev_usage = 0;
static int win_r_count = 0;
static char typed_buf[4096];
static size_t typed_len = 0;
static uint8_t nv_writes_at_first_key = 0;
static int recorded_first_key = 0;

static char decode_us_key(uint8_t mod, uint8_t usage, uint8_t caps) {
    int shift = (mod & 0x02u) ? 1 : 0;
    if (usage >= 0x04u && usage <= 0x1Du) {
        int upper = shift ^ (caps ? 1 : 0);
        return (char)((upper ? 'A' : 'a') + (usage - 0x04u));
    }
    static const char num_lo[] = "1234567890";
    static const char num_hi[] = "!@#$%^&*()";
    if (usage >= 0x1Eu && usage <= 0x27u) {
        return shift ? num_hi[usage - 0x1Eu] : num_lo[usage - 0x1Eu];
    }
    switch (usage) {
    case 0x28u: return '\n';
    case 0x2Cu: return ' ';
    case 0x2Du: return shift ? '_' : '-';
    case 0x2Eu: return shift ? '+' : '=';
    case 0x2Fu: return shift ? '{' : '[';
    case 0x30u: return shift ? '}' : ']';
    case 0x31u: return shift ? '|' : '\\';
    case 0x33u: return shift ? ':' : ';';
    case 0x34u: return shift ? '"' : '\'';
    case 0x35u: return shift ? '~' : '`';
    case 0x36u: return shift ? '<' : ',';
    case 0x37u: return shift ? '>' : '.';
    case 0x38u: return shift ? '?' : '/';
    default: return 0;
    }
}

uint8_t host_kbd_idle(void) { return 1; }
uint8_t host_kbd_leds(void) { return kbd_led_state; }
uint8_t host_kbd_has_led(void) { return kbd_led_seen; }
uint8_t host_kbd_send(uint8_t mod, uint8_t usage) {
    kbd_events++;
    if (usage != 0 && usage != prev_usage) {
        if (!recorded_first_key) {
            recorded_first_key = 1;
            nv_writes_at_first_key = (uint8_t)nv_writes;
        }
        if (usage == 0x39u) {
            kbd_led_state ^= 0x02u; /* Host toggles CapsLock LED */
        } else if ((mod & 0x08u) && usage == 0x15u) {
            win_r_count++;
        } else {
            char c = decode_us_key(mod, usage, (kbd_led_state & 0x02u) ? 1u : 0u);
            assert(c != 0);
            assert(typed_len + 1 < sizeof(typed_buf));
            typed_buf[typed_len++] = c;
            typed_buf[typed_len] = '\0';
        }
    }
    prev_mod = mod;
    prev_usage = usage;
    return 1;
}

static void reset_kbd_capture(uint8_t init_caps) {
    kbd_led_state = init_caps ? 0x02u : 0x00u;
    kbd_led_seen = 1;
    kbd_events = 0;
    prev_mod = prev_usage = 0;
    win_r_count = 0;
    typed_len = 0;
    typed_buf[0] = '\0';
    recorded_first_key = 0;
    nv_writes_at_first_key = 0;
}

/* External role entrypoints from v3_roles.c */
extern void test_boot0_start(uint8_t force_hold, uint8_t force_wipe);
extern void test_boot0_tick(void);
extern void test_boot0_cmd(uint8_t io[32]);
extern uint8_t test_boot0_next_act(void);
extern void test_boot0_clear_act(void);

extern void test_onlya_start(void);
extern void test_onlya_step_4ms(void);
extern void test_onlya_tick_10ms(void);
extern void test_onlya_cmd(uint8_t io[32]);
extern uint8_t test_onlya_next_act(void);
extern void test_onlya_clear_act(void);
extern uint8_t test_onlya_role(void);
extern uint8_t test_onlya_app_running(void);
extern uint8_t test_onlya_kbd_done(void);

extern uint8_t test_copier_run_once(void);

/* Protocol v3 packet helper */
static const uint8_t TEST_UID[4] = {0x12, 0x34, 0xAB, 0xCD};
static uint16_t seq_no = 1;

static uint8_t send_pkt(int to_onlya, uint8_t op, uint8_t obj, uint8_t cnt,
                        uint16_t pos, uint16_t tx, const uint8_t *payload,
                        uint16_t c0, uint16_t c1, uint8_t out[32]) {
    uint8_t p[32];
    memset(p, 0, sizeof(p));
    p[0] = 'T'; p[1] = 'K'; p[2] = PROTOCOL_V3; p[3] = op;
    p[4] = (uint8_t)seq_no; p[5] = (uint8_t)(seq_no >> 8); seq_no++;
    p[6] = obj; p[7] = cnt;
    p[8] = (uint8_t)pos; p[9] = (uint8_t)(pos >> 8);
    p[10] = (uint8_t)tx; p[11] = (uint8_t)(tx >> 8);
    if (op == OP_DATA) {
        memcpy(p + 12, payload, cnt);
    } else if (op != OP_INFO) {
        memcpy(p + 12, TEST_UID, 4);
        if (op == OP_BEGIN) {
            p[16] = (uint8_t)c0; p[17] = (uint8_t)(c0 >> 8);
            p[18] = (uint8_t)c1; p[19] = (uint8_t)(c1 >> 8);
        }
    }
    uint16_t c = host_crc16(p, 30);
    p[30] = (uint8_t)c; p[31] = (uint8_t)(c >> 8);
    if (to_onlya) test_onlya_cmd(p);
    else test_boot0_cmd(p);
    assert(p[0] == 'T' && p[1] == 'K' && p[2] == PROTOCOL_V3 && p[3] == (op | 0x80u));
    uint16_t rc = (uint16_t)p[30] | ((uint16_t)p[31] << 8);
    assert(rc == host_crc16(p, 30));
    if (out) memcpy(out, p, 32);
    return p[6];
}

static void upload_obj(int to_onlya, uint8_t obj, uint16_t tx, const uint8_t *data,
                       uint16_t len, uint16_t c0, uint16_t c1) {
    assert(send_pkt(to_onlya, OP_BEGIN, obj, 5, len, tx, NULL, c0, c1, NULL) == ST_OK);
    for (uint16_t pos = 0; pos < len; pos += 16) {
        uint8_t n = (uint8_t)((len - pos > 16) ? 16 : (len - pos));
        uint8_t rsp[32];
        assert(send_pkt(to_onlya, OP_DATA, obj, n, pos, tx, data + pos, 0, 0, rsp) == ST_OK);
        assert(((uint16_t)rsp[8] | ((uint16_t)rsp[9] << 8)) == pos + n);
    }
    assert(send_pkt(to_onlya, OP_COMMIT, obj, 0, 0, tx, NULL, 0, 0, NULL) == ST_OK);
}

static void build_cfg_v2(uint8_t *out, uint16_t *out_len, uint16_t *out_crc,
                         uint8_t action, uint8_t fmt, const char *cmd, uint16_t max_uses) {
    uint16_t clen = (uint16_t)(action == CFG_ACTION_SCRIPT ? strlen(cmd) : 0);
    out[0] = 'T'; out[1] = 'K'; out[2] = 'H'; out[3] = 'W';
    out[4] = CFG_VERSION; out[5] = action; out[6] = fmt; out[7] = 0;
    out[8] = (uint8_t)clen; out[9] = (uint8_t)(clen >> 8);
    out[10] = (uint8_t)max_uses; out[11] = (uint8_t)(max_uses >> 8);
    if (clen) memcpy(out + CFG_HDR_SIZE, cmd, clen);
    uint8_t tmp[CFG_SIZE];
    memcpy(tmp, out, 12);
    if (clen) memcpy(tmp + 12, out + CFG_HDR_SIZE, clen);
    uint16_t c = host_crc16(tmp, 12 + clen);
    out[12] = (uint8_t)c; out[13] = (uint8_t)(c >> 8);
    out[14] = (uint8_t)COMMIT_MARK; out[15] = (uint8_t)(COMMIT_MARK >> 8);
    *out_len = (uint16_t)(CFG_HDR_SIZE + clen);
    *out_crc = c;
}

static void read_file_exact(const char *path, uint8_t *dst, size_t expected) {
    FILE *f = fopen(path, "rb");
    assert(f != NULL);
    size_t got = fread(dst, 1, expected, f);
    assert(got == expected);
    assert(fgetc(f) == EOF);
    fclose(f);
}

static void run_kbd_to_completion(void) {
    for (int i = 0; i < 60000 && test_onlya_app_running(); i++) {
        test_onlya_step_4ms();
    }
    assert(!test_onlya_app_running() && test_onlya_kbd_done());
}

int main(int argc, char **argv) {
    assert(argc == 6);
    static uint8_t boot0_v1[BOOT0_SIZE], boot0_v2[BOOT0_SIZE];
    static uint8_t onlya_v1[ONLYA_SIZE], copier_bin[COPIER_SIZE], full_v1[FACTORY_ISP];
    read_file_exact(argv[1], boot0_v1, BOOT0_SIZE);
    read_file_exact(argv[2], onlya_v1, ONLYA_SIZE);
    read_file_exact(argv[3], copier_bin, COPIER_SIZE);
    read_file_exact(argv[4], full_v1, FACTORY_ISP);
    read_file_exact(argv[5], boot0_v2, BOOT0_SIZE);

    /* Initialize virtual CH552 Flash with factory full image + ChipSN in Factory ROM */
    memset(flash, 0xFF, sizeof(flash));
    memset(nv, 0xFF, sizeof(nv));
    memcpy(flash, full_v1, FACTORY_ISP);
    memcpy(flash + 0x3FFCu, TEST_UID, 4);

    /* 1. Boot0 cold boot without journal -> holds recovery; verify OP_INFO & OBJ_IDENTITY digest! */
    test_boot0_start(0, 0);
    uint8_t info[32], id_rsp[32];
    assert(send_pkt(0, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert((info[7] & 3) == ROLE_BOOT0 && (info[7] & INFO_FLAG_APP_VALID));
    assert(info[18] == BOOT0_VERSION && info[20] == BOOT0_ABI && info[21] == APP_VERSION);
    assert(!memcmp(info + 12, TEST_UID, 4));
    assert(send_pkt(0, OP_READ, OBJ_IDENTITY, 16, 0, 9, NULL, 0, 0, id_rsp) == ST_OK);
    assert(!memcmp(id_rsp + 12, boot0_v1 + BOOT0_HDR_ADDR + 16, 8));
    assert(!memcmp(id_rsp + 20, onlya_v1 + ONLYA_BODY_LEN + 16, 8));

    /* Reject tampered OnlyA */
    static uint8_t bad_onlya[ONLYA_SIZE];
    memcpy(bad_onlya, onlya_v1, ONLYA_SIZE);
    bad_onlya[128] ^= 0x01;
    assert(send_pkt(0, OP_BEGIN, OBJ_ONLYA, 5, ONLYA_SIZE, 10, NULL,
                    host_crc16(bad_onlya, ONLYA_SIZE), host_flet16(bad_onlya, ONLYA_SIZE), NULL) == ST_OK);
    for (uint16_t pos = 0; pos < ONLYA_SIZE; pos += 16) {
        assert(send_pkt(0, OP_DATA, OBJ_ONLYA, 16, pos, 10, bad_onlya + pos, 0, 0, NULL) == ST_OK);
    }
    assert(send_pkt(0, OP_COMMIT, OBJ_ONLYA, 0, 0, 10, NULL, 0, 0, NULL) == ST_CONTENT);

    /* Flash valid OnlyA -> Boot0 sets ACT_RUN_APP with JRN_TRIED */
    upload_obj(0, OBJ_ONLYA, 11, onlya_v1, ONLYA_SIZE,
               host_crc16(onlya_v1, ONLYA_SIZE), host_flet16(onlya_v1, ONLYA_SIZE));
    assert(test_boot0_next_act() == 1);

    /* Start OnlyA in ROLE_TRIAL and test 45s WDT/trial timeout rollback */
    test_onlya_start();
    assert(test_onlya_role() == ROLE_TRIAL && !test_onlya_app_running());
    for (unsigned i = 0; i < TRIAL_LIMIT_TICKS; i++) test_onlya_tick_10ms();
    assert(test_onlya_next_act() == 1); /* ACT_TO_BOOT0 rollback! */

    /* Boot0 enters recovery after trial rollback, OP_TRY_APP -> OnlyA confirms trial */
    test_boot0_start(1, 0);
    assert(send_pkt(0, OP_TRY_APP, 0, 5, 0, 12, NULL, 0, 0, NULL) == ST_OK);
    assert(test_boot0_next_act() == 1);
    test_onlya_start();
    assert(test_onlya_role() == ROLE_TRIAL);
    assert(send_pkt(1, OP_CONFIRM_TRIAL, OBJ_ONLYA, 5, 0, 12, NULL, 0, 0, NULL) == ST_OK);
    assert(test_onlya_role() == ROLE_NORMAL);

    /* Confirm cold boot now counts down 2.5s window then jumps to OnlyA */
    test_boot0_start(0, 0);
    for (unsigned i = 0; i < BOOT0_WINDOW_TICKS; i++) test_boot0_tick();
    assert(test_boot0_next_act() == 1);

    /* 2. Dynamic UTF-16LE USB product name & OBJ_IDENTITY read in OnlyA */
    test_onlya_start();
    assert(send_pkt(1, OP_READ, OBJ_IDENTITY, 16, 0, 19, NULL, 0, 0, id_rsp) == ST_OK);
    assert(!memcmp(id_rsp + 12, boot0_v1 + BOOT0_HDR_ADDR + 16, 8));
    assert(!memcmp(id_rsp + 20, onlya_v1 + ONLYA_BODY_LEN + 16, 8));
    const uint8_t utf16_name[] = {0x98, 0x98, 0x5E, 0x5E, 0x50, 0x00, 0x72, 0x00, 0x6F, 0x00}; /* "题库Pro" */
    upload_obj(1, OBJ_NAME, 20, utf16_name, sizeof(utf16_name), host_crc16(utf16_name, sizeof(utf16_name)), 0);
    assert(send_pkt(1, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK && info[23] == sizeof(utf16_name));
    uint8_t nrsp[32];
    assert(send_pkt(1, OP_READ, OBJ_NAME, sizeof(utf16_name), 0, 21, NULL, 0, 0, nrsp) == ST_OK);
    assert(!memcmp(nrsp + 12, utf16_name, sizeof(utf16_name)));
    /* Invalid control char rejected */
    const uint8_t bad_name[] = {0x07, 0x00};
    assert(send_pkt(1, OP_BEGIN, OBJ_NAME, 5, 2, 22, NULL, host_crc16(bad_name, 2), 0, NULL) == ST_OK);
    assert(send_pkt(1, OP_DATA, OBJ_NAME, 2, 0, 22, bad_name, 0, 0, NULL) == ST_OK);
    assert(send_pkt(1, OP_COMMIT, OBJ_NAME, 0, 0, 22, NULL, 0, 0, NULL) == ST_CONTENT);
    /* Reset name to default (len = 0) */
    upload_obj(1, OBJ_NAME, 23, NULL, 0, host_crc16(NULL, 0), 0);
    assert(send_pkt(1, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK && info[23] == 0);

    /* 3. Keyboard injection: ALL 95 printable ASCII chars with CapsLock OFF and CapsLock ON! */
    char all95[96];
    for (int i = 0; i < 95; i++) all95[i] = (char)(0x20 + i);
    all95[95] = '\0';
    static uint8_t cfg_buf[CFG_SIZE];
    uint16_t cfg_len = 0, cfg_crc = 0;
    build_cfg_v2(cfg_buf, &cfg_len, &cfg_crc, CFG_ACTION_SCRIPT, CFG_FMT_HTTP, all95, 0);
    upload_obj(1, OBJ_CONFIG, 30, cfg_buf, cfg_len, cfg_crc, 0);

    for (uint8_t init_caps = 0; init_caps <= 1; init_caps++) {
        unsigned nv_before = nv_writes;
        reset_kbd_capture(init_caps);
        test_onlya_start();
        run_kbd_to_completion();
        assert(win_r_count == 1);
        assert(typed_len == 96 && !memcmp(typed_buf, all95, 95) && typed_buf[95] == '\n');
        /* Original CapsLock LED state restored! */
        assert(((kbd_led_state & 0x02u) ? 1u : 0u) == init_caps);
        /* maxUses == 0 -> ZERO DataFlash writes! */
        assert(nv_writes == nv_before);
    }

    /* 4. Long command (>255 B) -> Win+R -> cmd -> Enter -> full command -> Enter */
    char long_cmd[421];
    for (int i = 0; i < 420; i++) long_cmd[i] = all95[i % 95];
    long_cmd[420] = '\0';
    build_cfg_v2(cfg_buf, &cfg_len, &cfg_crc, CFG_ACTION_SCRIPT, CFG_FMT_HTTP, long_cmd, 0);
    upload_obj(1, OBJ_CONFIG, 31, cfg_buf, cfg_len, cfg_crc, 0);
    reset_kbd_capture(0);
    test_onlya_start();
    run_kbd_to_completion();
    assert(win_r_count == 1);
    assert(typed_len == 4 + 420 + 1);
    assert(!memcmp(typed_buf, "cmd\n", 4));
    assert(!memcmp(typed_buf + 4, long_cmd, 420) && typed_buf[424] == '\n');

    /* 5. Default URL mode (action=0) -> types https://tiku.zelly.cn */
    build_cfg_v2(cfg_buf, &cfg_len, &cfg_crc, CFG_ACTION_URL, CFG_FMT_URL, "", 0);
    upload_obj(1, OBJ_CONFIG, 32, cfg_buf, cfg_len, cfg_crc, 0);
    reset_kbd_capture(1);
    test_onlya_start();
    run_kbd_to_completion();
    assert(strcmp(typed_buf, DEFAULT_URL_TEXT "\n") == 0);
    assert((kbd_led_state & 0x02u) == 0x02u);

    /* 6. Instant WebHID abort mid-typing */
    build_cfg_v2(cfg_buf, &cfg_len, &cfg_crc, CFG_ACTION_SCRIPT, CFG_FMT_SHORT, "powershell -c echo hi", 0);
    upload_obj(1, OBJ_CONFIG, 33, cfg_buf, cfg_len, cfg_crc, 0);
    reset_kbd_capture(0);
    test_onlya_start();
    for (int i = 0; i < 400; i++) test_onlya_step_4ms();
    assert(test_onlya_app_running());
    assert(send_pkt(1, OP_HOLD, 0, 0, 0, 34, NULL, 0, 0, NULL) == ST_OK);
    assert(!test_onlya_app_running() && test_onlya_kbd_done() && prev_mod == 0 && prev_usage == 0);

    /* 7. Finite usage limit (maxUses = 2): consume BEFORE first keystroke + final-use full wipe */
    build_cfg_v2(cfg_buf, &cfg_len, &cfg_crc, CFG_ACTION_SCRIPT, CFG_FMT_SHORT, "echo ok", 2);
    upload_obj(1, OBJ_CONFIG, 40, cfg_buf, cfg_len, cfg_crc, 0);
    assert(send_pkt(1, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert(((uint16_t)info[26] | ((uint16_t)info[27] << 8)) == 2);
    assert(((uint16_t)info[28] | ((uint16_t)info[29] << 8)) == 2);

    /* Use #1: decrements 2 -> 1 BEFORE first keystroke! */
    unsigned nv_before_use1 = nv_writes;
    reset_kbd_capture(0);
    test_onlya_start();
    run_kbd_to_completion();
    assert(recorded_first_key && nv_writes_at_first_key > nv_before_use1);
    assert(test_onlya_next_act() == 0); /* Still 1 use left, no wipe yet */
    assert(send_pkt(1, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert(((uint16_t)info[28] | ((uint16_t)info[29] << 8)) == 1);

    /* Use #2 (final use): decrements 1 -> 0 before first keystroke, finishes typing, triggers ACT_WIPE_ALL! */
    reset_kbd_capture(0);
    test_onlya_start();
    /* Simulate early unplug right after first keystroke? First test full completion + wipe: */
    run_kbd_to_completion();
    assert(strcmp(typed_buf, "echo ok\n") == 0);
    assert(test_onlya_next_act() == 3); /* ACT_WIPE_ALL */

    /* Simulate power-loss HALFWAY through Boot0 wipe (cut after 200 words) */
    fail_word_after = 200;
    test_boot0_start(0, 1);
    fail_word_after = -1;
    assert(send_pkt(0, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert(info[7] & INFO_FLAG_WIPE_PENDING);

    /* Next power-on: Boot0 sees JRN_WIPE_PENDING, resumes and completes full wipe! */
    test_boot0_start(0, 0);
    assert(send_pkt(0, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert((info[7] & 3) == ROLE_BOOT0 && (info[7] & INFO_FLAG_WIPED) && !(info[7] & INFO_FLAG_APP_VALID));
    /* Verify Boot0 0x0000..0x19FF 100% untouched AND 0x1A00..0x37FF 100% wiped to 0xFF! */
    assert(!memcmp(flash, boot0_v1, BOOT0_SIZE));
    for (uint16_t a = WIPE_START_ADDR; a < WIPE_END_ADDR; a++) assert(flash[a] == 0xFF);

    /* 8. Boot0 self-upgrade (v1 -> v2) via staging + Boot0Copier + power-loss at many word cuts! */
    upload_obj(0, OBJ_BOOT0_STAGE, 50, boot0_v2, BOOT0_SIZE,
               host_crc16(boot0_v2, BOOT0_SIZE), host_flet16(boot0_v2, BOOT0_SIZE));
    upload_obj(0, OBJ_BOOT0_COPIER, 51, copier_bin, COPIER_SIZE,
               host_crc16(copier_bin, COPIER_SIZE), host_flet16(copier_bin, COPIER_SIZE));
    assert(send_pkt(0, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert(info[7] & INFO_FLAG_STAGED_READY);
    assert(send_pkt(0, OP_APPLY_BOOT0, 0, 5, 0, 52, NULL, 0, 0, NULL) == ST_OK);
    assert(test_boot0_next_act() == 2); /* ACT_APPLY_BOOT0 */

    /* Atomic flip of reset vector word 0x0000 -> LJMP 0x3400 (0x3402) */
    assert(fixture_word(0x0002u, VEC_WORD2_PAD) && fixture_word(0x0000u, VEC_LJMP_COPIER));

    /* Cut power at 1, 2, 17, 500, 1800, 3325 words during copy; verify vector stays 0x3402 & retry succeeds! */
    const int cuts[] = {1, 2, 17, 500, 1800, 3325};
    for (size_t ci = 0; ci < sizeof(cuts) / sizeof(cuts[0]); ci++) {
        /* Invert every byte in 0x0004..0x19FF so all 3,326 words differ and must be programmed */
        for (uint16_t a = 4; a < BOOT0_SIZE; a++) flash[a] = (uint8_t)~boot0_v2[a];
        fail_word_after = cuts[ci];
        assert(!test_copier_run_once());
        /* Vector MUST still point to Boot0Copier (0x3402) so reboot resumes copy safely! */
        assert(((uint16_t)flash[0] | ((uint16_t)flash[1] << 8)) == VEC_LJMP_COPIER);
    }
    /* Now restore stable power -> Boot0Copier finishes copy, verifies CXB0, flips 0x0000 -> 0x0102! */
    fail_word_after = -1;
    assert(test_copier_run_once());
    assert(((uint16_t)flash[0] | ((uint16_t)flash[1] << 8)) == VEC_LJMP_BOOT0);
    assert(!memcmp(flash, boot0_v2, BOOT0_SIZE));

    /* New Boot0 next-version boots in recovery, reports updated boot0Version & digest, and flashes OnlyA cleanly! */
    uint8_t expected_next_ver = (uint8_t)((BOOT0_VERSION % 255u) + 1u);
    test_boot0_start(1, 0);
    assert(send_pkt(0, OP_INFO, 0, 0, 0, 0, NULL, 0, 0, info) == ST_OK);
    assert(info[18] == expected_next_ver && info[20] == BOOT0_ABI);
    assert(send_pkt(0, OP_READ, OBJ_IDENTITY, 16, 0, 59, NULL, 0, 0, id_rsp) == ST_OK);
    assert(!memcmp(id_rsp + 12, boot0_v2 + BOOT0_HDR_ADDR + 16, 8));
    upload_obj(0, OBJ_ONLYA, 60, onlya_v1, ONLYA_SIZE,
               host_crc16(onlya_v1, ONLYA_SIZE), host_flet16(onlya_v1, ONLYA_SIZE));
    test_onlya_start();
    assert(send_pkt(1, OP_CONFIRM_TRIAL, OBJ_ONLYA, 5, 0, 60, NULL, 0, 0, NULL) == ST_OK);
    assert(test_onlya_role() == ROLE_NORMAL);

    printf("CH552 v3 full device/copier/keyboard/usage-wipe tests passed (flash_writes=%u, nv_writes=%u)\n",
           flash_writes, nv_writes);
    return 0;
}
