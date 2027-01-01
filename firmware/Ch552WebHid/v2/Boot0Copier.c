/* Boot0Copier: 0x3400..0x37DF (992 B max) + 32 B CXCP trailer at 0x37E0..0x37FF. */
#define COPIER_STUB 1
#include "Storage.h"

static const __code uint8_t hdr_prefix[7] = {
    'C', 'X', 'B', '0', BOARD_CH552, PROTOCOL_V3, LAYOUT_ID
};

static uint8_t verify_b0(uint16_t base) {
    uint16_t hdr = (uint16_t)(base + BOOT0_HDR_ADDR);
    const __code uint8_t *p = ROM(hdr);
    uint8_t i;
    for (i = 0; i < 7u; ++i) if (p[i] != hdr_prefix[i]) return 0;
    if (p[30] != 0x5Au || p[31] != 0xA5u) return 0;
    dual_digest_rom(hdr, 20u);
    if (p[20] != (uint8_t)crc16_val || p[21] != (uint8_t)(crc16_val >> 8) ||
        p[22] != flet_s1 || p[23] != flet_s2) return 0;
    dual_digest_rom((uint16_t)(base + BOOT0_BODY_OFF), BOOT0_BODY_LEN);
    return p[16] == (uint8_t)crc16_val && p[17] == (uint8_t)(crc16_val >> 8) &&
           p[18] == flet_s1 && p[19] == flet_s2;
}

static uint8_t copier_run_once(void) {
    uint16_t off;
    if (rom_word(STAGE_BOOT0_BASE) != VEC_LJMP_BOOT0 ||
        rom_word(STAGE_BOOT0_BASE + 2u) != VEC_WORD2_PAD ||
        !verify_b0(STAGE_BOOT0_BASE)) return 0;

    for (off = 4u; off < BOOT0_SIZE; off += 2u) {
        uint16_t want = rom_word((uint16_t)(STAGE_BOOT0_BASE + off));
        feed_wdog();
        if (!code_write_raw(off, want) && !code_write_raw(off, want)) return 0;
    }

    if (!verify_b0(BOOT0_BASE)) return 0;
    return code_write_raw(0x0002u, VEC_WORD2_PAD) && code_write_raw(0x0000u, VEC_LJMP_BOOT0);
}

#ifndef HOST_TEST
void main(void) {
    uint8_t a, b;
    EA = IE_USB = USB_CTRL = UDEV_CTRL = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; CLOCK_CFG = bOSC_EN_INT | 6u; SAFE_MOD = 0;
    WDOG_COUNT = 0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bWDOG_EN; SAFE_MOD = 0;
    while (!copier_run_once()) feed_wdog();
    for (a = 240u; a; --a) for (b = 250u; b; --b) feed_wdog();
    RESET_KEEP = RST_KEEP_HOLD_BOOT0;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= bSW_RESET;
    for (;;) {}
}
#endif
