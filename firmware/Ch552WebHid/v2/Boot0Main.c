/* Boot0 (BootLoader): 0x0000..0x19FF (code at 0x0100..0x19FF, budget 6,400 B).
 * Uses UsbUnified + BiosServices linked into Boot0 (no duplicate flash/DF helpers). */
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
#define CHIP_ID chip_id_reg
#define ROM(addr) (flash + (addr))
#define feed_wdog() do {} while (0)
static uint8_t usb_uid[4];
static uint8_t bios_df_buf[12];
static uint16_t rom_word(uint16_t a) { return (uint16_t)flash[a] | ((uint16_t)flash[a + 1u] << 8); }
static uint8_t bios_code_write_raw(uint16_t a, uint16_t v) {
    if (CHIP_ID != BOARD_CH552 || (a & 1u) || a >= FACTORY_ISP) return 0;
    if (rom_word(a) == v) return 1;
    return fixture_word(a, v) && rom_word(a) == v;
}
extern uint8_t host_df_select(uint8_t base, uint8_t *buf);
extern uint8_t host_df_commit(uint8_t base, uint8_t cur, uint8_t *buf);
#define bios_df_select(b) host_df_select((b), bios_df_buf)
#define bios_df_commit_u16(bc) host_df_commit((uint8_t)(bc), (uint8_t)((bc) >> 8), bios_df_buf)
#else
#include "UsbUnified.h"
#include "include/ch5xx.h"
#define ROM(addr) ((const __code uint8_t *)(addr))
#define feed_wdog() do { WDOG_COUNT = 0; } while (0)
static uint16_t rom_word(uint16_t a) { return *(const __code uint16_t *)ROM(a); }
#endif

static uint8_t code_write(uint16_t a, uint16_t v) {
    if (a < ONLYA_BASE) return 0;
    return bios_code_write_raw(a, v);
}

#define crc16_val bios_crc16_acc
static uint8_t flet_s1, flet_s2;

#ifdef HOST_TEST
static uint16_t bios_crc16_acc;
static void bios_crc16_feed(uint8_t b) {
    uint8_t i;
    bios_crc16_acc ^= (uint16_t)b << 8;
    for (i = 8u; i; --i) bios_crc16_acc = (uint16_t)((bios_crc16_acc << 1) ^ ((bios_crc16_acc & 0x8000u) ? 0x1021u : 0u));
}
#endif
#define crc16_feed bios_crc16_feed

static void dual_digest_rom(uint16_t addr, uint16_t len) {
    const __code uint8_t *p = ROM(addr);
    crc16_val = 0xFFFFu; flet_s1 = 0xFFu; flet_s2 = 0xFFu;
    while (len--) {
        uint8_t b = *p++;
        crc16_feed(b);
        flet_s1 = (uint8_t)(flet_s1 + b);
        flet_s2 = (uint8_t)(flet_s2 + flet_s1);
        feed_wdog();
    }
}

static uint8_t dual_ok(const __code uint8_t *p) {
    return p[0] == (uint8_t)crc16_val && p[1] == (uint8_t)(crc16_val >> 8) &&
           p[2] == flet_s1 && p[3] == flet_s2;
}

static uint8_t pkt[32];
static uint8_t jrn_slot, jrn_state, jrn_appver;
static uint16_t jrn_gen, jrn_tx;
static uint8_t app_ver, boot1_ver, staged_flags, active_obj, next_act;
static uint16_t cur_tok, obj_len, obj_rx, idle_ticks, win_ticks;
static __idata uint16_t expect_c0, expect_c1;

#define PKT_U16(i) ((uint16_t)pkt[(i)] | ((uint16_t)pkt[(i) + 1u] << 8))
#define PUT_U16(i, v) do { pkt[(i)] = (uint8_t)(v); pkt[(i) + 1u] = (uint8_t)((v) >> 8); } while (0)

#define ACT_NONE        0u
#define ACT_RUN_APP     1u
#define ACT_APPLY_BOOT0 2u
#define ACT_REBOOT      3u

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
    jrn_state = bios_df_buf[2];
    jrn_appver = bios_df_buf[3];
    jrn_tx = (uint16_t)bios_df_buf[4] | ((uint16_t)bios_df_buf[5] << 8);
    jrn_gen = (uint16_t)bios_df_buf[8] | ((uint16_t)bios_df_buf[9] << 8);
}

static uint8_t jrn_write(uint8_t phase, uint8_t ver, uint16_t tx) {
    uint16_t ng = (uint16_t)(jrn_gen + 1u);
    bios_df_buf[1] = LAYOUT_ID; bios_df_buf[2] = phase; bios_df_buf[3] = ver;
    bios_df_buf[4] = (uint8_t)tx; bios_df_buf[5] = (uint8_t)(tx >> 8);
    bios_df_buf[6] = bios_df_buf[7] = 0u;
    bios_df_buf[8] = (uint8_t)ng; bios_df_buf[9] = (uint8_t)(ng >> 8);
    if (!bios_df_commit_u16((uint16_t)DF_JRN_BASE | ((uint16_t)jrn_slot << 8))) return 0;
    jrn_select();
    return jrn_state == phase && jrn_gen == ng;
}

static uint8_t verify_obj_rom(uint8_t obj) {
    uint16_t hdr, body, blen;
    uint8_t m2, m3;
    const __code uint8_t *p;
    if (obj == OBJ_ONLYA) {
        hdr = ONLYA_TRL_ADDR; body = ONLYA_BASE; blen = ONLYA_BODY_LEN; m2 = 'A'; m3 = '1';
    } else if (obj == OBJ_BOOT0_STAGE) {
        if (rom_word(STAGE_BOOT0_BASE) != VEC_LJMP_BOOT0 ||
            rom_word(STAGE_BOOT0_BASE + 2u) != VEC_WORD2_PAD) return 0;
        hdr = STAGE_BOOT0_BASE + BOOT0_HDR_ADDR; body = STAGE_BOOT0_BASE + BOOT0_BODY_OFF;
        blen = BOOT0_BODY_LEN; m2 = 'B'; m3 = '0';
    } else {
        hdr = COPIER_TRL_ADDR; body = COPIER_BASE; blen = COPIER_BODY_LEN; m2 = 'C'; m3 = 'P';
    }
    p = ROM(hdr);
    if (p[0] != 'C' || p[1] != 'X' || p[2] != m2 || p[3] != m3 ||
        p[4] != BOARD_CH552 || p[5] != PROTOCOL_V3 || p[6] != LAYOUT_ID ||
        p[30] != 0x5Au || p[31] != 0xA5u) return 0;
    if (obj == OBJ_ONLYA && p[8] != BOOT0_ABI) return 0;
    dual_digest_rom(hdr, 20u);
    if (!dual_ok(p + 20u)) return 0;
    dual_digest_rom(body, blen);
    return dual_ok(p + 16u);
}

static uint16_t obj_base, obj_mark;
static void set_obj_geo(uint8_t obj) {
    if (obj == OBJ_ONLYA) { obj_base = ONLYA_BASE; obj_mark = ONLYA_TRL_ADDR + 30u; }
    else if (obj == OBJ_BOOT0_STAGE) { obj_base = STAGE_BOOT0_BASE; obj_mark = STAGE_BOOT0_BASE + BOOT0_HDR_ADDR + 30u; }
    else { obj_base = COPIER_BASE; obj_mark = COPIER_TRL_ADDR + 30u; }
}

static void refresh_inv(void) {
    app_ver = boot1_ver = staged_flags = 0u;
    if (verify_obj_rom(OBJ_ONLYA)) {
        app_ver = *ROM(ONLYA_TRL_ADDR + 7u);
        boot1_ver = *ROM(ONLYA_TRL_ADDR + 9u);
    }
    if (verify_obj_rom(OBJ_BOOT0_STAGE)) staged_flags |= 1u;
    if (verify_obj_rom(OBJ_BOOT0_COPIER)) staged_flags |= 2u;
}

static uint8_t execute_full_wipe(void) {
    uint16_t addr;
    if (!jrn_write(JRN_WIPE_PENDING, 0u, 0u)) return 0;
    for (addr = WIPE_START_ADDR; addr < WIPE_END_ADDR; addr += 2u) {
        if (!code_write(addr, 0xFFFFu)) return 0;
        feed_wdog();
    }
    app_ver = boot1_ver = staged_flags = 0u;
    return jrn_write(JRN_WIPED, 0u, 0u);
}

static void boot0_start(uint8_t force_hold, uint8_t force_wipe) {
    uint8_t i;
    active_obj = next_act = 0u;
    cur_tok = obj_len = obj_rx = idle_ticks = 0u;
    for (i = 0; i < 4u; ++i) usb_uid[i] = *ROM(0x3FFCu + i);
    jrn_select();
    if (force_wipe || jrn_state == JRN_WIPE_PENDING) {
        (void)execute_full_wipe();
        force_hold = 1u;
    }
    refresh_inv();
    if (jrn_state <= JRN_CONFIRMED && (!app_ver || jrn_appver != app_ver)) jrn_state = JRN_NONE;
    win_ticks = (!force_hold && app_ver && jrn_state == JRN_CONFIRMED) ? BOOT0_WINDOW_TICKS : 0u;
}

static void boot0_tick(void) {
    if (active_obj && !--idle_ticks) active_obj = 0u;
    if (win_ticks && !--win_ticks) next_act = ACT_RUN_APP;
}

static void fill_info(void) {
    uint8_t i, flags = ROLE_BOOT0;
    if (app_ver) flags |= INFO_FLAG_APP_VALID;
    if (jrn_state == JRN_WIPED) flags |= INFO_FLAG_WIPED;
    if (jrn_state == JRN_WIPE_PENDING) flags |= INFO_FLAG_WIPE_PENDING;
    if (staged_flags == 3u) flags |= INFO_FLAG_STAGED_READY;
    pkt[7] = flags;
    PUT_U16(8, jrn_gen);
    PUT_U16(10, jrn_tx);
    for (i = 0; i < 4u; ++i) pkt[12u + i] = usb_uid[i];
    pkt[16] = BOARD_CH552;
    pkt[17] = LAYOUT_ID;
    pkt[18] = *ROM(BOOT0_HDR_ADDR + 7u);
    pkt[19] = boot1_ver;
    pkt[20] = BOOT0_ABI;
    pkt[21] = app_ver;
    pkt[22] = (uint8_t)(jrn_state | (active_obj << 4));
    pkt[23] = 0u;
    PUT_U16(24, win_ticks);
    PUT_U16(26, 0u);
    PUT_U16(28, (uint16_t)staged_flags);
}

static uint8_t boot0_handle(void) {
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
    if (op == OP_HOLD) { win_ticks = 0u; return ST_OK; }
    if (op == OP_READ) {
        if (obj != OBJ_IDENTITY || pos || n != 16u) return ST_TARGET;
        for (i = 0; i < 8u; ++i) {
            pkt[12u + i] = ROM(BOOT0_HDR_ADDR + 16u)[i];
            pkt[20u + i] = app_ver ? ROM(ONLYA_TRL_ADDR + 16u)[i] : 0xFFu;
        }
        return ST_OK;
    }
    if (win_ticks) return ST_ORDER;

    if (op == OP_REBOOT) { next_act = ACT_REBOOT; return ST_OK; }
    if (op == OP_START_APP) {
        if (!app_ver || jrn_state != JRN_CONFIRMED) return ST_INVALID;
        next_act = ACT_RUN_APP;
        return ST_OK;
    }
    if (op == OP_TRY_APP) {
        if (n != 5u) return ST_POWER;
        if (!app_ver) return ST_INVALID;
        if (!jrn_write(JRN_TRIED, app_ver, tx)) return ST_FLASH;
        next_act = ACT_RUN_APP;
        return ST_OK;
    }
    if (op == OP_WIPE_DATA) {
        if (n != 5u) return ST_POWER;
        if (active_obj) return ST_ORDER;
        return execute_full_wipe() ? ST_OK : ST_FLASH;
    }
    if (op == OP_APPLY_BOOT0) {
        if (n != 5u) return ST_POWER;
        if (active_obj) return ST_ORDER;
        refresh_inv();
        if (staged_flags != 3u) return ST_CONTENT;
        if (!code_write(COPIER_TRL_ADDR + 28u, 0x5AA5u) ||
            !code_write(COPIER_TRL_ADDR + 28u, 0xA55Au)) return ST_FLASH;
        next_act = ACT_APPLY_BOOT0;
        return ST_OK;
    }
    if (op == OP_BEGIN) {
        uint16_t want = (obj == OBJ_ONLYA) ? ONLYA_SIZE
                      : (obj == OBJ_BOOT0_STAGE ? BOOT0_SIZE
                      : (obj == OBJ_BOOT0_COPIER ? COPIER_SIZE : 0u));
        if (n != 5u) return ST_POWER;
        if (active_obj || tx == cur_tok) return ST_ORDER;
        if (!want || pos != want) return ST_TARGET;
        if (obj != OBJ_BOOT0_COPIER) {
            if (!jrn_write(JRN_PENDING, 0u, tx) || !code_write(ONLYA_TRL_ADDR + 30u, 0u)) return ST_FLASH;
            app_ver = boot1_ver = 0u;
        }
        set_obj_geo(obj);
        if (!code_write(obj_mark, 0u)) return ST_FLASH;
        if (obj == OBJ_BOOT0_STAGE) staged_flags &= (uint8_t)~1u;
        if (obj == OBJ_BOOT0_COPIER) staged_flags &= (uint8_t)~2u;
        active_obj = obj; cur_tok = tx; obj_len = pos; obj_rx = 0u;
        expect_c0 = PKT_U16(16); expect_c1 = PKT_U16(18);
        idle_ticks = SESSION_IDLE_TICKS;
        return ST_OK;
    }

    if (!active_obj || obj != active_obj || tx != cur_tok) return ST_ORDER;
    if (op == OP_CANCEL) { active_obj = 0u; return ST_OK; }
    if (op == OP_DATA) {
        if (!n || n > 16u || (n & 1u) || pos != obj_rx || n > (uint16_t)(obj_len - obj_rx)) return ST_ORDER;
        for (i = 0; i < n; i += 2u) {
            uint16_t dst = (uint16_t)(obj_base + pos + i);
            if (!code_write(dst, dst == obj_mark ? 0u : (uint16_t)PKT_U16(12u + i))) return ST_FLASH;
        }
        obj_rx = (uint16_t)(obj_rx + n);
        idle_ticks = SESSION_IDLE_TICKS;
        return ST_OK;
    }
    if (op != OP_COMMIT || obj_rx != obj_len) return ST_ORDER;
    active_obj = 0u;

    if (!code_write(obj_mark, COMMIT_MARK)) return ST_FLASH;
    if (!verify_obj_rom(obj)) { (void)code_write(obj_mark, 0u); return ST_CONTENT; }
    if (expect_c0 || expect_c1) {
        dual_digest_rom(obj_base, obj_len);
        if (crc16_val != expect_c0 || ((uint16_t)flet_s1 | ((uint16_t)flet_s2 << 8)) != expect_c1) {
            (void)code_write(obj_mark, 0u);
            return ST_CONTENT;
        }
    }
    if (obj == OBJ_ONLYA) {
        app_ver = *ROM(ONLYA_TRL_ADDR + 7u);
        boot1_ver = *ROM(ONLYA_TRL_ADDR + 9u);
        if (!jrn_write(JRN_TRIED, app_ver, cur_tok)) return ST_FLASH;
        next_act = ACT_RUN_APP;
    } else staged_flags |= (obj == OBJ_BOOT0_STAGE ? 1u : 2u);
    return ST_OK;
}

static void boot0_command(void) {
    uint8_t st = boot0_handle();
    pkt[3] |= 0x80u;
    pkt[6] = st;
    if (pkt[3] == (OP_INFO | 0x80u)) fill_info();
    else {
        pkt[7] = ROLE_BOOT0;
        if (pkt[3] != (OP_READ | 0x80u)) PUT_U16(8, obj_rx);
    }
    PUT_U16(30, pkt_crc16());
}

#ifndef HOST_TEST
static void boot0_transition(void) {
    uint8_t i;
    EA = IE_USB = USB_CTRL = UDEV_CTRL = 0;
    for (i = 12u; i; --i) { TF2 = 0; while (!TF2) feed_wdog(); }
    TR2 = 0; feed_wdog();
    if (next_act == ACT_APPLY_BOOT0) {
        if (bios_code_write_raw(0x0002u, VEC_WORD2_PAD) &&
            bios_code_write_raw(0x0000u, VEC_LJMP_COPIER)) {
            ((void (*)(void))COPIER_BASE)();
        }
    } else if (next_act == ACT_RUN_APP) {
        ((void (*)(void))ONLYA_BASE)();
    }
    RESET_KEEP = 0u;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bSW_RESET;
    for (;;) {}
}

void main(void) {
    uint8_t pending = 0u, wait = 0u, j, rk;
    EA = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; CLOCK_CFG = bOSC_EN_INT | 6u; SAFE_MOD = 0;
    WDOG_COUNT = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bWDOG_EN; SAFE_MOD = 0;
    T2MOD = 0; T2CON = 0; RCAP2 = T2COUNT = 0xB1E0u; TR2 = 1;
    rk = RESET_KEEP;
    RESET_KEEP = 0u;
    usb_prod_mode = 0u;
    boot0_start((rk == RST_KEEP_HOLD_BOOT0) || ((PCON & MASK_RST_FLAG) == RST_FLAG_WDOG),
                rk == RST_KEEP_WIPE_ALL);
    usb_init();
    for (;;) {
        feed_wdog();
        usb_poll();
        if (usb_reset_seen()) { active_obj = 0u; pending = 0u; }
        if (TF2) {
            TF2 = 0;
            boot0_tick();
            if (next_act && ++wait == 15u) boot0_transition();
        }
        if (!next_act && !pending && usb_vendor_receive_wire()) {
            for (j = 0; j < 32u; ++j) pkt[j] = usb_wire[j];
            boot0_command();
            for (j = 0; j < 32u; ++j) usb_wire[j] = pkt[j];
            pending = 1u;
        }
        if (pending && usb_vendor_send_wire()) pending = 0u;
        if (next_act && !pending && usb_vendor_idle()) boot0_transition();
    }
}
#endif
