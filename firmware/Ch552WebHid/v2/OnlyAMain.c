/* OnlyA (Keyboard + WebHID Config/Name/Usage App): 0x1A00..0x2FDF + 32 B CXA1 at 0x2FE0.
 * Calls Boot0 ABI 1 BIOS table (0x0060..0x008C) for USB HID, Flash, and DataFlash dual-slot ops.
 * Linked with --data-loc 0x24 -Wl-bBSEG=0x10 --xram-loc 0x0180 (100% disjoint from Boot0 BIOS). */
#include "Layout.h"

#ifdef HOST_TEST
#define __code
#define __xdata
#define __idata
extern uint8_t flash[0x4000];
extern uint8_t nv[128];
extern uint8_t chip_id_reg;
extern uint8_t fixture_word(uint16_t address, uint16_t value);
extern uint8_t fixture_byte(uint8_t pos, uint8_t value);
extern uint8_t host_kbd_idle(void);
extern uint8_t host_kbd_send(uint8_t mod, uint8_t usage);
extern uint8_t host_kbd_leds(void);
extern uint8_t host_kbd_has_led(void);
extern uint8_t host_df_select(uint8_t base, uint8_t *buf);
extern uint8_t host_df_commit(uint8_t base, uint8_t cur, uint8_t *buf);
#define CHIP_ID chip_id_reg
#define ROM(addr) (flash + (addr))
#define feed_wdog() do {} while (0)
static uint8_t usb_uid[4];
static uint8_t usb_product[66];
static uint8_t bios_df_buf[12];
static uint8_t data_read(uint8_t pos) { return nv[pos]; }
static uint8_t data_write(uint8_t pos, uint8_t val) {
    if (pos >= 128u || CHIP_ID != BOARD_CH552) return 0;
    if (nv[pos] == val) return 1;
    return fixture_byte(pos, val) && nv[pos] == val;
}
static uint8_t cfg_write_word(uint16_t addr, uint16_t val) {
    if (CHIP_ID != BOARD_CH552 || (addr & 1u) || addr < CFG_BASE || addr >= FACTORY_ISP) return 0;
    if (((uint16_t)flash[addr] | ((uint16_t)flash[addr + 1u] << 8)) == val) return 1;
    return fixture_word(addr, val) &&
           (((uint16_t)flash[addr] | ((uint16_t)flash[addr + 1u] << 8)) == val);
}
#define kbd_idle() host_kbd_idle()
#define kbd_send(m, u) host_kbd_send((m), (u))
#define kbd_leds() host_kbd_leds()
#define kbd_has_led() host_kbd_has_led()
#define bios_df_select(b) host_df_select((b), bios_df_buf)
#define bios_df_commit(b, c) host_df_commit((b), (c), bios_df_buf)
#else
#include "include/ch5xx.h"
#define ROM(addr) ((const __code uint8_t *)(addr))
#define feed_wdog() do { WDOG_COUNT = 0; } while (0)

static __xdata __at(XRAM_UID_ADDR)   uint8_t usb_uid[4];
static __xdata __at(XRAM_PROD_ADDR)  uint8_t usb_product[66];
static __xdata __at(XRAM_PMODE_ADDR) uint8_t usb_prod_mode;
static __xdata __at(XRAM_WIRE_ADDR)  uint8_t usb_wire[32];
static __xdata __at(XRAM_DFTMP_ADDR) uint8_t bios_df_buf[12];

#define bios_usb_init()       ((void (*)(void))BIOS_USB_INIT)()
#define bios_usb_poll()       ((void (*)(void))BIOS_USB_POLL)()
#define bios_usb_reset_seen() ((uint8_t (*)(void))BIOS_USB_RESET_SEEN)()
#define bios_usb_v_recv()     ((uint8_t (*)(void))BIOS_USB_V_RECV)()
#define bios_usb_v_send()     ((uint8_t (*)(void))BIOS_USB_V_SEND)()
#define bios_usb_v_idle()     ((uint8_t (*)(void))BIOS_USB_V_IDLE)()
#define kbd_idle()            ((uint8_t (*)(void))BIOS_USB_K_IDLE)()
#define kbd_send(m, u)        ((uint8_t (*)(uint16_t))BIOS_USB_K_SEND)((uint16_t)(m) | ((uint16_t)(u) << 8))
#define kbd_leds()            ((uint8_t (*)(void))BIOS_USB_K_LEDS)()
#define kbd_has_led()         ((uint8_t (*)(void))BIOS_USB_K_HAS_LED)()
#define data_read(pos)        ((uint8_t (*)(uint8_t))BIOS_DATA_READ)(pos)
#define data_write(pos, val)  ((uint8_t (*)(uint16_t))BIOS_DATA_WRITE)((uint16_t)(pos) | ((uint16_t)(val) << 8))
#define bios_df_select(base)  ((uint8_t (*)(uint8_t))BIOS_DF_SELECT)(base)
#define bios_df_commit(b, c)  ((uint8_t (*)(uint16_t))BIOS_DF_COMMIT)((uint16_t)(b) | ((uint16_t)(c) << 8))
static uint8_t cfg_write_word(uint16_t addr, uint16_t val) {
    usb_wire[0] = (uint8_t)val;
    usb_wire[1] = (uint8_t)(val >> 8);
    return ((uint8_t (*)(uint16_t))BIOS_CFG_WRITE)(addr);
}
#endif

static __xdata uint8_t staged_name[NAME_MAX_BYTES];
static uint8_t pkt[32];

static uint16_t crc16_val;
static void crc16_feed(uint8_t b) {
    uint8_t i;
    crc16_val ^= (uint16_t)b << 8;
    for (i = 8u; i; --i) crc16_val = (uint16_t)((crc16_val << 1) ^ ((crc16_val & 0x8000u) ? 0x1021u : 0u));
}
static __idata uint8_t jrn_slot, jrn_state, jrn_appver;
static __idata uint16_t jrn_gen, jrn_tx;
static __idata uint8_t usg_slot, usg_valid;
static __idata uint16_t usg_rem, usg_max, usg_cfg_crc, usg_gen;
static __idata uint16_t cfg_len, cfg_max_uses, cfg_crc, expect_c0;
static __idata uint8_t cfg_valid, cfg_action, app_running, use_consumed, final_use, kbd_abort;
static uint8_t k_phase, k_sub, k_cmod, k_next, k_kind, k_kstage, k_tap, k_flags, k_wait, k_wlim;
static uint16_t k_pos;
static uint8_t role, name_len, active_obj, next_act;
static uint16_t cur_tok, obj_len, obj_rx, idle_ticks, trial_ticks;
#define KF_CAPS0 1u
#define KF_CAPSN 2u
#define KF_DONE  4u

static const __code uint8_t default_product[] = "ChaoXing-Plus-Tools";
static const __code uint8_t text_cmd[] = "cmd";
static const __code uint8_t text_url[] = DEFAULT_URL_TEXT;

#define SHIFT_BIT       0x80u
#define KEY_MOD_LSHIFT  0x02u
#define KEY_MOD_LGUI    0x08u
#define LED_CAPS_LOCK   0x02u
#define USAGE_R         0x15u
#define USAGE_ENTER     0x28u
#define USAGE_CAPSLOCK  0x39u

static const __code uint8_t ascii_hid_map[96] = {
    0x2c, 0x1e|SHIFT_BIT, 0x34|SHIFT_BIT, 0x20|SHIFT_BIT, 0x21|SHIFT_BIT, 0x22|SHIFT_BIT,
    0x24|SHIFT_BIT, 0x34, 0x26|SHIFT_BIT, 0x27|SHIFT_BIT, 0x25|SHIFT_BIT, 0x2e|SHIFT_BIT,
    0x36, 0x2d, 0x37, 0x38,
    0x27, 0x1e, 0x1f, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26,
    0x33|SHIFT_BIT, 0x33, 0x36|SHIFT_BIT, 0x2e, 0x37|SHIFT_BIT, 0x38|SHIFT_BIT, 0x1f|SHIFT_BIT,
    0x04|SHIFT_BIT, 0x05|SHIFT_BIT, 0x06|SHIFT_BIT, 0x07|SHIFT_BIT, 0x08|SHIFT_BIT, 0x09|SHIFT_BIT,
    0x0a|SHIFT_BIT, 0x0b|SHIFT_BIT, 0x0c|SHIFT_BIT, 0x0d|SHIFT_BIT, 0x0e|SHIFT_BIT, 0x0f|SHIFT_BIT,
    0x10|SHIFT_BIT, 0x11|SHIFT_BIT, 0x12|SHIFT_BIT, 0x13|SHIFT_BIT, 0x14|SHIFT_BIT, 0x15|SHIFT_BIT,
    0x16|SHIFT_BIT, 0x17|SHIFT_BIT, 0x18|SHIFT_BIT, 0x19|SHIFT_BIT, 0x1a|SHIFT_BIT, 0x1b|SHIFT_BIT,
    0x1c|SHIFT_BIT, 0x1d|SHIFT_BIT,
    0x2f, 0x31, 0x30, 0x23|SHIFT_BIT, 0x2d|SHIFT_BIT, 0x35,
    0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
    0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d,
    0x2f|SHIFT_BIT, 0x31|SHIFT_BIT, 0x30|SHIFT_BIT, 0x35|SHIFT_BIT, 0x00
};

#define PKT_U16(i) ((uint16_t)pkt[(i)] | ((uint16_t)pkt[(i) + 1u] << 8))
#define PUT_U16(i, v) do { pkt[(i)] = (uint8_t)(v); pkt[(i) + 1u] = (uint8_t)((v) >> 8); } while (0)

#define ACT_NONE     0u
#define ACT_TO_BOOT0 1u
#define ACT_REBOOT   2u
#define ACT_WIPE_ALL 3u

enum {
    K_WAIT_LED = 0, K_SETTLE, K_CAPS_ON, K_WAIT_CAPS_ON, K_OPEN_RUN,
    K_DISPATCH, K_TYPE, K_AFTER_CMD, K_CMD_WAIT2, K_AFTER_LONG,
    K_WAIT_CAPS_BACK, K_REL_END, K_TAP
};

static uint16_t pkt_crc16(void) {
    uint8_t i;
    crc16_val = 0xFFFFu;
    for (i = 0; i < 30u; ++i) crc16_feed(pkt[i]);
    return crc16_val;
}

static void jrn_select(void) {
    jrn_slot = bios_df_select(DF_JRN_BASE);
    jrn_state = jrn_appver = 0u; jrn_gen = jrn_tx = 0u;
    if (jrn_slot == 0xFFu) return;
    if (bios_df_buf[1] != LAYOUT_ID || bios_df_buf[2] < JRN_PENDING || bios_df_buf[2] > JRN_WIPED) {
        jrn_slot = 0xFFu; return;
    }
    jrn_state = bios_df_buf[2]; jrn_appver = bios_df_buf[3];
    jrn_tx = (uint16_t)bios_df_buf[4] | ((uint16_t)bios_df_buf[5] << 8);
    jrn_gen = (uint16_t)bios_df_buf[8] | ((uint16_t)bios_df_buf[9] << 8);
}

static uint8_t jrn_write(uint8_t phase, uint8_t ver, uint16_t tx) {
    uint16_t ng = (uint16_t)(jrn_gen + 1u);
    bios_df_buf[1] = LAYOUT_ID; bios_df_buf[2] = phase; bios_df_buf[3] = ver;
    bios_df_buf[4] = (uint8_t)tx; bios_df_buf[5] = (uint8_t)(tx >> 8);
    bios_df_buf[6] = bios_df_buf[7] = 0u;
    bios_df_buf[8] = (uint8_t)ng; bios_df_buf[9] = (uint8_t)(ng >> 8);
    if (!bios_df_commit(DF_JRN_BASE, jrn_slot)) return 0;
    jrn_select();
    return jrn_state == phase && jrn_gen == ng;
}

static void usg_select(void) {
    usg_slot = bios_df_select(DF_USAGE_BASE);
    usg_valid = 0u; usg_rem = 0xFFFFu; usg_max = usg_cfg_crc = usg_gen = 0u;
    if (usg_slot == 0xFFu) return;
    usg_valid = 1u;
    usg_rem = (uint16_t)bios_df_buf[2] | ((uint16_t)bios_df_buf[3] << 8);
    usg_max = (uint16_t)bios_df_buf[4] | ((uint16_t)bios_df_buf[5] << 8);
    usg_cfg_crc = (uint16_t)bios_df_buf[6] | ((uint16_t)bios_df_buf[7] << 8);
    usg_gen = (uint16_t)bios_df_buf[8] | ((uint16_t)bios_df_buf[9] << 8);
}

static uint8_t usg_write(uint16_t rem, uint16_t max_u, uint16_t cfg_c) {
    uint16_t ng = (uint16_t)(usg_gen + 1u);
    bios_df_buf[1] = 0u;
    bios_df_buf[2] = (uint8_t)rem; bios_df_buf[3] = (uint8_t)(rem >> 8);
    bios_df_buf[4] = (uint8_t)max_u; bios_df_buf[5] = (uint8_t)(max_u >> 8);
    bios_df_buf[6] = (uint8_t)cfg_c; bios_df_buf[7] = (uint8_t)(cfg_c >> 8);
    bios_df_buf[8] = (uint8_t)ng; bios_df_buf[9] = (uint8_t)(ng >> 8);
    if (!bios_df_commit(DF_USAGE_BASE, usg_slot)) return 0;
    usg_select();
    return usg_valid && usg_rem == rem && usg_gen == ng;
}

static uint8_t trigger_wipe(void) {
    if (!jrn_write(JRN_WIPE_PENDING, 0u, 0u)) return 0;
    next_act = ACT_WIPE_ALL;
    return 1;
}

static uint8_t name_valid(uint8_t len) {
    uint8_t i, high = 0u;
    if (len > NAME_MAX_BYTES || (len & 1u)) return 0;
    for (i = 0; i < len; i += 2u) {
        uint16_t c = (uint16_t)staged_name[i] | ((uint16_t)staged_name[i + 1u] << 8);
        if (c < 32u || (c >= 0x7Fu && c <= 0x9Fu) || c == 0x2028u || c == 0x2029u) return 0;
        if ((i == 0u || (uint8_t)(i + 2u) == len) && c == 32u) return 0;
        if (high != (c >= 0xDC00u && c <= 0xDFFFu)) return 0;
        high = (c >= 0xD800u && c <= 0xDBFFu) ? 1u : 0u;
    }
    return !high;
}

static uint16_t name_calc_crc(uint8_t len) {
    uint8_t i;
    crc16_val = 0xFFFFu;
    for (i = 0; i < len; ++i) crc16_feed(staged_name[i]);
    return crc16_val;
}

static void load_product_name(void) {
    uint8_t i;
    name_len = data_read(DF_NAME_BASE + 1u);
    if (data_read(DF_NAME_BASE) != 0x4Eu || name_len > NAME_MAX_BYTES) name_len = 0u;
    for (i = 0; i < name_len; ++i) staged_name[i] = data_read((uint8_t)(DF_NAME_BASE + 4u + i));
    if (!name_valid(name_len) ||
        name_calc_crc(name_len) != ((uint16_t)data_read(DF_NAME_BASE + 2u) |
                                    ((uint16_t)data_read(DF_NAME_BASE + 3u) << 8))) name_len = 0u;
    usb_product[1] = 3u;
    if (name_len) {
        usb_product[0] = (uint8_t)(name_len + 2u);
        for (i = 0; i < name_len; ++i) usb_product[2u + i] = staged_name[i];
    } else {
        usb_product[0] = (uint8_t)(sizeof(default_product) * 2u);
        for (i = 0; i < sizeof(default_product) - 1u; ++i) {
            usb_product[2u + i * 2u] = default_product[i];
            usb_product[3u + i * 2u] = 0u;
        }
    }
}

static uint8_t store_product_name(uint8_t len, uint16_t expect_c) {
    uint8_t i;
    if (!name_valid(len) || name_calc_crc(len) != expect_c) return ST_CONTENT;
    if (!data_write(DF_NAME_BASE, 0u)) return ST_FLASH;
    for (i = 0; i < len; ++i) if (!data_write((uint8_t)(DF_NAME_BASE + 4u + i), staged_name[i])) return ST_FLASH;
    if (!data_write(DF_NAME_BASE + 1u, len) || !data_write(DF_NAME_BASE + 2u, (uint8_t)expect_c) ||
        !data_write(DF_NAME_BASE + 3u, (uint8_t)(expect_c >> 8)) || !data_write(DF_NAME_BASE, 0x4Eu))
        return ST_FLASH;
    load_product_name();
    return ST_OK;
}

static uint8_t validate_config_rom(uint8_t req_commit, uint16_t expect_total) {
    const __code uint8_t *p = ROM(CFG_BASE);
    uint16_t len, stored, i;
    uint8_t act, fmt;
    if (p[0] != 'T' || p[1] != 'K' || p[2] != 'H' || p[3] != 'W' || p[4] != CFG_VERSION) return 0;
    if (req_commit && (p[14] != 0x5Au || p[15] != 0xA5u)) return 0;
    act = p[5]; fmt = p[6];
    len = (uint16_t)p[8] | ((uint16_t)p[9] << 8);
    if (len > CFG_MAX_CMD || (expect_total && (uint16_t)(CFG_HDR_SIZE + len) != expect_total)) return 0;
    if (act == CFG_ACTION_URL) { if (len || fmt) return 0; }
    else if (act == CFG_ACTION_SCRIPT) { if (!len || fmt < CFG_FMT_HTTP || fmt > CFG_FMT_SHORT) return 0; }
    else return 0;
    crc16_val = 0xFFFFu;
    for (i = 0; i < 12u; ++i) crc16_feed(p[i]);
    for (i = 0; i < len; ++i) {
        uint8_t ch = p[CFG_HDR_SIZE + i];
        if (ch < 0x20u || ch > 0x7Eu) return 0;
        crc16_feed(ch);
    }
    stored = (uint16_t)p[12] | ((uint16_t)p[13] << 8);
    if (crc16_val != stored) return 0;
    cfg_action = act; cfg_len = len;
    cfg_max_uses = (uint16_t)p[10] | ((uint16_t)p[11] << 8);
    cfg_crc = stored;
    return 1;
}

static void reset_kbd(void) {
    k_phase = K_WAIT_LED; k_sub = k_cmod = k_kstage = k_flags = k_wait = k_wlim = 0u;
    k_pos = 0u;
    app_running = use_consumed = final_use = 0u;
    if (role == ROLE_NORMAL && !kbd_abort && !next_act && jrn_state == JRN_CONFIRMED) app_running = 1u;
}

static void onlya_start(void) {
    uint8_t i;
    active_obj = next_act = kbd_abort = 0u;
    cur_tok = obj_len = obj_rx = idle_ticks = 0u;
    for (i = 0; i < 4u; ++i) usb_uid[i] = ROM(0x3FFCu)[i];
    jrn_select();
    usg_select();
    load_product_name();
    cfg_valid = validate_config_rom(1u, 0u);
    if (!cfg_valid) { cfg_action = CFG_ACTION_URL; cfg_len = 0xFFFFu; cfg_max_uses = cfg_crc = 0u; }

    role = (jrn_state == JRN_CONFIRMED && jrn_appver == *ROM(ONLYA_TRL_ADDR + 7u))
           ? ROLE_NORMAL : ROLE_TRIAL;
    trial_ticks = TRIAL_LIMIT_TICKS;

    if (role == ROLE_NORMAL && cfg_valid && cfg_max_uses > 0u &&
        usg_valid && usg_cfg_crc == cfg_crc && usg_max == cfg_max_uses && !usg_rem) {
        (void)trigger_wipe();
    }
    reset_kbd();
}

static void abort_keyboard(void) {
    kbd_abort = 1u;
    if (app_running) {
        app_running = 0u; k_cmod = 0u; k_flags |= KF_DONE;
        (void)kbd_send(0u, 0u);
    }
}

static void k_emit(uint8_t mod, uint8_t usage, uint8_t ticks4ms) {
    (void)kbd_send(mod, usage);
    k_wait = ticks4ms;
}

static void k_start_tap(uint8_t usage, uint8_t after) {
    k_tap = usage; k_sub = 0u; k_next = after; k_phase = K_TAP;
}

static void onlya_step_4ms(void) {
    uint8_t caps_on;
    if (!app_running || (k_flags & KF_DONE)) return;
    if (k_wait) { --k_wait; return; }
    if (!kbd_idle()) return;
    caps_on = (kbd_leds() & LED_CAPS_LOCK) ? 1u : 0u;

    switch (k_phase) {
    case K_WAIT_LED:
        if (kbd_has_led()) { k_wait = 75u; k_phase = K_SETTLE; }
        else if (++k_wlim >= 250u) { k_wlim = 0u; if (++k_sub >= 2u) k_phase = K_SETTLE; }
        break;
    case K_SETTLE:
        if (!use_consumed) {
            use_consumed = 1u;
            if (cfg_valid && cfg_max_uses > 0u) {
                uint16_t rem = (usg_valid && usg_cfg_crc == cfg_crc && usg_max == cfg_max_uses)
                               ? usg_rem : cfg_max_uses;
                if (!rem) { app_running = 0u; (void)trigger_wipe(); return; }
                if (!usg_write(--rem, cfg_max_uses, cfg_crc)) { app_running = 0u; return; }
                if (!rem) final_use = 1u;
            }
        }
        if (caps_on) k_flags |= KF_CAPS0;
        k_cmod = 0u; k_emit(0u, 0u, 1u);
        k_phase = K_CAPS_ON;
        break;
    case K_CAPS_ON:
        if (caps_on) { k_flags |= KF_CAPSN; k_sub = 0u; k_phase = K_OPEN_RUN; }
        else { k_wlim = 0u; k_start_tap(USAGE_CAPSLOCK, K_WAIT_CAPS_ON); }
        break;
    case K_WAIT_CAPS_ON:
        if (caps_on || ++k_wlim >= 125u) {
            if (caps_on) k_flags |= KF_CAPSN;
            k_wait = 25u; k_sub = 0u; k_phase = K_OPEN_RUN;
        }
        break;
    case K_OPEN_RUN:
        if (k_sub == 0u) { k_emit(KEY_MOD_LGUI, 0u, 4u); k_sub = 1u; }
        else if (k_sub == 1u) { k_emit(KEY_MOD_LGUI, USAGE_R, 6u); k_sub = 2u; }
        else if (k_sub == 2u) { k_emit(KEY_MOD_LGUI, 0u, 4u); k_sub = 3u; }
        else { k_emit(0u, 0u, 150u); k_sub = 0u; k_phase = K_DISPATCH; }
        break;
    case K_DISPATCH:
        if (caps_on) k_flags |= KF_CAPSN; else k_flags &= (uint8_t)~KF_CAPSN;
        k_pos = 0u; k_kstage = 0u;
        if (cfg_valid && cfg_action == CFG_ACTION_SCRIPT && cfg_len) {
            if (cfg_len <= RUN_CMD_LIMIT) { k_kind = 0u; k_next = K_AFTER_LONG; }
            else { k_kind = 1u; k_next = K_AFTER_CMD; }
        } else { k_kind = 2u; k_next = K_AFTER_LONG; }
        k_phase = K_TYPE;
        break;
    case K_TYPE: {
        uint8_t ch = 0u, has = 0u, entry, mod, usage;
        uint16_t p = k_pos;
        if (k_kind == 0u) { if (p < cfg_len) { ch = ROM(CFG_BASE + CFG_HDR_SIZE)[p]; has = 1u; } }
        else if (k_kind == 1u) { if (p < 3u) { ch = text_cmd[p]; has = 1u; } }
        else { if (p < (uint16_t)(sizeof(text_url) - 1u)) { ch = text_url[p]; has = 1u; } }
        if (!has) {
            if (k_cmod) { k_cmod = 0u; k_emit(0u, 0u, 1u); break; }
            k_wait = (k_next == K_AFTER_CMD) ? 25u : 45u;
            k_start_tap(USAGE_ENTER, k_next);
            break;
        }
        if (ch < 0x20u || ch >= 0x7Fu) { k_pos = (uint16_t)(p + 1u); break; }
        entry = ascii_hid_map[ch - 0x20u];
        mod = (entry & SHIFT_BIT) ? KEY_MOD_LSHIFT : 0u;
        usage = (uint8_t)(entry & 0x7Fu);
        if (k_flags & KF_CAPSN) {
            if (ch >= (uint8_t)'a' && ch <= (uint8_t)'z') mod |= KEY_MOD_LSHIFT;
            else if (ch >= (uint8_t)'A' && ch <= (uint8_t)'Z') mod &= (uint8_t)~KEY_MOD_LSHIFT;
        }
        if (k_kstage == 0u) {
            if (mod != k_cmod) { k_cmod = mod; k_emit(mod, 0u, 1u); k_kstage = 1u; break; }
            k_kstage = 1u;
        }
        if (k_kstage == 1u) { k_emit(k_cmod, usage, 1u); k_kstage = 2u; }
        else { k_emit(k_cmod, 0u, 1u); k_kstage = 0u; k_pos = (uint16_t)(p + 1u); }
        break;
    }
    case K_AFTER_CMD:
        k_wait = 188u; k_phase = K_CMD_WAIT2; break;
    case K_CMD_WAIT2:
        k_wait = 188u; k_kind = 0u; k_pos = 0u; k_kstage = 0u; k_next = K_AFTER_LONG; k_phase = K_TYPE;
        break;
    case K_AFTER_LONG:
        if (caps_on != ((k_flags & KF_CAPS0) ? 1u : 0u)) {
            k_wait = 75u; k_wlim = 0u; k_start_tap(USAGE_CAPSLOCK, K_WAIT_CAPS_BACK);
        } else { k_wait = 75u; k_phase = K_REL_END; }
        break;
    case K_WAIT_CAPS_BACK:
        if (caps_on == ((k_flags & KF_CAPS0) ? 1u : 0u) || ++k_wlim >= 125u) k_phase = K_REL_END;
        break;
    case K_REL_END:
        k_cmod = 0u; k_emit(0u, 0u, 0u); k_flags |= KF_DONE; app_running = 0u;
        if (final_use) { final_use = 0u; (void)trigger_wipe(); }
        break;
    case K_TAP:
        if (k_sub == 0u) {
            if (k_cmod) { k_cmod = 0u; k_emit(0u, 0u, 1u); break; }
            k_emit(0u, k_tap, 5u); k_sub = 1u;
        } else { k_emit(0u, 0u, 5u); k_sub = 0u; k_phase = k_next; }
        break;
    default:
        app_running = 0u; k_flags |= KF_DONE; break;
    }
}

static void onlya_tick_10ms(void) {
    if (active_obj && !--idle_ticks) active_obj = 0u;
    if (role == ROLE_TRIAL && !--trial_ticks) next_act = ACT_TO_BOOT0;
}

static void fill_info(void) {
    uint8_t i, flags = (uint8_t)(role | INFO_FLAG_APP_VALID);
    uint16_t rem = 0xFFFFu;
    if (cfg_valid) {
        flags |= INFO_FLAG_CFG_VALID;
        if (cfg_max_uses > 0u)
            rem = (usg_valid && usg_cfg_crc == cfg_crc && usg_max == cfg_max_uses) ? usg_rem : cfg_max_uses;
    }
    if (k_flags & KF_DONE) flags |= INFO_FLAG_ACTION_DONE;
    pkt[7] = flags;
    PUT_U16(8, jrn_gen);
    PUT_U16(10, jrn_tx);
    for (i = 0; i < 4u; ++i) pkt[12u + i] = usb_uid[i];
    pkt[16] = BOARD_CH552;
    pkt[17] = LAYOUT_ID;
    pkt[18] = *ROM(BOOT0_HDR_ADDR + 7u);
    pkt[19] = *ROM(ONLYA_TRL_ADDR + 9u);
    pkt[20] = BOOT0_ABI;
    pkt[21] = *ROM(ONLYA_TRL_ADDR + 7u);
    pkt[22] = (uint8_t)(jrn_state | (active_obj << 4));
    pkt[23] = name_len;
    PUT_U16(24, cfg_valid ? cfg_len : 0xFFFFu);
    PUT_U16(26, cfg_valid ? cfg_max_uses : 0u);
    PUT_U16(28, rem);
}

static uint8_t onlya_handle(void) {
    uint8_t op = pkt[3], obj = pkt[6], n = pkt[7], i;
    uint16_t pos = PKT_U16(8), tx = PKT_U16(10);

    if (pkt[0] != 'T' || pkt[1] != 'K' || pkt[2] != PROTOCOL_V3 || PKT_U16(30) != pkt_crc16())
        return ST_FRAME;
    if (CHIP_ID != BOARD_CH552) return ST_TARGET;
    if (op == OP_INFO) return ST_OK;
    if (!tx) return ST_ORDER;
    if (op != OP_DATA) {
        for (i = 0; i < 4u; ++i) if (pkt[12u + i] != usb_uid[i]) return ST_TARGET;
    }
    if (op != OP_READ) abort_keyboard();

    if (op == OP_HOLD) return ST_OK;
    if (op == OP_ENTER_BOOT0 && !active_obj) { next_act = ACT_TO_BOOT0; return ST_OK; }
    if (op == OP_REBOOT && !active_obj) { next_act = ACT_REBOOT; return ST_OK; }
    if (op == OP_CONFIRM_TRIAL) {
        if (role != ROLE_TRIAL || jrn_state != JRN_TRIED || obj != OBJ_ONLYA ||
            tx != jrn_tx || jrn_appver != *ROM(ONLYA_TRL_ADDR + 7u) || n != 5u)
            return ST_ORDER;
        if (!jrn_write(JRN_CONFIRMED, jrn_appver, tx)) return ST_FLASH;
        role = ROLE_NORMAL;
        return ST_OK;
    }
    if (op == OP_READ) {
        uint16_t sz;
        if (obj == OBJ_IDENTITY) {
            if (pos || n != 16u) return ST_TARGET;
            for (i = 0; i < 8u; ++i) {
                pkt[12u + i] = ROM(BOOT0_HDR_ADDR + 16u)[i];
                pkt[20u + i] = ROM(ONLYA_TRL_ADDR + 16u)[i];
            }
            return ST_OK;
        }
        if (obj == OBJ_CONFIG) { if (!cfg_valid) return ST_TARGET; sz = (uint16_t)(CFG_HDR_SIZE + cfg_len); }
        else if (obj == OBJ_NAME) sz = name_len;
        else return ST_TARGET;
        if (n > 16u || pos > sz || n > (uint16_t)(sz - pos)) return ST_TARGET;
        for (i = 0; i < n; ++i)
            pkt[12u + i] = (obj == OBJ_CONFIG) ? ROM(CFG_BASE)[pos + i] : usb_product[2u + pos + i];
        return ST_OK;
    }
    if (role != ROLE_NORMAL) return ST_INVALID;

    if (op == OP_WIPE_DATA) {
        if (n != 5u) return ST_POWER;
        if (active_obj) return ST_ORDER;
        return trigger_wipe() ? ST_OK : ST_FLASH;
    }
    if (op == OP_BEGIN) {
        if (n != 5u) return ST_POWER;
        if (active_obj || tx == cur_tok) return ST_ORDER;
        if (obj == OBJ_CONFIG) {
            if (pos < CFG_HDR_SIZE || pos > CFG_SIZE) return ST_TARGET;
            if (!cfg_write_word(CFG_BASE + 14u, 0u)) return ST_FLASH;
            cfg_valid = 0u; cfg_len = 0xFFFFu;
        } else if (obj == OBJ_NAME) {
            if (pos > NAME_MAX_BYTES || (pos & 1u)) return ST_TARGET;
        } else return ST_TARGET;
        active_obj = obj; cur_tok = tx; obj_len = pos; obj_rx = 0u;
        expect_c0 = PKT_U16(16);
        idle_ticks = SESSION_IDLE_TICKS;
        return ST_OK;
    }

    if (!active_obj || obj != active_obj || tx != cur_tok) return ST_ORDER;
    if (op == OP_CANCEL) { active_obj = 0u; return ST_OK; }
    if (op == OP_DATA) {
        if (!n || n > 16u || pos != obj_rx || n > (uint16_t)(obj_len - obj_rx) ||
            ((n & 1u) && n != (uint16_t)(obj_len - obj_rx))) return ST_ORDER;
        for (i = 0; i < n; i += 2u) {
            uint16_t w = (uint16_t)pkt[12u + i] |
                         ((uint16_t)((i + 1u < n) ? pkt[13u + i] : 0xFFu) << 8);
            if (active_obj == OBJ_NAME) {
                staged_name[pos + i] = (uint8_t)w;
                if (pos + i + 1u < NAME_MAX_BYTES) staged_name[pos + i + 1u] = (uint8_t)(w >> 8);
            } else {
                uint16_t dst = (uint16_t)(CFG_BASE + pos + i);
                if (!cfg_write_word(dst, dst == (CFG_BASE + 14u) ? 0u : w)) return ST_FLASH;
            }
        }
        obj_rx = (uint16_t)(obj_rx + n);
        idle_ticks = SESSION_IDLE_TICKS;
        return ST_OK;
    }
    if (op != OP_COMMIT || obj_rx != obj_len) return ST_ORDER;
    active_obj = 0u;

    if (obj == OBJ_NAME) return store_product_name((uint8_t)obj_len, expect_c0);
    if (!validate_config_rom(0u, obj_len) || (expect_c0 && cfg_crc != expect_c0)) return ST_CONTENT;
    if (!cfg_write_word(CFG_BASE + 14u, COMMIT_MARK)) return ST_FLASH;
    cfg_valid = 1u;
    if (cfg_max_uses > 0u) {
        if (!usg_write(cfg_max_uses, cfg_max_uses, cfg_crc)) return ST_FLASH;
    } else if (usg_valid && usg_max > 0u) {
        if (!usg_write(0xFFFFu, 0u, 0u)) return ST_FLASH;
    }
    return ST_OK;
}

static void onlya_command(void) {
    uint8_t st = onlya_handle();
    pkt[3] |= 0x80u;
    pkt[6] = st;
    if (pkt[3] == (OP_INFO | 0x80u)) fill_info();
    else {
        pkt[7] = role;
        if (pkt[3] != (OP_READ | 0x80u)) PUT_U16(8, obj_rx);
    }
    PUT_U16(30, pkt_crc16());
}

#ifndef HOST_TEST
static void onlya_transition(void) {
    uint8_t i;
    EA = IE_USB = USB_CTRL = UDEV_CTRL = 0;
    for (i = 30u; i; --i) { TF2 = 0; while (!TF2) feed_wdog(); }
    TR2 = 0; feed_wdog();
    RESET_KEEP = (next_act == ACT_TO_BOOT0) ? RST_KEEP_HOLD_BOOT0
               : (next_act == ACT_WIPE_ALL) ? RST_KEEP_WIPE_ALL : 0u;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bSW_RESET;
    for (;;) {}
}

void main(void) {
    uint8_t pending = 0u, wait = 0u, sub = 0u, j;
    EA = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; CLOCK_CFG = bOSC_EN_INT | 6u; SAFE_MOD = 0;
    WDOG_COUNT = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bWDOG_EN; SAFE_MOD = 0;
    T2MOD = 0; T2CON = 0; RCAP2 = T2COUNT = 0xE0C0u; TR2 = 1;
    usb_prod_mode = 1u;
    onlya_start();
    bios_usb_init();
    for (;;) {
        feed_wdog();
        bios_usb_poll();
        if (bios_usb_reset_seen()) {
            active_obj = 0u; pending = 0u;
            if (!kbd_abort) reset_kbd();
        }
        if (TF2) {
            TF2 = 0;
            onlya_step_4ms();
            if (++sub >= 5u) {
                sub = 0u;
                onlya_tick_10ms();
                onlya_tick_10ms();
                if (next_act && ++wait == 8u) onlya_transition();
            }
        }
        if (!next_act && !pending && bios_usb_v_recv()) {
            for (j = 0; j < 32u; ++j) pkt[j] = usb_wire[j];
            onlya_command();
            for (j = 0; j < 32u; ++j) usb_wire[j] = pkt[j];
            pending = 1u;
        }
        if (pending && bios_usb_v_send()) pending = 0u;
        if (next_act && !pending && bios_usb_v_idle()) onlya_transition();
    }
}
#endif
